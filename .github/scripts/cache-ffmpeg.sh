#!/usr/bin/env bash
# Package the runner's Ubuntu FFmpeg and its resolved runtime libraries.
# Only the ffmpeg wrapper uses these libraries; Go and Docker use the host's.
set -euo pipefail
dest=${1:?specify a cache directory}
mkdir -p "$dest"/{bin,lib}
cp /usr/bin/ffmpeg "$dest/lib/"
ldd /usr/bin/ffmpeg | awk '
  /not found/ { exit 1 }
  $2 == "=>" && $3 ~ /^\// { print $3 }
  $1 ~ /^\// { print $1 }
' | xargs -r cp -L -t "$dest/lib"
cat > "$dest/bin/ffmpeg" <<'EOF'
#!/bin/bash
lib="${BASH_SOURCE[0]%/*}/../lib"
exec "$lib/ld-linux-x86-64.so.2" --library-path "$lib" "$lib/ffmpeg" "$@"
EOF
chmod +x "$dest/bin/ffmpeg"
