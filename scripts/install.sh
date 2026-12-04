#!/usr/bin/env bash
set -euo pipefail

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) echo "This installer supports Linux and macOS." >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "This installer supports x64 and ARM64." >&2; exit 1 ;;
esac

workdir="$(mktemp -d)"
trap 'rm -rf "$workdir"' EXIT
bin_dir="$HOME/.local/bin"
url="https://github.com/bntso/hclconfig/releases/latest/download/hclconfig-$os-$arch.tar.gz"
curl -fsSL "$url" -o "$workdir/hclconfig.tar.gz"
tar -xzf "$workdir/hclconfig.tar.gz" -C "$workdir" hclconfig
mkdir -p "$bin_dir"
install -m 755 "$workdir/hclconfig" "$bin_dir/hclconfig"
printf 'Installed %s\n' "$bin_dir/hclconfig"
case ":$PATH:" in
  *":$bin_dir:"*) ;;
  *) printf 'Add %s to PATH or invoke the executable by its full path.\n' "$bin_dir" ;;
esac
