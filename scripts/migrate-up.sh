#!/bin/sh
# Applies pending goose migrations before a deploy goes live (Railway
# preDeployCommand). A failure here stops the deploy, so the API never runs
# against a schema older than its code.
#
# Use DATABASE_UNPOOLED_URL when available; otherwise rewrite PgBouncer/Neon
# pooler hosts to their direct host because goose needs session state.
set -eu

if [ -n "${DATABASE_UNPOOLED_URL:-}" ]; then
  DATABASE_URL="$DATABASE_UNPOOLED_URL"
else
  DATABASE_URL=$(printf '%s' "$DATABASE_URL" | sed -e 's/-pooler//' -e 's/pgbouncer\.railway\.internal/postgres.railway.internal/')
fi
export DATABASE_URL

exec ./migrate up
