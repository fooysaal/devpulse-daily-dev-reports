#!/bin/sh
# Install devpulse and run its setup.
#   curl -fsSL https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.sh | sh
# As a dev, with the command from your manager's Team page:
#   curl -fsSL .../install.sh | sh -s -- -name 'Your Name' -token TOKEN -server http://<manager-ip>:7777
set -eu

repo="fooysaal/devpulse-daily-dev-reports"
bin_dir="${DEVPULSE_BIN_DIR:-$HOME/.local/bin}"

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) echo "devpulse: unsupported system $(uname -s); on Windows use install.ps1" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "devpulse: unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac

api="https://api.github.com/repos/$repo/releases"
version="${DEVPULSE_VERSION:-$({ curl -fsSL "$api/latest" 2>/dev/null || curl -fsSL "$api?per_page=1"; } | grep '"tag_name"' | cut -d'"' -f4)}"
if [ -z "$version" ]; then
  echo "devpulse: no release found at github.com/$repo" >&2
  exit 1
fi

asset="devpulse-$os-$arch"
base="https://github.com/$repo/releases/download/$version"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading devpulse $version ($os/$arch)..."
curl -fsSL -o "$tmp/$asset" "$base/$asset"
curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt"

expected="$(grep " $asset\$" "$tmp/checksums.txt" | cut -d' ' -f1)"
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$tmp/$asset" | cut -d' ' -f1)"
else
  actual="$(shasum -a 256 "$tmp/$asset" | cut -d' ' -f1)"
fi
if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
  echo "devpulse: checksum mismatch, not installing" >&2
  exit 1
fi

mkdir -p "$bin_dir"
install -m 755 "$tmp/$asset" "$bin_dir/devpulse"
echo "Installed $bin_dir/devpulse"
case ":$PATH:" in
  *":$bin_dir:"*) ;;
  *) echo "Add $bin_dir to your PATH to run devpulse by name." ;;
esac
echo

if (: </dev/tty) 2>/dev/null; then
  "$bin_dir/devpulse" setup "$@" </dev/tty
elif [ $# -gt 0 ]; then
  "$bin_dir/devpulse" setup "$@"
else
  echo "No terminal for questions here. Finish with: $bin_dir/devpulse setup"
fi
