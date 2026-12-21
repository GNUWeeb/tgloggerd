// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

// Command webapi is the Go web service of tgloggerd: the web's pages,
// their JSON API under /api/, the files and the MCP endpoint
// (docs/design/web-go.md).
//
// With arguments it runs a one-off command instead and exits:
//
//	webapi assign-owner <username>
//	webapi import-discord-bot <username>
//	webapi seed-admin <username>
//
// give every resource without an owner to that account (assign.go),
// store the Discord bot of DISCORD_BOT_TOKEN, owned by that account,
// for the routes that name none (importbot.go), and create or reset
// that account as an active superadmin, with a password read from
// standard input (seedadmin.go).
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"

	"tgloggerd/webapi/internal/auth"
	"tgloggerd/webapi/internal/config"
	"tgloggerd/webapi/internal/daemon"
	"tgloggerd/webapi/internal/live"
	"tgloggerd/webapi/internal/logdb"
	"tgloggerd/webapi/internal/mail"
	"tgloggerd/webapi/internal/media"
	"tgloggerd/webapi/internal/render"
	"tgloggerd/webapi/internal/searchengine"
	"tgloggerd/webapi/internal/server"
)

// shutdownTimeout bounds how long requests in flight may run after
// SIGTERM. It stays under the 10 seconds docker stop waits by default
// before it kills the container; the compose service allows longer,
// for a web migration run.sh runs before the service starts.
const shutdownTimeout = 8 * time.Second

// openPool opens one database pool. sql.Open connects lazily, so the
// service starts even while MySQL is still coming up; the health
// endpoint reports it until it answers.
func openPool(log *slog.Logger, c config.DB) (*sql.DB, error) {
	mc := mysql.NewConfig()
	// The driver's own messages (a connection dropped mid-query, ...)
	// go to the service log, tagged with the pool.
	mc.Logger = slog.NewLogLogger(log.With("pool", c.Name).Handler(), slog.LevelWarn)
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(c.Host, strconv.Itoa(int(c.Port)))
	mc.User = c.User
	mc.Passwd = c.Password
	mc.DBName = c.DBName
	// Values are put into the statement by the driver, as the Drogon
	// web's client does, instead of preparing it on the server. The
	// search's relevance sort needs that: MySQL orders by the fulltext
	// index only when the MATCH of ORDER BY is the one of WHERE, which
	// two placeholders of a prepared statement are not, so it would
	// sort every hit instead. It also saves the prepare and close round
	// trips of every query with values.
	mc.InterpolateParams = true

	connector, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(c.Conns)
	db.SetMaxIdleConns(c.Conns)
	// Retire connections before the server's wait_timeout drops them,
	// so a request rarely meets a dead connection after a quiet spell.
	db.SetConnMaxIdleTime(5 * time.Minute)
	db.SetConnMaxLifetime(time.Hour)
	return db, nil
}

