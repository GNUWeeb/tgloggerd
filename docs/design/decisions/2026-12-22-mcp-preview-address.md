<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-22, What a token's policy leaves open

Amended on 2026-12-22 by
[2026-12-22-mcp-require-group.md](2026-12-22-mcp-require-group.md): a
policy may require a `group_id`. A token without that setting keeps
reading its whole scope when a search names no chat.

Decided by the project owner on 2026-12-22, amending
[2026-12-21-mcp-token-policy.md](2026-12-21-mcp-token-policy.md):

- `no_file_urls` keeps a link preview's `url` and `display_url`. They
  are the address of the page the preview shows, usually the one
  written in the message, whose text the policy never changes; they are
  not a `/files` link and give no access to the archive. The preview's
  `image.url` is a `/files` link and stays out. The policy is now
  exactly "no `/files` link in any answer", with one place that asks
  it (`telegram.fileURL`).
- A member who may manage MCP tokens may change the policy of its own
  token, one an administrator set included. The policy bounds the
  program holding the token, which cannot change it (that takes a web
  session), not the member.
- A search that names no chat keeps reading every group in the token's
  scope, for every token. The scope is what bounds a token; no policy
  requires a `group_id`.
