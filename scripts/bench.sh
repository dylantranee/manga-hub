#!/bin/sh
# Starts a throwaway MangaHub stack (own ports, databases and Redis under
# var/bench), runs cmd/bench against it and stops it. Results go to stdout;
# server logs to var/bench/*.log. Extra arguments are passed to cmd/bench.
#
#   scripts/bench.sh                 # documented medium run
#   scripts/bench.sh -reads 1000     # smaller run
#
# Run from the repository root. Needs redis-server on PATH.
set -eu

dir=var/bench
rm -rf "$dir"
mkdir -p "$dir/bin"

export HTTP_ADDR=:28080 TCP_ADDR=:29090 UDP_ADDR=:29091 GRPC_ADDR=:29092
export CATALOG_GRPC_TARGET=localhost:29092 REDIS_ADDR=localhost:26379
export BACKEND_HOST=localhost
export BACKEND_DB_PATH="$dir/backend.db" CATALOG_DB_PATH="$dir/catalog.db"
export JWT_SECRET=bench-secret ADMIN_USERNAME=admin ADMIN_PASSWORD=bench-admin-password

go build -o "$dir/bin/" ./cmd/catalog ./cmd/backend ./cmd/bench

pids=
cleanup() { [ -n "$pids" ] && kill $pids 2>/dev/null; wait 2>/dev/null || true; }
trap cleanup EXIT INT TERM

redis-server --port 26379 --save '' --appendonly no >"$dir/redis.log" 2>&1 &
pids="$pids $!"
"$dir/bin/catalog" >"$dir/catalog.log" 2>&1 &
pids="$pids $!"
"$dir/bin/backend" >"$dir/backend.log" 2>&1 &
pids="$pids $!"

i=0
until curl -fs http://localhost:28080/api/health >/dev/null; do
  i=$((i + 1))
  if [ "$i" -gt 50 ]; then
    echo "bench: backend did not start; see $dir/backend.log" >&2
    exit 1
  fi
  sleep 0.2
done

"$dir/bin/bench" "$@"
