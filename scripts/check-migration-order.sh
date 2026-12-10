#!/bin/sh
# Fails when a migration added since BASE has a version that is not newer than
# every migration already on BASE. goose rejects such a migration as "missing"
# on any database that has applied a later one, which blocks the deploy.
#
# usage: scripts/check-migration-order.sh [BASE_REF]   (default origin/main)
set -eu

base="${1:-origin/main}"
versions() { sed -n 's#^migrations/\([0-9][0-9]*\)_.*\.sql$#\1#p'; }

latest=$(git ls-tree --name-only "$base" migrations/ | versions | sort -n | tail -1)
added=$(git diff --name-only --diff-filter=A "$base"...HEAD -- migrations/ | versions)

status=0
for v in $added; do
  if [ "$v" -le "$latest" ]; then
    echo "migration $v is not newer than $latest, the latest on $base. Rename it to a later version." >&2
    status=1
  fi
done
exit $status
