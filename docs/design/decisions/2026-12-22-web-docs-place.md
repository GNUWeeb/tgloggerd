<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, web/docs stays where it is

Decided by the project owner on 2026-12-22, closing the last question
the Drogon web's removal left:

- `web/docs/` keeps its place. It was the Drogon application's docs
  directory and now documents the Go service (`webapi/`) and the React
  application (`web/app/`) together, beside `web/app` and
  `web/migrations`.
- Reason: about 80 files link to it, the decision records among them,
  and no other place describes both halves better; moving it would
  change every link for no gain to a reader.
