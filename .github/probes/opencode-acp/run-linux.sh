set -euo pipefail
umask 077
test "$(uname -s)" = Linux
test "$(uname -m)" = x86_64
here=$(cd "$(dirname "$0")" && pwd)
evidence=$(realpath -m "$1")
bwrap --version
uname -smr
mkdir -p "$evidence"
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
archive=opencode-linux-x64.tar.gz
digest=9ddd18e3faf64eaeccf6a0fcbc96a5c7a14520ae5fd5b61e5be51d894f478b47
curl -q --fail --silent --show-error --location --max-time 80 --proto '=https' --proto-redir '=https' \
  "https://github.com/anomalyco/opencode/releases/download/v2.4.1/$archive" --output "$stage/$archive"
printf '%s  %s\n' "$digest" "$stage/$archive" | sha256sum --check >&2
tar -xzf "$stage/$archive" -C "$stage" --no-same-owner --no-same-permissions
binary=$(find "$stage" -maxdepth 4 -type f \( -name opencode -o -name opencode.exe \) -print -quit)
test -x "$binary"
file "$binary" > "$evidence/binary.txt"
python3 "$here/namespace.py" host "$binary" "$here" "$stage" "$evidence"
