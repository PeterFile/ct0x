set -euo pipefail
umask 077

sources=$(cd "$(dirname "$0")" && pwd)
stage=$(mktemp -d)
evidence=$(realpath -m "${1:-${RUNNER_TEMP:-/tmp}/codex-linux-model-egress-evidence}")
mkdir "$evidence"
copy_evidence() {
  for name in control.json control.stdin.jsonl control.stdout.jsonl control.stderr.log proxy.stderr.log egress.json worker.json; do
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
go version
mkdir -p "$stage/codex" "$stage/relay" "$stage/fixture/synthetic-host" "$stage/fixture/control/profile" "$stage/fixture/control/tmp"
archive=codex-package-x86_64-unknown-linux-musl.tar.gz
url="https://github.com/openai/codex/releases/download/rust-v0.172.0/$archive"
curl -q --fail --silent --show-error --location --retry 2 --max-time 80 \
  --proto '=https' --proto-redir '=https' "$url" --output "$stage/$archive"
digest=63e3b00065ed7f62166d0522e17f663cb866a31d80d03e63365482ed34a1d991
printf '%s  %s\n' "$digest" "$stage/$archive" | sha256sum --check
tar -xf "$stage/$archive" -C "$stage/codex"
test -x "$stage/codex/bin/codex"

openssl req -x509 -newkey rsa:2048 -sha256 -nodes -days 1 -subj /CN=WorkspaceFixtureCA \
  -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' \
  -keyout "$stage/ca.key" -out "$stage/fixture/ca.pem" 2>"$stage/openssl.log"
leaf() {
  name=$1 location=$2 san=$3 serial=$4
  openssl req -newkey rsa:2048 -sha256 -nodes -subj "/CN=$name" \
    -keyout "$location.key" -out "$stage/$name.csr" 2>>"$stage/openssl.log"
  printf 'subjectAltName=%s\nbasicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=serverAuth\n' "$san" > "$stage/$name.cnf"
  openssl x509 -req -in "$stage/$name.csr" -CA "$stage/fixture/ca.pem" -CAkey "$stage/ca.key" \
    -set_serial "$serial" -days 1 -sha256 -extfile "$stage/$name.cnf" -out "$location.pem" 2>>"$stage/openssl.log"
}
leaf fixture-proxy "$stage/fixture/proxy" IP:127.0.0.1 1
leaf fixture-model "$stage/model" DNS:models.fixture.invalid 2
printf 'fixture:x:%s:%s:Fixture:/probe/fixture/control:/bin/bash\n' "$(id -u)" "$(id -g)" > "$stage/passwd"
printf 'fixture:x:%s:\n' "$(id -g)" > "$stage/group"
printf 'passwd: files\ngroup: files\nhosts: files\n' > "$stage/nsswitch.conf"
python3 "$sources/probe.py" prepare "$stage"
: > "$stage/fixture/control/profile/auth.json"
cc -std=gnu11 -Wall -Wextra -Werror -O2 "$sources/scope.c" -o "$stage/scope"
CGO_ENABLED=0 GOENV=off GO111MODULE=off GOPROXY=off GOSUMDB=off go build -o "$stage/egress" "$sources/egress.go"
"$stage/egress" host "$stage" "$sources"
python3 "$sources/verify.py" "$stage/fixture"
