#!/bin/sh
# Install the Shearwater CLI (sw) for the current user. No root: it writes
# only below $HOME. Linux and macOS, amd64 and arm64.
#
#   curl -fsSL https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/install.sh | sh
#
# The archive is checked against the release's SHA256SUMS before anything is
# installed. For the server's own runtime on a Linux host (containerd, systemd
# service) use install.py --host instead; see docs/en/install.md.
set -eu

version=${SW_VERSION:-v0.1.0-alpha.17}
base=${SW_RELEASE_BASE:-https://github.com/ChoYugyeong/shearwater/releases/download/$version}

fail() { echo "install.sh: $*" >&2; exit 1; }

case $version in
  v[0-9]*.[0-9]*.[0-9]*) ;;
  *) fail "SW_VERSION must be an exact version such as v0.1.0-alpha.17, not $version" ;;
esac
case $(uname -s) in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail "no build for $(uname -s); on Windows run this inside WSL" ;;
esac
case $(uname -m) in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) fail "no build for $(uname -m)" ;;
esac
[ -n "${HOME:-}" ] || fail "HOME is not set"
command -v curl >/dev/null || fail "curl is required"
command -v tar >/dev/null || fail "tar is required"

name=shearwater-$version-$os-$arch
dest=${XDG_DATA_HOME:-$HOME/.local/share}/shearwater/$version
bin=$HOME/.local/bin

if [ -x "$dest/sw" ]; then
  echo "sw $version is already in $dest"
else
  [ ! -e "$dest" ] || fail "$dest exists but holds no sw; move it away first"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  echo "downloading $name.tar.gz"
  curl -fsSL -o "$tmp/$name.tar.gz" "$base/$name.tar.gz" || fail "could not download $base/$name.tar.gz"
  curl -fsSL -o "$tmp/SHA256SUMS" "$base/SHA256SUMS" || fail "could not download $base/SHA256SUMS"
  want=$(awk -v f="$name.tar.gz" '$2 == f { print $1 }' "$tmp/SHA256SUMS")
  if command -v sha256sum >/dev/null; then
    have=$(sha256sum "$tmp/$name.tar.gz" | awk '{ print $1 }')
  else
    have=$(shasum -a 256 "$tmp/$name.tar.gz" | awk '{ print $1 }')
  fi
  [ -n "$want" ] || fail "SHA256SUMS does not list $name.tar.gz"
  [ "$want" = "$have" ] || fail "checksum mismatch for $name.tar.gz: expected $want, got $have"
  tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
  [ -x "$tmp/$name/sw" ] || fail "the archive holds no $name/sw"
  mkdir -p "$(dirname "$dest")"
  mv "$tmp/$name" "$dest"
  echo "installed $dest (checksum verified)"
fi

# Put sw on the PATH through ~/.local/bin, replacing only our own link.
mkdir -p "$bin"
if [ -L "$bin/sw" ] || [ ! -e "$bin/sw" ]; then
  case $(readlink "$bin/sw" 2>/dev/null || true) in
    "" | */shearwater/*/sw) ln -sfn "$dest/sw" "$bin/sw" ;;
    *) echo "left $bin/sw alone: it links to something else; run $dest/sw directly" ;;
  esac
else
  echo "left $bin/sw alone: it is not a link; run $dest/sw directly"
fi

"$dest/sw" version
case ":$PATH:" in
  *":$bin:"*) echo "try it:  sw demo" ;;
  *) echo "add $bin to your PATH, or run:  $dest/sw demo" ;;
esac