func run(log *slog.Logger, cfg *config.Config) error {
	ro, err := openPool(log, cfg.RO)
	if err != nil {
		return err
	}
	defer ro.Close()
	app, err := openPool(log, cfg.App)
	if err != nil {
		return err
	}
	defer app.Close()

	dc, err := daemon.New(cfg.DaemonAPI, cfg.AppKey, cfg.FetchTimeout)
	switch {
	case err != nil:
		log.Warn("the daemon API stays off", "err", err)
	case dc.Enabled():
		log.Info("daemon API", "url", dc.BaseURL())
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	// Served files are reported to the daemon once a minute, for its
	// eviction order; the last minute's are dropped on shutdown, as a
	// failed report's are.
	access := daemon.NewAccessReporter(dc, log)
	go access.Run(ctx)

	tdlib := media.TDLibDir(cfg.DataDir, cfg.TDLibFilesDir)
	if tdlib == "" {
		log.Warn("neither TG_TDLIB_FILES_DIR nor TG_DATA_DIR is set; big files cannot be streamed from TDLib")
	}

	// One subscription to the daemon's events feeds every browser's
	// GET /api/events. The hub stops with ctx, before the server's
	// shutdown, so open streams do not hold the shutdown up.
	var hub *live.Hub
	switch {
	case !cfg.Live:
		log.Info("live updates are off (WEBAPI_LIVE=0)")
	case !dc.Enabled():
		log.Warn("live updates are off: they need WEB_TGLOGGERD_API")
	default:
		hub = live.NewHub(live.DaemonSource{Client: dc, Log: log}, live.Options{
			History:        cfg.LiveHistory,
			Buffer:         cfg.LiveBuffer,
			MaxSubscribers: cfg.LiveMaxSubscribers,
			Log:            log,
		})
	}
	engine, resume, err := startSearchEngine(ctx, log, cfg, hub, dc)
	if err != nil {
		return err
	}
	if hub != nil {
		go func() { hub.RunFrom(ctx, resume(ctx)) }()
	}

	// Pages link the client bundle vite build wrote; without it they
	// still answer, with their data, but no script to show it.
	assets, err := render.LoadAssets(cfg.AppDist, cfg.AppBuild)
	if err != nil {
		log.Warn("no client bundle; pages link no assets", "err", err)
	}
	var assetFiles *os.Root
	if root, err := os.OpenRoot(filepath.Join(cfg.AppDist, "assets")); err == nil {
		defer root.Close()
		assetFiles = root
	}
	renderer := render.NewClient(cfg.RenderSocket, cfg.RenderTimeout, cfg.RenderBackoff)
	log.Info("render service", "socket", renderer.Socket(), "build", assets.Build)

	// Account mail: links and notices go out from a queue of their own,
	// so no request waits for the relay. Messages still queued at
	// shutdown are lost (internal/mail says why).
	var mailer *mail.Mailer
	if cfg.Mail == nil {
		log.Warn("mail is off (no WEBAPI_SMTP_HOST): no links or notices are sent; " +
			"new accounts and password resets use temporary passwords, and invitations by email are refused")
	} else {
		if mailer, err = mail.New(*cfg.Mail, log.With("component", "mail")); err != nil {
			return err
		}
		go mailer.Run(ctx)
		log.Info("mail", "relay", net.JoinHostPort(cfg.Mail.Host, strconv.Itoa(cfg.Mail.Port)),
			"security", cfg.Mail.Security, "site", cfg.PublicURL)
	}

	// The Telegram bots' own users are resolved through the daemon in
	// the background, so the bots can link to their user pages; with
	// the daemon API off nothing runs.
	bots := server.NewBotResolver(log.With("component", "bot-users"), ro, dc)
	go bots.Run(ctx)

	// Groups joined pending approval are filed into their chosen
	// federations once the account is a member; the sweep stops with
	// ctx.
	go server.NewJoinFiler(log.With("component", "join-filings"), ro, app).Run(ctx)

	// The MCP read record is written in batches by a writer of its
	// own; what the calls answered during the shutdown queue is
	// flushed once the server has stopped (below).
	mcpReads := server.NewMCPReadLog(log.With("component", "mcp-reads"), app, cfg.MCPReadLogDays)
	go mcpReads.Run(ctx)

	signer := auth.NewSigner(cfg.AppKey)
	var acctLimiter *auth.RateLimiter
	if cfg.LoginMaxPerAccount > 0 {
		acctLimiter = auth.NewRateLimiter(cfg.LoginMaxPerAccount, cfg.LoginWindow)
	}
	handler, mcpSocket := server.NewHandlers(server.Deps{
		Log:    log,
		RO:     ro,
		App:    app,
		Signer: signer,
		Cookies: &auth.Cookies{
			Signer:  signer,
			Timeout: cfg.SessionTimeout,
			Secure:  cfg.SecureCookie,
		},
		Limiter:     auth.NewRateLimiter(cfg.LoginMaxAttempts, cfg.LoginWindow),
		AcctLimiter: acctLimiter,
		Daemon:      dc,
		Tokens:      auth.NewFileTokens(cfg.AppKey),
		Access:      access,
		Media: server.MediaConfig{
			StorageDir:   cfg.StorageDir,
			TDLibDir:     tdlib,
			StoreFileCap: cfg.StoreFileCap,
		},
		Proxies:    server.TrustedProxies(cfg.TrustedProxies),
		Live:       hub,
		LiveCfg:    server.LiveConfig{Recheck: cfg.LiveRecheck, Public: server.PublicLiveConfig(cfg.LivePublic)},
		Counts:     logdb.NewCountCache(cfg.CountCache),
		Render:     renderer,
		Assets:     assets,
		AssetFiles: assetFiles,
		Defaults:   cfg.Defaults,
		MCP: server.MCPConfig{
			PublicURL:      cfg.PublicURL,
			Threads:        cfg.MCPThreads,
			AllowedOrigins: cfg.MCPAllowedOrigins,
			LogRequests:    cfg.MCPLogRequests,
			Socket:         cfg.MCPSocket,
		},
		MCPReads:     mcpReads,
		SearchEngine: engine,
		Bots:         bots,
		Mail:         mailer,
		MailCfg: server.MailConfig{
			Site:      cfg.PublicURL,
			InviteTTL: cfg.InviteLinkTTL,
			ResetTTL:  cfg.ResetLinkTTL,
			VerifyTTL: cfg.VerifyLinkTTL,
		},
		Recheck: server.RecheckConfig(cfg.Recheck),
	})

	addr := net.JoinHostPort(cfg.ListenAddr, strconv.Itoa(int(cfg.ListenPort)))
	srv := newHTTPServer(log, handler)
	srv.Addr = addr

	// /mcp alone on a Unix socket too, when WEBAPI_MCP_SOCKET names
	// one (server.ListenMCPSocket). It is bound before the TCP
	// listener starts, so a socket that cannot be made stops the
	// service at once.
	var sock *mcpSocketServer
	if cfg.MCPSocket != "" {
		ln, err := server.ListenMCPSocket(cfg.MCPSocket, cfg.MCPSocketGroup)
		if err != nil {
			return fmt.Errorf("WEBAPI_MCP_SOCKET: %w", err)
		}
		sock = &mcpSocketServer{srv: newHTTPServer(log, mcpSocket), ln: ln, path: cfg.MCPSocket}
	}

	if err := serve(ctx, log, srv, sock); err != nil {
		return err
	}
	// The servers have stopped: no call can queue a record any more.
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := mcpReads.Flush(sctx); err != nil {
		log.Error("mcp read record", "err", err)
	}
	log.Info("stopped")
	return nil
}

// newHTTPServer is a server of h with the service's timeouts.
func newHTTPServer(log *slog.Logger, h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// mcpSocketServer is /mcp's server on the Unix socket, with the
// listener ListenMCPSocket bound.
type mcpSocketServer struct {
	srv  *http.Server
	ln   net.Listener
	path string
}

// serve runs tcp on its Addr and sock, when not nil, on its socket,
// until ctx is done (SIGTERM) or one of them fails; then it shuts both
// down within shutdownTimeout, side by side, as each Shutdown waits for
// its own requests. Shutting the socket's server down closes its
// listener, which removes the socket. The error is the failure, or the
// first one of the shutdown; nil when both stopped cleanly.
func serve(ctx context.Context, log *slog.Logger, tcp *http.Server, sock *mcpSocketServer) error {
	servers := []*http.Server{tcp}
	errc := make(chan error, 2)
	go func() {
		log.Info("listening", "addr", tcp.Addr)
		errc <- tcp.ListenAndServe()
	}()
	if sock != nil {
		servers = append(servers, sock.srv)
		go func() {
			log.Info("listening", "mcp_socket", sock.path)
			errc <- sock.srv.Serve(sock.ln)
		}()
	}

	var failed error
	running := len(servers)
	select {
	case failed = <-errc:
		// A listener failed (address in use, ...) before any signal.
		running--
	case <-ctx.Done():
		log.Info("shutting down")
	}

	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shut := make(chan error, len(servers))
	for _, s := range servers {
		go func() { shut <- s.Shutdown(sctx) }()
	}
	for range servers {
		if err := <-shut; err != nil && failed == nil {
			failed = err
		}
	}
	for ; running > 0; running-- {
		if err := <-errc; !errors.Is(err, http.ErrServerClosed) && failed == nil {
			failed = err
		}
	}
	return failed
}

// startSearchEngine returns the search engine for the searches, nil
// when it is not configured, and starts its indexers when this instance
// is the indexer: the messages', the users' and the groups'. They read
// the tables through a pool of their own with a connection each, so a
// backfill never takes a connection the pages need, and one indexer's
// slow statement never holds up another's event flushes; they take their
// events from the live hub; without one, from a hub of their own over
// the daemon's stream, so the three hold one subscription of the
// daemon's. Without the daemon's API the reconciles alone keep the
// indices in step.
//
// It does not start hub, the live hub (nil when live updates are off):
// the caller runs it from the seq resume returns, which is where the
// messages' indexer left the daemon's stream (searchengine.ResumeSeq),
// so the events of a downtime reach the indexer; 0 when this instance
// does not index.
func startSearchEngine(ctx context.Context, log *slog.Logger, cfg *config.Config,
	hub *live.Hub, dc *daemon.Client) (server.SearchEngine, func(context.Context) uint64, error) {
	resume := func(context.Context) uint64 { return 0 }
	se := cfg.SearchEngine
	if se.URL == "" {
		log.Info("search engine: off (no WEBAPI_SEARCH_ENGINE_URL); search uses MySQL")
		return nil, resume, nil
	}
	c, err := searchengine.NewClient(se.URL)
	if err != nil {
		return nil, nil, fmt.Errorf("WEBAPI_SEARCH_ENGINE_URL: %w", err)
	}
	x, err := c.Index(se.Index)
	if err != nil {
		return nil, nil, fmt.Errorf("WEBAPI_SEARCH_ENGINE_INDEX: %w", err)
	}
	ux, err := c.ProfileIndex(se.UsersIndex, searchengine.ProfileUsers)
	if err != nil {
		return nil, nil, fmt.Errorf("WEBAPI_SEARCH_ENGINE_USERS_INDEX: %w", err)
	}
	gx, err := c.ProfileIndex(se.GroupsIndex, searchengine.ProfileGroups)
	if err != nil {
		return nil, nil, fmt.Errorf("WEBAPI_SEARCH_ENGINE_GROUPS_INDEX: %w", err)
	}
	engine := searchengine.NewEngine(x, searchengine.EngineOptions{
		Timeout: se.Timeout,
		MaxLag:  se.MaxLag,
		Users:   ux,
		Groups:  gx,
		Log:     log.With("component", "search-engine"),
	})
	// A cold engine answers its first searches slowly: warm it up
	// before the searches use it.
	engine.StartWarmUp(ctx)
	if !se.Indexer {
		log.Info("search engine: another instance indexes (WEBAPI_SEARCH_ENGINE_INDEXER=0)",
			"url", c.URL(), "index", x.Name(), "users_index", ux.Name(),
			"groups_index", gx.Name())
		return engine, resume, nil
	}
	pc := cfg.RO
	// One connection per indexer below.
	pc.Name, pc.Conns = "index", 3
	pool, err := openPool(log, pc)
	if err != nil {
		return nil, nil, err
	}
	if hub == nil && dc.Enabled() {
		// Live updates are off: the indexers' own hub, which stops
		// with ctx.
		hub = live.NewHub(live.DaemonSource{Client: dc, Log: log}, live.Options{Log: log})
		go func() { hub.RunFrom(ctx, searchengine.ResumeSeq(ctx, x)) }()
	} else if hub != nil {
		resume = func(ctx context.Context) uint64 { return searchengine.ResumeSeq(ctx, x) }
	}
	var src, psrc live.Source
	if hub != nil {
		src = searchengine.HubSource{Hub: hub}
		psrc = searchengine.HubSource{Hub: hub, Want: searchengine.ProfileEvent}
	} else {
		log.Warn("search engine: no event stream (WEB_TGLOGGERD_API); " +
			"the indices follow the archive by their reconciles alone")
	}
	o := searchengine.IndexerOptions{
		Batch:     se.Batch,
		Pause:     se.Pause,
		Reconcile: se.Reconcile,
		Log:       log.With("component", "search-index"),
	}
	ix := searchengine.NewIndexer(pool, x, src, o)
	uix, err := searchengine.NewProfileIndexer(pool, ux, psrc, o)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	gix, err := searchengine.NewProfileIndexer(pool, gx, psrc, o)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	var wg sync.WaitGroup
	for _, run := range []func(context.Context){ix.Run, uix.Run, gix.Run} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run(ctx)
		}()
	}
	go func() {
		wg.Wait()
		pool.Close()
	}()
	log.Info("search engine: indexing", "url", c.URL(), "index", x.Name(),
		"users_index", ux.Name(), "groups_index", gx.Name())
	return engine, resume, nil
}

