package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestPiProbeIsolationUsesBoundInstallation(t *testing.T) {
	root := canonicalPath(t.TempDir())
	entry := packageFixtureAt(t, root, "pi", `#!/bin/sh
[ "$(cat "$1")" = "package data" ] || exit 21
if cat "$2" >/dev/null 2>&1; then exit 22; fi
if (printf overwrite > "$1") 2>/dev/null; then exit 23; fi
`)
	shim := filepath.Join(root, "bin", "pi")
	if err := os.Mkdir(filepath.Dir(shim), 0700); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
basedir=%q
exec /bin/sh "$basedir/../node_modules/@earendil-works/pi-coding-agent/bin/pi" "$@"
`, filepath.Dir(shim))
	asset := filepath.Join(filepath.Dir(filepath.Dir(entry)), "resource")
	private := filepath.Join(root, "unrelated")
	for path, content := range map[string]string{
		shim: script, asset: "package data", private: "private",
		filepath.Join(root, "package.json"):       "{}",
		filepath.Join(root, "codex-package.json"): "{}",
	} {
		if err := os.WriteFile(path, []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{entry, shim} {
		dir := t.TempDir()
		binding := inspectExecutable("pi", path)
		if binding == nil {
			t.Fatalf("could not inspect %s", path)
		}
		cmd := piProbeIsolatedCommand(binding, []string{asset, private}, dir, "")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=/usr/bin:/bin", "TMPDIR=" + dir}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("package isolation for %s: %v\n%s", path, err, out)
		}
	}
}
