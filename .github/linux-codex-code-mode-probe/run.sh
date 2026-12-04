#!/usr/bin/env bash
set -euo pipefail

record_dir=${1:?supply a new absolute evidence directory}
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
archive=codex-package-x86_64-unknown-linux-musl.tar.gz
curl -q --fail --silent --show-error --location --retry 2 --connect-timeout 10 --max-time 80 --proto '=https' --proto-redir '=https' \
  "https://github.com/openai/codex/releases/download/rust-v0.172.0/$archive" --output "$scratch/$archive"
printf '63e3b00065ed7f62166d0522e17f663cb866a31d80d03e63365482ed34a1d991  %s\n' "$scratch/$archive" | sha256sum --check
tar -xf "$scratch/$archive" -C "$scratch" --no-same-owner --no-same-permissions
sha256sum "$scratch/bin/codex" "$scratch/bin/codex-code-mode-host"
CGO_ENABLED=0 go build -o "$scratch/probe" ./.github/linux-codex-code-mode-probe
python3 .github/linux-codex-code-mode-probe/fixture.py --probe "$scratch/probe" \
  --codex "$scratch/bin/codex" --helper "$scratch/bin/codex-code-mode-host" --out "$record_dir"
