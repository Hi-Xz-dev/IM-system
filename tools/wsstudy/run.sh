#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
clients=${1:-100}
case "$clients" in *[!0-9]*|'') echo "usage: $0 [clients >= 3]" >&2; exit 1;; esac
[ "$clients" -ge 3 ] || exit 1
# A unique project owns every container and data volume in this experiment.
run_dir=$(mktemp -d)
project="im-wsstudy-$(basename "$run_dir" | tr '[:upper:].' '[:lower:]-')"
compose() { docker compose -p "$project" -f compose.yaml -f tools/wsstudy/compose.yaml "$@"; }
cleanup() {
    compose down --volumes --rmi local
    rmdir "$run_dir"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
JWT_SECRET=$(openssl rand -hex 32)
MYSQL_ROOT_PASSWORD=$(openssl rand -hex 32)
MYSQL_PASSWORD=$(openssl rand -hex 32)
RABBITMQ_PASSWORD=$(openssl rand -hex 32)
export JWT_SECRET MYSQL_ROOT_PASSWORD MYSQL_PASSWORD RABBITMQ_PASSWORD
compose build im study
compose up --no-build --wait --wait-timeout 180 im
status=0
compose run --no-deps --rm study -clients "$clients" || status=$?
compose logs --no-color im | awk '/send queue full/ {for(i=1;i<=NF;i++) if($i ~ /^user_id=/) count[$i]++} END {for(id in count) print "queue_full",id,count[id]}'
exit "$status"
