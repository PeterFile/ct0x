set -euo pipefail
umask 077

sources=$(cd "$(dirname "$0")" && pwd)
evidence=$(realpath -m "${1:-${RUNNER_TEMP:-/tmp}/pi-worker-linux-evidence}")
case "${2:-}" in
  "") driver=probe.py ;;
  --startup-only) driver=startup.py ;;
  *) exit 2 ;;
esac
mkdir "$evidence"
stage=$(mktemp -d)
copy_evidence() {
  for name in namespace.json receipt.json model-port.txt pi.stdin.jsonl pi.stdout.jsonl pi.stderr \
    mock-requests.jsonl mock-responses.jsonl worker.jsonl worker.stderr startup.json \
    outer-version.stdout outer-version.stderr outer-version.strace \
    landlock-version.stdout landlock-version.stderr landlock-version.strace \
    outer-version-traced.stdout outer-version-traced.stderr landlock-version-traced.stdout landlock-version-traced.stderr; do
    if test -f "$stage/fixture/$name"; then
      cp -- "$stage/fixture/$name" "$evidence/$name"
    fi
  done
  rm -rf -- "$stage"
}
trap copy_evidence EXIT

test "$(uname -s)" = Linux
test "$(uname -m)" = x86_64
uname -srmo
bwrap --version
goroot=$(go env GOROOT)
go version
mkdir -p "$stage/pi" "$stage/fixture/control/profile" "$stage/fixture/protected" "$stage/fixture/launcher"
archive=pi-linux-x64.tar.gz
url="https://github.com/earendil-works/pi/releases/download/v1.5.2/$archive"
digest=811c6f2c9e7aaee252b5404252e556fb713aa209c1f7f924226aa77d4ef70cb5
curl -q --fail --silent --show-error --location --retry 2 --max-time 80 \
  --proto '=https' --proto-redir '=https' "$url" --output "$stage/$archive"
printf '%s  %s\n' "$digest" "$stage/$archive" | sha256sum --check
printf '%s  %s\n' "$digest" "$archive" > "$evidence/upstream-sha256.txt"
tar -xf "$stage/$archive" -C "$stage/pi" --no-same-owner --no-same-permissions
binary=$(find "$stage/pi" -mindepth 1 -maxdepth 2 -type f -name pi -print -quit)
test -n "$binary"
test -x "$binary"
inside_binary="/opt/pi/${binary#"$stage/pi/"}"
printf '%s\n' '{"local-model":{"type":"api_key","key":"synthetic-local-only-api-key"}}' > "$stage/fixture/protected/auth.json"
: > "$stage/fixture/control/profile/auth.json"
printf 'fixture:x:%s:%s:Fixture:/probe/fixture/launcher:/bin/bash\n' "$(id -u)" "$(id -g)" > "$stage/passwd"
printf 'fixture:x:%s:\n' "$(id -g)" > "$stage/group"
printf 'passwd: files\ngroup: files\nhosts: files\n' > "$stage/nsswitch.conf"
cc -std=gnu11 -Wall -Wextra -Werror -O2 "$sources/scope.c" -o "$stage/scope"

bwrap --unshare-user --unshare-ipc --unshare-pid --unshare-uts --unshare-net \
  --die-with-parent --new-session --disable-userns \
  --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
  --dev /dev --proc /proc --dir /etc --ro-bind /etc/ld.so.cache /etc/ld.so.cache \
  --ro-bind "$stage/passwd" /etc/passwd --ro-bind "$stage/group" /etc/group \
  --ro-bind "$stage/nsswitch.conf" /etc/nsswitch.conf \
  --ro-bind "$stage/pi" /opt/pi --ro-bind "$goroot" /opt/go \
  --ro-bind "$sources" /probe/sources --ro-bind "$stage/scope" /probe/scope \
  --bind "$stage/fixture" /probe/fixture \
  --ro-bind "$stage/fixture/protected/auth.json" /probe/fixture/control/profile/auth.json \
  --chdir /probe/fixture --clearenv --setenv PATH /usr/bin:/bin \
  --setenv HOME /probe/fixture/launcher --setenv TMPDIR /probe/fixture/launcher --setenv LC_ALL C \
  /usr/bin/python3 "/probe/sources/$driver" /probe/fixture "$inside_binary" "$(readlink /proc/self/ns/net)"
