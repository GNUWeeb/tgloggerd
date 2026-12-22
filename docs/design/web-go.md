<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Web backend in Go

Status: decided 2026-11-18, done: every step of section 5 is built,
the Drogon web is retired and `webapi/` (webapi/README) is the web's
backend. The decision is
[decisions/2026-11-18-web-go.md](decisions/2026-11-18-web-go.md).

## 1. Why

The web backend was a Drogon (C++) application. The dashboard was being
redesigned as a React application talking to a JSON API, and the
access-control work of [web-accounts.md](web-accounts.md) (roles,
federations, visibility enforced in every query) is a large amount of
security-critical code. Drogon has cost this project in ways that
matter for both:

- its HTTP client buffers whole bodies and has no Unix sockets, and its
  chunked stream responses send no body to an HTTP/1.0 upstream, the
  way the documented nginx configuration talks to it;
- GCC 13 crashes on a common coroutine pattern used with it;
- sessions, CSRF, tokens, Range handling and filters are hand-rolled;
- the internet-facing part of the system is in a memory-unsafe
  language, and builds are slow.

Speed is not a concern for a low-traffic dashboard. Go gives memory
safety, a standard HTTP server with file serving (Range, If-Range,
conditional requests), plain streaming and Unix sockets, fast builds
and one static binary. The daemons stay C++: they are built around
TDLib.

## 2. Module and dependencies

- The service lives in `webapi/` with the module path
  `tgloggerd/webapi`: no repository host in it, so the code does not
  depend on where any copy of the repository is hosted.
- Third-party modules are kept to a minimum: the standard library's
  HTTP server and router, `database/sql` with a MySQL driver, and
  `golang.org/x/crypto` (Argon2id, BLAKE2b, XChaCha20). They keep their
  upstream import paths and are vendored (`go mod vendor`, `vendor/`
  committed), so a build never fetches anything from the network.
- The Go toolchain version is pinned in the build image.

## 3. Coexistence

The Go service (`tgloggerd-webapi`, its own container on the compose
network) ran beside the Drogon web during the migration, until step 6
of section 5 retired Drogon:

- nginx sends `/api/` (the new JSON API for the React application) to
  the Go service, and everything else to Drogon, until each part moves;
- both read the same databases with the same users and grants;
- sessions are shared: a session cookie signed by one is valid in the
  other (same `WEB_APP_KEY` derivation, same `session_epoch` check,
  same CSRF scheme), so a user signs in once;
- file tokens (`/files/<token>`) are the same construction, so links
  stay valid when media serving moves;
- the daemon's internal API is called the same way from either.

## 4. Pages and server rendering

Pages have real URLs whose first response is full HTML, for search
engines and scrapers (above all the public chat pages of groups
exposed through MCP); React then takes over in the browser.

- nginx sends each migrated page path (for example `/users`,
  `/groups/{id}`) to the Go service, not only `/api/`.
- For a page, the Go handler does the same authentication and request
  scope checks as the API (404 for hidden things) and runs one loader
  per route, which returns the page's data as plain values (the React
  code escapes; nothing is pre-escaped as the Drogon templates were).
- Go sends `{route, url, props, viewer settings}` to a stateless Node
  render service over a Unix socket and returns its HTML with the props
  embedded for React to take over. The render service has no database,
  cookies or secrets.
- Navigation in the browser fetches the same loader's data as JSON
  (`GET /api/page/<path>`), an OpenAPI operation like the rest.
- If the render service is down or slow, Go returns the application
  shell with the same props, rendered in the browser.
- The render service's code is the React application's
  (`web/app/`); its deployment is a container of its own.

## 5. Order

1. Service skeleton, build and deployment.
2. Authentication compatible with today's sessions, passwords and
   CSRF, plus the internal API client.
3. OpenAPI description and a generated TypeScript client for the React
   application; page routing, loaders and the render client; the
   render service's container.
4. The accounts work of web-accounts.md, built in Go from the start.
5. Ports of the existing features, each enforcing the request scope of
   web-accounts.md section 9: media serving, search, chat API, user and
   group pages' data, administration (forwarding, Join chat, contact
   lookup, MCP administration), then the MCP endpoint.
6. Drogon retired once the React application covers every page and
   nothing routes to it (done: the web migrations and the first
   superadmin's seed-admin command moved to the Go service, and the
   Drogon sources, service and submodules were removed).

Rule for every port: same URLs and JSON shapes as the Drogon endpoint
it replaces unless the API is deliberately versioned, and the matching
`web/docs/` page moves or is updated in the same series.

## 6. Every feature has an API

Every feature of the web that reads from or acts on the backend is an
operation of the JSON API under `/api/`, described in the OpenAPI
description, not only a page or an HTML form post. The React
application is one client of that API; native clients (Android, iOS)
or scripts must be able to do everything the dashboard does through
the same operations, with the same request scope.

- A page's data comes from its loader, which is also an API operation
  (`GET /api/page/<path>`, section 4); every action on a page (save,
  delete, join, transfer, fetch) is an operation of its own.
- Clients other than a browser need a way to authenticate without
  cookies and CSRF tokens (per-account API tokens, web-accounts.md
  section 7); until then, the cookie session is the only one.
- A port is done only when its operations are in the description.
