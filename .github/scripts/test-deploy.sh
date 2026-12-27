#!/usr/bin/env bash
# Exercise the real SQLite import and upgrade with a disposable host directory.
# Stub the VPS-specific Docker operations; never contact a live bot.
set -euo pipefail
script="$(dirname "$(realpath "$0")")/deploy.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
export HYPE_RELEASE=v0.0.0

docker() {
  echo "$*" >> calls
  case "$1 $2" in
    "compose config"|"compose pull"|"image inspect"|"compose up"|"stop hypebot"|"start hypebot"|"diff hypebot"|"exec hypebot") ;;
    "inspect -f")
      if [[ "$3" == *State.Running* ]]; then echo true; else echo "$PWD/hypebase.db"; fi ;;
    "run --rm")
      local arg
      for arg in "$@"; do
        if [[ $arg == HYPEBASE_PATH=/data/* ]]; then
          HYPEBASE_PATH="$PWD/${arg#HYPEBASE_PATH=/}" "$MIGRATOR" --migrate-only
          return
        fi
      done
      return 1 ;;
    *) echo "Unexpected Docker command: $*" >&2; return 1 ;;
  esac
}

{
  echo '#!/usr/bin/env bash'
  echo 'set -eu'
  declare -f docker
  echo 'docker "$@"'
} > "$work/docker"
chmod +x "$work/docker"
export PATH="$work:$PATH"
export MIGRATOR="$work/migrator"
if [[ $# != 1 ]]; then echo "Usage: $0 /absolute/path/to/hypebot" >&2; exit 1; fi
cp "$1" "$MIGRATOR"
printf 'invalid database' > hypebase.db
if bash "$script" 2>failure.log; then exit 1; fi
grep -q '^start hypebot' calls
test ! -e data/hypebase.db
if grep -q '^compose up' calls; then exit 1; fi

rm hypebase.db
python3 - <<'PY'
import sqlite3
with sqlite3.connect('hypebase.db') as db:
    db.executescript("""
        CREATE TABLE Guild (UID TEXT UNIQUE);
        CREATE TABLE User (UID TEXT, guild_id TEXT);
        CREATE TABLE Themesong (user_id TEXT, guild_id TEXT);
        INSERT INTO Guild VALUES ('legacy');
    """)
PY
bash "$script"
python3 - <<'PY'
import sqlite3
with sqlite3.connect('data/hypebase.db') as db:
    assert db.execute('SELECT UID,PlayCount FROM Guild').fetchall() == [('legacy',0)]
    db.execute("UPDATE Guild SET PlayCount=7")
PY
: > calls
bash "$script"
if grep -q '^stop hypebot' calls; then exit 1; fi
python3 - <<'PY'
import sqlite3
with sqlite3.connect('data/hypebase.db') as db:
    assert db.execute('SELECT PlayCount FROM Guild').fetchone() == (7,)
PY
