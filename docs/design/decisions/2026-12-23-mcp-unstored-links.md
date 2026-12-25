<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Decision log: 2026-12-23, links to files that are not stored

For the mcp-unstored-links item. A program that reads the files of a
chat over MCP got a link only for a stored file. `/files/<token>` can
also fetch a file that is not stored, without a session when it is
small, but no MCP answer said so: such a file looked out of reach.

- `link_unstored_files` is a setting of the token's policy
  (2026-12-21-mcp-token-policy.md), stored with it in `web_mcp_tokens`
  (web migration 000024, additive), off by default. Most MCP clients
  hand links on to a person or a model, for whom a link that may fail,
  or that costs a download from Telegram when opened, is worse than
  none. A token without the setting answers as before.
- It is a setting, not an argument of the tools: whether links that
  fetch are wanted depends on the program, not on the question, and
  `tools/list` stays as it is.
- It covers a message's media, in earlier versions and the history too,
  and a link preview's picture. Group and profile photos keep to
  stored files: they were not asked for, and no program reads them all.
- `stored` stays false on such a file. A reader has to know that
  opening the link takes longer and may fail.
- The link is given only when a request without a session may have the
  file fetched, asked of the same function `/files` asks (`mayFetch`):
  an MCP client holds a token for `/mcp` and no session. A file of
  unknown size is left out, since it may turn out too big. The link can
  still fail when Telegram no longer has the file, which is known only
  by asking.
- `no_file_urls` wins over it: a token that may carry no links carries
  none, whatever else is set.
- No new way to fetch: the link is the one `/files` has always served,
  with its limits. What is new is that a client learns it. A token that
  opens every link of a chat makes the logging account download those
  files and the store hold them, within the daemon's own limits on
  fetching and on the store's size.
- What `/files` answers (the form of the link, 200 with the file and no
  redirect, an error status for a file that cannot be had) is now part
  of the stable use described in web/docs/mcp.md.
