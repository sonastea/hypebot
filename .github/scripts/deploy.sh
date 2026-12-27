#!/usr/bin/env bash
# Run under the deployment lock, from the release checkout on the VPS.
set -euo pipefail
umask 077
: "${HYPE_RELEASE:?missing release tag}"
if [[ -z ${DISABLED_COMMANDS:-} ]]; then
  unset DISABLED_COMMANDS # retain the host's .env default
fi

docker compose config --quiet
docker compose pull hypebot hypeserver
image="ghcr.io/sonastea/hypebot:$HYPE_RELEASE"
docker image inspect "$image" >/dev/null

upgrade() {
  # Match the writer's UID for live WAL access. Stage legacy imports as the
  # deploy user so it can publish the resulting file without sudo.
  docker run --rm --network none --user "${2:-0:0}" \
    --mount "type=bind,src=$PWD/data,dst=/data" \
    -e "HYPEBASE_PATH=/data/$1" --entrypoint /app/hypebot "$image" --migrate-only
}

if [[ -e data/hypebase.db ]]; then
  # Additive upgrades run while the old bot and stats reader are still live.
  test -s data/hypebase.db
  upgrade hypebase.db
else
  # Only import from the active legacy bind mount. Never fall back to a
  # historical copy after a lost data volume.
  test -s hypebase.db
  legacy=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/app/hypebase.db"}}{{.Source}}{{end}}{{end}}' hypebot)
  if [[ "$legacy" != "$PWD/hypebase.db" ]]; then
    echo "Missing data/hypebase.db and no matching legacy mount" >&2
    exit 1
  fi
  command -v python3 >/dev/null
  mkdir -p data
  stage=$(mktemp -d "$PWD/data/.import-XXXXXXXX")
  restart=false
  recover() {
    if [[ $restart == true && ! -e data/hypebase.db ]]; then
      docker start hypebot
    fi
  }
  trap recover EXIT
  if [[ $(docker inspect -f '{{.State.Running}}' hypebot) == true ]]; then
    # A legacy file-only mount cannot expose a container-private WAL.
    docker exec hypebot sh -ec 'test ! -s /app/hypebase.db-wal'
    restart=true
    docker stop hypebot
  fi
  # Never silently discard uncheckpointed data after an interrupted shutdown.
  changes=$(docker diff hypebot)
  if grep -Eq ' /app/hypebase\.db-(wal|journal)$' <<<"$changes"; then
    echo "Legacy SQLite sidecars remain inside the container; recovery required" >&2
    exit 1
  fi
  python3 - "$stage/hypebase.db" <<'PY'
import sqlite3, sys
with sqlite3.connect("file:hypebase.db?mode=ro", uri=True) as source:
    with sqlite3.connect(sys.argv[1]) as target:
        source.backup(target)
PY
  upgrade "${stage##*/}/hypebase.db" "$(id -u):$(id -g)"
  # The isolated migration process closed its last connection; no live
  # SQLite sidecars may be left behind when publishing the file.
  test ! -s "$stage/hypebase.db-wal"
  ln "$stage/hypebase.db" data/hypebase.db
  trap - EXIT
  rm "$stage/hypebase.db"
  echo "Legacy database retained; additional backup in $stage"
fi

for app in hypebot hypeserver; do
  docker compose up -d --no-deps --no-build --pull never --wait --wait-timeout 90 "$app"
done
