#!/usr/bin/env bash
# Build sw without installing it or starting a privileged process.
# Usage: bash hack/build.sh [output-file]; default output is dist/sw.
set -euo pipefail
cd "$(dirname "$0")/.."
. hack/env.sh
[[ $# -le 1 ]] || { echo 'usage: bash hack/build.sh [output-file]' >&2; exit 2; }
output=${1:-dist/sw}
# Linux is the full build. GOOS=darwin builds the client commands only (demo,
# compose serve, task, mcp, chat); the runtime stays in Linux-only files.
case $(go env GOOS) in
  linux | darwin) ;;
  *) echo 'Build in Linux/WSL, or set GOOS=linux (or GOOS=darwin for the client) for a cross build.' >&2; exit 1 ;;
esac
mkdir -p -- "$(dirname -- "$output")"
# trimpath removes developer-specific absolute source paths from the binary.
# Do not strip symbols here: the alpha should remain straightforward to debug.
CGO_ENABLED=0 go build -trimpath -o "$output" ./cmd/sw
printf 'Built %s\n' "$output"
sha256sum "$output"
go version -m "$output"
