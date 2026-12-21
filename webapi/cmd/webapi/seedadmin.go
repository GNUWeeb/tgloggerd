// SPDX-License-Identifier: GPL-2.0-or-later
/*
 * Copyright (C) 2026 Alviro Iskandar Setiawan <alviro.iskandar@gnuweeb.org>
 */

package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"tgloggerd/webapi/internal/auth"
	"tgloggerd/webapi/internal/config"
	"tgloggerd/webapi/internal/server"
	"tgloggerd/webapi/internal/webdb"
)

// webapi seed-admin <username> (web/README.web, "First administrator";
// web/docs/accounts.md): creates the account as an active superadmin,
// or resets the account of that name to one (webdb.SeedAdmin), for the
// first administrator and for an operator locked out of every
// superadmin. The password is never an argument: on a terminal it is
// asked for twice with echo off; otherwise the first line of standard
// input is the password, so it can come from a file:
//
//	docker compose exec webapi webapi/build/webapi seed-admin admin
//	docker compose exec -T webapi webapi/build/webapi seed-admin admin <file
//
// It is never printed.

// readSeedPassword reads the new password from r: on a terminal (tty)
// twice, prompting on prompt, otherwise once. A line's end ("\n" or
// "\r\n") is not part of it; nothing else is trimmed.
func readSeedPassword(r io.Reader, tty bool, prompt io.Writer) (string, error) {
	br := bufio.NewReader(r)
	line := func(p string) (string, error) {
		if tty {
			fmt.Fprint(prompt, p)
		}
		s, err := br.ReadString('\n')
		if tty {
			// The newline typed was not echoed.
			fmt.Fprintln(prompt)
		}
		if err != nil && (!errors.Is(err, io.EOF) || s == "") {
			if errors.Is(err, io.EOF) {
				return "", errRefused{"no password on standard input"}
			}
			return "", err
		}
		s = strings.TrimSuffix(s, "\n")
		return strings.TrimSuffix(s, "\r"), nil
	}
	pw, err := line("New superadmin password: ")
	if err != nil {
		return "", err
	}
	again := pw
	if tty {
		if again, err = line("Confirm password: "); err != nil {
			return "", err
		}
	}
	if len(pw) < server.MinPasswordLen {
		return "", errRefused{fmt.Sprintf("the password must be at least %d bytes", server.MinPasswordLen)}
	}
	if again != pw {
		return "", errRefused{"the passwords do not match"}
	}
	return pw, nil
}

// seedAdmin creates or resets the account with the password given and
// writes what it did to out.
func seedAdmin(ctx context.Context, app *sql.DB, username, password string, out io.Writer) error {
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	res, err := webdb.SeedAdmin(ctx, app, username, hash)
	if err != nil {
		return err
	}
	if res.Created {
		fmt.Fprintf(out, "Created superadmin account %q (id %d).\n", res.Username, res.ID)
		return nil
	}
	was := res.OldRole
	if !res.WasActive {
		was += ", disabled"
	}
	fmt.Fprintf(out, "Reset account %q (id %d, was %s) to an active superadmin; "+
		"its sessions are ended.\n", res.Username, res.ID, was)
	return nil
}

// seedAdminCommand runs seed-admin for command: the password from
// standard input, then the change over the app pool alone. It returns
// the exit status.
func seedAdminCommand(log *slog.Logger, cfg *config.Config, username string) int {
	restore, tty := echoOff(os.Stdin.Fd())
	if tty {
		// An interrupt at the prompt must not leave the terminal
		// without echo.
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		done := make(chan struct{})
		go func() {
			select {
			case <-sig:
				restore()
				fmt.Fprintln(os.Stderr)
				os.Exit(130)
			case <-done:
			}
		}()
		defer func() {
			signal.Stop(sig)
			close(done)
		}()
	}
	pw, err := readSeedPassword(os.Stdin, tty, os.Stderr)
	if tty {
		restore()
	}
	if err != nil {
		var refused errRefused
		if errors.As(err, &refused) {
			fmt.Fprintln(os.Stderr, "seed-admin: refused:", err)
		} else {
			fmt.Fprintln(os.Stderr, "seed-admin:", err)
		}
		return 1
	}
	app, err := openPool(log, cfg.App)
	if err != nil {
		fmt.Fprintln(os.Stderr, "seed-admin:", err)
		return 1
	}
	defer app.Close()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := seedAdmin(ctx, app, username, pw, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "seed-admin:", err)
		return 1
	}
	return 0
}
