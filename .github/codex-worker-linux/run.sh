set -euo pipefail
umask 077

sources=$(cd "$(dirname "$0")" && pwd)
stage=$(mktemp -d)
evidence=$(realpath -m "${1:-${RUNNER_TEMP:-/tmp}/codex-worker-linux-evidence}")
mkdir "$evidence"
copy_evidence() {
  for name in     control-auth-check.json control.stdin.jsonl control.stdout.jsonl control.stderr.log     model-requests.jsonl namespace.json receipt.json worker.stdout.log worker.stderr.log; do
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
mkdir -p "$stage/codex" "$stage/fixture/control/profile" "$stage/fixture/synthetic-host" "$stage/fixture/launcher"
archive=codex-package-x86_64-unknown-linux-musl.tar.gz
url="https://github.com/openai/codex/releases/download/rust-v0.172.0/$archive"
curl -q --fail --silent --show-error --location --retry 2 --max-time 80 \
  --proto '=https' --proto-redir '=https' "$url" --output "$stage/$archive"
digest=63e3b00065ed7f62166d0522e17f663cb866a31d80d03e63365482ed34a1d991
printf '%s  %s\n' "$digest" "$stage/$archive" | sha256sum --check
tar -xf "$stage/$archive" -C "$stage/codex"
test -x "$stage/codex/bin/codex"
printf '%s\n' '{"OPENAI_API_KEY":"sk-synthetic-offline-fixture"}' > "$stage/fixture/synthetic-host/auth.json"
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
  --ro-bind "$stage/codex" /opt/codex --ro-bind "$goroot" /opt/go \
  --ro-bind "$sources" /probe/sources --ro-bind "$stage/scope" /probe/scope \
  --bind "$stage/fixture" /probe/fixture \
  --ro-bind "$stage/fixture/synthetic-host/auth.json" /probe/fixture/control/profile/auth.json \
  --chdir /probe/fixture --clearenv --setenv PATH /usr/bin:/bin \
  --setenv HOME /probe/fixture/launcher --setenv TMPDIR /probe/fixture/launcher --setenv LC_ALL C \
  /usr/bin/python3 /probe/sources/probe.py /probe/fixture
python3 "$sources/verify_receipt.py" "$stage/fixture"
