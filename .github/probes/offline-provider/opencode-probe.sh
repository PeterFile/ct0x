set -euo pipefail
umask 077

test "$(uname -s)" = Linux
test "$(uname -m)" = x86_64
sources=$(cd "$(dirname "$0")" && pwd)
output=$(realpath -m "$1")
mkdir -p "$output"
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
archive=opencode-linux-x64.tar.gz
digest=9ddd18e3faf64eaeccf6a0fcbc96a5c7a14520ae5fd5b61e5be51d894f478b47
url="https://github.com/anomalyco/opencode/releases/download/v2.4.1/$archive"
curl -q --fail --silent --show-error --location --retry 2 --max-time 80 \
  --proto '=https' --proto-redir '=https' "$url" --output "$stage/$archive"
printf '%s  %s\n' "$digest" "$stage/$archive" | sha256sum --check
printf '%s  %s\n' "$digest" "$archive" > "$output/upstream-sha256.txt"
mkdir "$stage/files"
tar -xf "$stage/$archive" -C "$stage/files" --no-same-owner --no-same-permissions
binary=$(find "$stage/files" -maxdepth 3 -type f \( -name opencode -o -name opencode.exe \) -print -quit)
test -n "$binary"
test -x "$binary"
printf 'fixture:x:%s:%s:Fixture:/tmp:/bin/bash\n' "$(id -u)" "$(id -g)" > "$stage/passwd"
printf 'fixture:x:%s:\n' "$(id -g)" > "$stage/group"
printf 'passwd: files\ngroup: files\nhosts: files\n' > "$stage/nsswitch.conf"

bwrap --version
timeout --signal=TERM --kill-after=5s 110s \
  bwrap --unshare-user --unshare-ipc --unshare-pid --unshare-uts --unshare-net \
  --die-with-parent --new-session --disable-userns \
  --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
  --dev /dev --proc /proc --tmpfs /tmp --dir /etc --ro-bind /etc/ld.so.cache /etc/ld.so.cache \
  --ro-bind "$stage/passwd" /etc/passwd --ro-bind "$stage/group" /etc/group \
  --ro-bind "$stage/nsswitch.conf" /etc/nsswitch.conf \
  --ro-bind "$binary" /opt/opencode --ro-bind "$sources/opencode-probe.py" /opt/opencode-probe.py \
  --bind "$output" /evidence --chdir /tmp --clearenv --setenv PATH /usr/bin:/bin \
  /usr/bin/python3 /opt/opencode-probe.py /evidence /opt/opencode "$(readlink /proc/self/ns/net)"
