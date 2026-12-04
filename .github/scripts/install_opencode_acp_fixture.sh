#!/usr/bin/env bash
set -euo pipefail
umask 077

test "$(uname -s)" = Linux
test "$(uname -m)" = x86_64
install_dir=$(realpath -m "$1")
mkdir -p "$install_dir"
archive=opencode-linux-x64.tar.gz
curl -q --fail --silent --show-error --location --retry 2 --max-time 50 --connect-timeout 8 --proto '=https' --proto-redir '=https' \
  "https://github.com/anomalyco/opencode/releases/download/v2.4.1/$archive" --output "$install_dir/$archive"
printf '9ddd18e3faf64eaeccf6a0fcbc96a5c7a14520ae5fd5b61e5be51d894f478b47  %s\n' "$install_dir/$archive" | sha256sum --check >&2
tar -xzf "$install_dir/$archive" -C "$install_dir" --no-same-owner --no-same-permissions
test -x "$install_dir/opencode"
printf '%s\n' "$install_dir/opencode"
