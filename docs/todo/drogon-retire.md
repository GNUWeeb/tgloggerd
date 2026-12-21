# drogon-retire

Decide where the web's documentation lives now that the Drogon web is
gone, and move it there if it moves.

## Why

The Drogon web has been removed: the Go service applies the web
migrations, `webapi seed-admin` creates the first superadmin, and the
sources, compose service, image packages and submodules are gone. What
is left of the item is the documentation's place. web/docs/ was the
Drogon application's docs directory and now documents the Go service
and the React application, beside web/app and web/migrations.

## Scope

- Decide (owner) whether web/docs/ stays, or moves where the React
  application and the Go service keep their documentation (for
  example webapi/docs/ or docs/web/).
- If it moves: move it, and update every link to it (README,
  webapi/README, webapi/openapi.yaml, the app's sources, docs/design,
  the decision records' links, scripts).

## Depends on

Nothing.

## Done when

- web/docs/ has a decided place, and no link points at its old one.
