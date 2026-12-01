#!/usr/bin/env bash
# Development helper: fetch sing-box and Xray for THIS machine into a local
# directory, so the integration tests can validate rendered configs against
# the real engines. Devices get their engines from install.sh, which verifies
# pinned checksums; this script is not used there.
set -euo pipefail

SINGBOX_VER="${1:?usage: fetch-engines.sh <sing-box version> <xray version> [dest]}"
XRAY_VER="${2:?usage: fetch-engines.sh <sing-box version> <xray version> [dest]}"
DEST="${3:-.tools}"

mkdir -p "$DEST"

os="$(uname -s | tr '[:upper:]' '[:lower:]')" # darwin | linux
case "$(uname -m)" in
  arm64 | aarch64) sb_arch="arm64" xr_arch="arm64-v8a" ;;
  x86_64 | amd64) sb_arch="amd64" xr_arch="64" ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac
case "$os" in
  darwin) xr_os="macos" ;;
  linux) xr_os="linux" ;;
  *) echo "unsupported OS: $os" >&2; exit 1 ;;
esac

work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

echo ">> sing-box $SINGBOX_VER ($os/$sb_arch)"
sb_name="sing-box-${SINGBOX_VER}-${os}-${sb_arch}"
curl -fsSL "https://github.com/SagerNet/sing-box/releases/download/v${SINGBOX_VER}/${sb_name}.tar.gz" -o "$work/sb.tar.gz"
tar -xzf "$work/sb.tar.gz" -C "$work"
install -m 0755 "$work/${sb_name}/sing-box" "$DEST/sing-box"

echo ">> xray $XRAY_VER ($xr_os/$xr_arch)"
xr_zip="Xray-${xr_os}-${xr_arch}.zip"
curl -fsSL "https://github.com/XTLS/Xray-core/releases/download/v${XRAY_VER}/${xr_zip}" -o "$work/xray.zip"
# Xray publishes a digest file next to each asset; check the download against it.
curl -fsSL "https://github.com/XTLS/Xray-core/releases/download/v${XRAY_VER}/${xr_zip}.dgst" -o "$work/xray.dgst"
want="$(sed -n 's/^SHA2-256= *//p' "$work/xray.dgst" | head -n 1)"
got="$(shasum -a 256 "$work/xray.zip" | awk '{print $1}')"
if [ -z "$want" ] || [ "$want" != "$got" ]; then
  echo "xray checksum mismatch (want $want, got $got)" >&2
  exit 1
fi
unzip -oq "$work/xray.zip" -d "$work/xray"
install -m 0755 "$work/xray/xray" "$DEST/xray"

echo ">> done:"
"$DEST/sing-box" version | head -1 || true
"$DEST/xray" version | head -1 || true
