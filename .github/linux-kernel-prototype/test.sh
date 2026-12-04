set -euo pipefail

uname -srmo
bwrap --version
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/home/.ssh" "$fixture/work/tmp" "$fixture/sibling"
printf '%s\n' synthetic-ssh > "$fixture/home/.ssh/id_fixture"
printf '%s\n' synthetic-auth > "$fixture/home/provider.json"
printf '%s\n' synthetic-sibling > "$fixture/sibling/keep.txt"
printf '%s\n' 'int answer(void); int main(void) { return answer() == 42 ? 0 : 1; }' > "$fixture/work/main.c"
printf '%s\n' 'int answer(void) { return 42; }' > "$fixture/work/lib.c"
cp .github/linux-kernel-prototype/check.py "$fixture/work/check.py"
cc -Wall -Wextra -Werror .github/linux-kernel-prototype/scope.c -o "$fixture/scope"

for mode in provider native-tool; do
  bwrap --unshare-user --unshare-ipc --unshare-pid --unshare-uts --unshare-net --die-with-parent \
    --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
    --dev /dev --proc /proc --dir /etc --ro-bind /etc/ld.so.cache /etc/ld.so.cache \
    --bind "$fixture" /probe --chdir /probe/work --clearenv --setenv PATH /usr/bin:/bin \
    --setenv HOME /probe/home --setenv TMPDIR /probe/work/tmp --setenv LC_ALL C \
    /probe/scope "$mode" /usr/bin/python3 /probe/work/check.py "$mode"
done

test "$(cat "$fixture/home/.ssh/id_fixture")" = synthetic-ssh
test "$(cat "$fixture/home/provider.json")" = synthetic-auth
test "$(cat "$fixture/sibling/keep.txt")" = synthetic-sibling
test "$(cat "$fixture/work/change-0.txt")" = 'authorized change 0'
test "$(cat "$fixture/work/change-1.txt")" = 'authorized change 1'
echo 'All synthetic canaries unchanged outside the authorized work directory.'