// commandTimeout bounds a one-off command.
const commandTimeout = 5 * time.Minute

// command runs the one-off command in args and returns the exit
// status: 0 done, 1 failed or refused, 2 a usage error.
func command(args []string) int {
	usage := func() int {
		fmt.Fprintln(os.Stderr, "usage: webapi assign-owner <username>\n"+
			"       webapi import-discord-bot <username>\n"+
			"       webapi seed-admin <username>")
		return 2
	}
	name := args[0]
	if name != "assign-owner" && name != "import-discord-bot" && name != "seed-admin" ||
		len(args) != 2 || args[1] == "" {
		return usage()
	}
	cfg, err := config.FromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration:", err)
		return 2
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	if name == "seed-admin" {
		return seedAdminCommand(log, cfg, args[1])
	}
	ro, err := openPool(log, cfg.RO)
	if err != nil {
		fmt.Fprintln(os.Stderr, name+":", err)
		return 1
	}
	defer ro.Close()
	app, err := openPool(log, cfg.App)
	if err != nil {
		fmt.Fprintln(os.Stderr, name+":", err)
		return 1
	}
	defer app.Close()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if name == "assign-owner" {
		err = assignOwner(ctx, ro, app, args[1], os.Stdout)
	} else {
		err = importDiscordBot(ctx, ro, app, args[1], os.Getenv("DISCORD_BOT_TOKEN"), os.Stdout)
	}
	if err != nil {
		var refused errRefused
		if errors.As(err, &refused) {
			fmt.Fprintln(os.Stderr, name+": refused:", err)
		} else {
			fmt.Fprintln(os.Stderr, name+":", err)
		}
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) > 1 {
		os.Exit(command(os.Args[1:]))
	}
	cfg, err := config.FromEnv()
	if err != nil {
		slog.Error("configuration", "err", err)
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(log)

	if err := run(log, cfg); err != nil {
		log.Error("exiting", "err", err)
		os.Exit(1)
	}
}
