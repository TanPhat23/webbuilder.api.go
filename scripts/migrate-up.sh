#!/bin/sh
# Applies pending goose migrations before a deploy goes live (Railway
# preDeployCommand). A failure here stops the deploy, so the API never runs
# against a schema older than its code.
#
# DATABASE_URL points at Neon's transaction-mode pooler (-pooler host), which
# cannot hold the session state goose needs, so migrate over the direct host.
set -eu

DATABASE_URL=$(printf '%s' "$DATABASE_URL" | sed 's/-pooler//')
export DATABASE_URL

exec ./migrate up
