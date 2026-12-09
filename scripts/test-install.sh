#!/usr/bin/env bash
# Offline, unprivileged upgrade check. Never registers or stops a systemd unit.
set -euo pipefail
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT
script="$(dirname "$0")/install.sh"
case "$(uname -m)" in x86_64) arch=amd64;; aarch64|arm64) arch=arm64;; *) exit 77;; esac
asset="emosup-linux-$arch"; pkg="$root/$asset"; dest="$root/custom install"
mkdir -p "$pkg/frontend/assets" "$dest/data/downloads" "$dest/frontend"
printf 'db-marker' > "$dest/data/emosup.db"
printf 'keep' > "$dest/personal"; printf 'keep' > "$dest/frontend/custom"
printf 'EMOSUP_PORT=8456\n' > "$dest/emosup.env"
printf 'old binary' > "$dest/emosup-server"; chmod 755 "$dest/emosup-server"
printf 'new binary' > "$pkg/emosup-server"; chmod 755 "$pkg/emosup-server"
printf 'new page' > "$pkg/frontend/index.html"; printf 'asset' > "$pkg/frontend/assets/app.js"
(cd "$root" && tar -czf "$asset.tar.gz" "$asset" && sha256sum "$asset.tar.gz" > "$asset.tar.gz.sha256")
args=(update --dir "$dest" --bundle "$root/$asset.tar.gz" --version v2 --no-systemd -y)
bash "$script" "${args[@]}"
cmp "$dest/emosup-server" "$pkg/emosup-server"; cmp "$dest/frontend/index.html" "$pkg/frontend/index.html"
grep -Fxq 'EMOSUP_PORT=8456' "$dest/emosup.env"
for rel in personal frontend/custom; do grep -Fxq keep "$dest/$rel"; done
grep -Fxq db-marker "$dest/data/emosup.db"
printf 'still running' > "$dest/emosup-server"
printf 'invalid sha256\n' > "$root/$asset.tar.gz.sha256"
if bash "$script" "${args[@]}"; then echo 'accepted bad checksum' >&2;exit 1;fi
grep -Fxq 'still running' "$dest/emosup-server"
bash "$script" uninstall --dir "$dest" --no-systemd
grep -Fxq db-marker "$dest/data/emosup.db"; grep -Fxq keep "$dest/personal"
printf 'PASS: offline update, checksum rejection and uninstall retention\n'
