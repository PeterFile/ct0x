package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

type discoveryFixture struct {
	*finder
	root, home, bin string
}

func newDiscoveryFixture(t *testing.T, goos string) discoveryFixture {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	bin := filepath.Join(root, "bin")
	system := filepath.Join(root, "system", "bin")
	mkdir(t, home)
	mkdir(t, bin)
	return discoveryFixture{
		finder: &finder{
			goos: goos,
			getenv: func(key string) string {
				return map[string]string{"HOME": home, "PATH": bin}[key]
			},
			system: []string{system},
			now:    func() time.Time { return time.Unix(2_000_000_000, 0) },
		},
		root: root, home: home, bin: bin,
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, path, text string, mode os.FileMode) string {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func script(t *testing.T, path, text string) string {
	t.Helper()
	return put(t, path, "#!/bin/sh\n"+text+"\n", 0o700)
}

func link(t *testing.T, path, target string) string {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func setTimes(t *testing.T, path string, stamp time.Time) {
	t.Helper()
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func missing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a fixture program or profile was executed")
	}
}

func TestDiscoveryPathsAreStatic(t *testing.T) {
	f := newDiscoveryFixture(t, "darwin")
	marker := filepath.Join(f.root, "profile-ran")
	shell := script(t, filepath.Join(f.root, "shell"), fmt.Sprintf("printf ran > '%s'", marker))
	override := f.getenv
	f.getenv = func(key string) string {
		switch key {
		case "PATH":
			return strings.Join([]string{"", ".", f.bin, "relative", f.bin}, string(os.PathListSeparator))
		case "SHELL":
			return shell
		default:
			return override(key)
		}
	}
	script(t, filepath.Join(f.home, ".zprofile"), fmt.Sprintf("printf ran > '%s'", marker))
	put(t, filepath.Join(f.home, ".npmrc"), "prefix="+filepath.Join(f.root, "npm")+"\n", 0o600)
	script(t, filepath.Join(f.root, "npm", "bin", "pi"), "exit 0")
	local := filepath.Join(f.home, ".local", "bin")
	mkdir(t, local)
	mkdir(t, f.system[0])
	missing(t, marker)
	if !slices.Equal(f.loginPath(), []string{f.bin, f.system[0]}) {
		t.Error("login path must keep inherited absolute directories and system defaults")
	}
	if !slices.Equal(f.userBinDirs(), []string{local}) {
		t.Error("user bin directories must include the standalone installer directory")
	}
	want := strings.Join([]string{f.bin, local, f.system[0]}, string(os.PathListSeparator))
	if f.userPath() != want || override("PATH") != f.bin {
		t.Error("user path must merge inherited, user and system paths without mutation")
	}
	if len(f.findTools("pi")) != 0 {
		t.Error("the npm configuration file must not extend discovery")
	}
	missing(t, marker)
}

func TestDiscoveryPathPublicAPI(t *testing.T) {
	f := newDiscoveryFixture(t, runtime.GOOS)
	marker := filepath.Join(f.root, "shell-ran")
	t.Setenv("SHELL", script(t, filepath.Join(f.root, "shell"), fmt.Sprintf("printf ran > '%s'", marker)))
	t.Setenv("HOME", f.home)
	for _, key := range []string{
		"XDG_DATA_HOME", "npm_config_prefix", "NPM_CONFIG_PREFIX", "VOLTA_HOME", "ASDF_DATA_DIR",
		"CARGO_HOME", "DENO_INSTALL", "PNPM_HOME", "NVM_DIR", "FNM_DIR",
		"MISE_DATA_DIR", "MISE_INSTALLS_DIR", "MISE_SHIMS_DIR", "RTX_DATA_DIR", "RTX_INSTALLS_DIR", "RTX_SHIMS_DIR",
	} {
		t.Setenv(key, "")
	}
	bun := filepath.Join(f.root, "bun")
	t.Setenv("BUN_INSTALL", bun)
	bunBin, userBin := filepath.Join(bun, "bin"), filepath.Join(f.home, ".local", "bin")
	mkdir(t, bunBin)
	mkdir(t, userBin)
	path := strings.Join([]string{".", f.bin, f.bin + "/.", "relative"}, string(os.PathListSeparator))
	t.Setenv("PATH", path)

	if got := UserBinDirs(); !slices.Equal(got, []string{bunBin, userBin}) {
		t.Errorf("UserBinDirs() = %v", got)
	}
	if got := SystemDirs("relative", f.system[0], f.system[0]+"/.", f.bin); !slices.Equal(got, []string{f.system[0], f.bin}) {
		t.Errorf("SystemDirs(paths...) = %v", got)
	}
	if got := LoginPath(); !slices.Equal(got, append([]string{f.bin}, SystemDirs()...)) {
		t.Errorf("LoginPath() = %v", got)
	}
	if got := os.Getenv("PATH"); got != path {
		t.Errorf("PATH changed to %q", got)
	}
	missing(t, marker)
}

func TestFindToolsEnumeratesVersionManagers(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			f := newDiscoveryFixture(t, goos)
			installPi := func(bin string) string {
				pkg := filepath.Join(filepath.Dir(bin), "lib", "node_modules", "@earendil-works", "pi-coding-agent")
				cli := script(t, filepath.Join(pkg, "dist", "cli.js"), "exit 0")
				put(t, filepath.Join(pkg, "package.json"), `{"name":"@earendil-works/pi-coding-agent","version":"1.5.2","bin":{"pi":"dist/cli.js"}}`, 0600)
				link(t, filepath.Join(bin, "pi"), cli)
				return physicalPath(t, cli)
			}
			nvm := filepath.Join(f.home, ".nvm")
			nvmBin := func(version string) string {
				return installPi(filepath.Join(nvm, "versions", "node", version, "bin"))
			}
			old := nvmBin("v9.9.1")
			preferred := nvmBin("v18.4.0")
			latest := nvmBin("v22.10.1")
			put(t, filepath.Join(nvm, "alias", "default"), "lts/*\n", 0o600)
			put(t, filepath.Join(nvm, "alias", "lts", "*"), "lts/hydrogen\n", 0o600)
			put(t, filepath.Join(nvm, "alias", "lts", "hydrogen"), "v18\n", 0o600)

			mise := filepath.Join(f.home, ".local", "share", "mise", "installs", "node")
			mise9 := installPi(filepath.Join(mise, "9.4.0", "bin"))
			mise20 := installPi(filepath.Join(mise, "20.19.0", "bin"))
			mise20Alias := filepath.Join(mise, "latest")
			link(t, mise20Alias, "20.19.0")
			system := installPi(f.system[0])
			if got := f.findTools("pi"); !slices.Equal(got, []string{preferred, latest, old, mise20, mise9, system}) {
				t.Error("expected nvm default, remaining Node versions in numeric order, and system fallback")
			}
			primary := link(t, filepath.Join(f.bin, "pi"), latest)
			if got := f.findTools("pi"); !slices.Equal(got, []string{latest, preferred, old, mise20, mise9, system}) {
				t.Error("the inherited PATH alias must take precedence without duplicating its target")
			}
			if got, err := f.lookPath("pi"); err != nil || got != primary {
				t.Error("LookPath must return the inherited executable")
			}
			if got := ToolIn("pi", []string{filepath.Dir(primary), f.system[0]}); got != primary {
				t.Error("ToolIn must return the first executable")
			}
		})
	}
}

func TestFindToolsIncludesHomebrewVersionsFromStaticSystemPath(t *testing.T) {
	f := newDiscoveryFixture(t, "darwin")
	prefix := filepath.Join(f.root, "brew")
	systemBin := filepath.Join(prefix, "bin")
	paths := put(t, filepath.Join(f.root, "etc", "paths"), "relative\n"+f.bin+"\n", 0600)
	fragments := filepath.Join(f.root, "etc", "paths.d")
	put(t, filepath.Join(fragments, "10-brew"), systemBin+"\n"+f.bin+"\n", 0600)
	f.system = pathConfig(paths, fragments)
	if !slices.Equal(f.system, []string{f.bin, systemBin}) {
		t.Fatalf("static system directories = %v", f.system)
	}
	var native string
	switch runtime.GOOS {
	case "darwin":
		native = "\xcf\xfa\xed\xfe"
	case "linux":
		native = "\x7fELF"
	default:
		t.Skip("Codex release discovery requires macOS or Linux")
	}
	install := func(version, body string) string {
		dir := filepath.Join(prefix, "Cellar", "codex", version)
		manifest := fmt.Sprintf(`{"layoutVersion":1,"version":%q,"variant":"codex","target":"x86_64-apple-darwin","entrypoint":"bin/codex","pathDir":"codex-path","resourcesDir":"codex-resources"}`, version)
		put(t, filepath.Join(dir, "codex-package.json"), manifest, 0600)
		return physicalPath(t, put(t, filepath.Join(dir, "bin", "codex"), body, 0o700))
	}
	old, latest := install("0.172.0", native), install("0.173.0", native)
	script(t, filepath.Join(prefix, "Cellar", "codex", "0.174.0", "bin", "codex"), "exit 1")
	spoofed := install("0.175.0", "#!/bin/sh\nexit 1\n")
	link(t, filepath.Join(systemBin, "codex"), latest)
	if got := f.findTools("codex"); !slices.Equal(got, []string{latest, old}) {
		t.Fatalf("Homebrew candidate paths = %v", got)
	}
	if got := f.version(context.Background(), "codex", old, MetadataOnly); got != "0.172.0" {
		t.Fatalf("Homebrew metadata version = %q", got)
	}
	if got := f.version(context.Background(), "codex", spoofed, MetadataOnly); got != "" {
		t.Fatalf("shell script beside codex-package.json returned metadata version = %q", got)
	}
	if version, files := ExecutableMetadata("codex", spoofed); version != "" || len(files) != 1 || files[0] != spoofed {
		t.Fatalf("shell script beside codex-package.json returned binding metadata %q %v", version, files)
	}
}

func TestFindToolsPiStandaloneRelease(t *testing.T) {
	var native string
	switch runtime.GOOS {
	case "darwin":
		native = "\xcf\xfa\xed\xfe"
	case "linux":
		native = "\x7fELF"
	default:
		t.Skip("Pi standalone discovery requires macOS or Linux")
	}
	const release = ".local/share/pi/1.5.2"
	const owner = "@earendil-works/pi-coding-agent"
	const entrypoint = "dist/bundle/cli.js"
	for _, tc := range []struct {
		name, dir, header, owner, version, entrypoint string
	}{
		{"standalone", release, native, owner, "1.5.2", entrypoint},
		{"same basename", "bin", native, "", "", ""},
		{"foreign layout", "share/pi/1.5.2", native, owner, "1.5.2", entrypoint},
		{"no manifest", release, native, "", "", ""},
		{"foreign manifest", release, native, "other", "1.5.2", entrypoint},
		{"different version", release, native, owner, "1.5.3", entrypoint},
		{"different entrypoint", release, native, owner, "1.5.2", "dist/cli.js"},
		{"shell script", release, "#!/bin/sh\nexit 1\n", owner, "1.5.2", entrypoint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDiscoveryFixture(t, runtime.GOOS)
			f.probe = func(context.Context, string) (string, error) {
				t.Fatal("automatic discovery must not probe the executable")
				return "", nil
			}
			dir := filepath.Join(f.home, tc.dir)
			path := physicalPath(t, put(t, filepath.Join(dir, "pi"), tc.header, 0o700))
			manifest := filepath.Join(filepath.Dir(path), "package.json")
			if tc.owner != "" {
				put(t, manifest, fmt.Sprintf(`{"name":%q,"version":%q,"bin":{"pi":%q}}`, tc.owner, tc.version, tc.entrypoint), 0o600)
			}
			launcher := link(t, filepath.Join(f.home, ".local", "bin", "pi"), path)
			paths := f.findTools("pi")
			version := f.version(context.Background(), "pi", launcher, MetadataOnly)
			if tc.name != "standalone" {
				if len(paths) != 0 || version != "" {
					t.Errorf("unconfirmed Pi evidence: paths %v, version %q", paths, version)
				}
				return
			}
			if !slices.Equal(paths, []string{path}) || version != tc.version {
				t.Errorf("standalone discovery = %v, %q, want %s, %q", paths, version, path, tc.version)
			}
			if boundVersion, files := ExecutableMetadata("pi", path); boundVersion != tc.version || !slices.Equal(files, []string{path, manifest}) {
				t.Errorf("binding metadata = %q, %v, want %q and executable plus manifest", boundVersion, files, tc.version)
			}
		})
	}

	t.Run("side-by-side versions", func(t *testing.T) {
		f := newDiscoveryFixture(t, runtime.GOOS)
		store := filepath.Join(f.home, ".local", "share", "pi")
		install := func(root, version, header string) string {
			dir := filepath.Join(root, version)
			put(t, filepath.Join(dir, "package.json"), fmt.Sprintf(
				`{"name":%q,"version":%q,"bin":{"pi":%q}}`, owner, version, entrypoint), 0600)
			return physicalPath(t, put(t, filepath.Join(dir, "pi"), header, 0700))
		}
		active := install(store, "1.5.2", native)
		alternate := install(store, "1.5.3", native)
		link(t, filepath.Join(f.home, ".local", "bin", "pi"), active)
		foreign := install(filepath.Join(f.root, "foreign", ".local", "share", "pi"), "1.6.0", native)
		link(t, filepath.Join(store, "1.6.0"), filepath.Dir(foreign))
		linkedExecutable := install(store, "1.7.0", native)
		if err := os.Remove(linkedExecutable); err != nil {
			t.Fatal(err)
		}
		link(t, linkedExecutable, foreign)
		install(store, "v1.8.0", native)
		install(store, "1.9.0", "#!/bin/sh\nexit 1\n")
		put(t, filepath.Join(store, "1.10.0"), native, 0700)

		check := func(want ...string) {
			t.Helper()
			if got := f.findTools("pi"); !slices.Equal(got, want) {
				t.Errorf("Pi candidates = %v, want %v", got, want)
			}
		}
		check(active, alternate)

		pkg := filepath.Join(f.bin, "node_modules", owner)
		path := script(t, filepath.Join(pkg, "dist", "cli.js"), "exit 1")
		put(t, filepath.Join(pkg, "package.json"), fmt.Sprintf(
			`{"name":%q,"version":"1.5.4","bin":{"pi":"dist/cli.js"}}`, owner), 0600)
		link(t, filepath.Join(f.bin, "pi"), path)
		check(physicalPath(t, path), active, alternate)

		linkedStore := newDiscoveryFixture(t, runtime.GOOS)
		link(t, filepath.Join(linkedStore.home, ".local", "share", "pi"), filepath.Dir(filepath.Dir(foreign)))
		if got := linkedStore.findTools("pi"); len(got) != 0 {
			t.Errorf("Pi candidates from a linked standalone store = %v, want none", got)
		}
	})

}

func TestFindToolsClaudeStandaloneReleases(t *testing.T) {
	f := newDiscoveryFixture(t, runtime.GOOS)
	f.probe = func(context.Context, string) (string, error) {
		t.Fatal("Claude Code discovery must not probe the executable")
		return "", nil
	}
	const versionDir = ".local/share/claude/versions"
	store := filepath.Join(f.home, versionDir)
	marker := filepath.Join(f.root, "claude-ran")
	body := fmt.Sprintf("printf ran > '%s'", marker)
	active := physicalPath(t, script(t, filepath.Join(store, "2.0.9"), body))
	alternate := physicalPath(t, script(t, filepath.Join(store, "2.0.10"), body))
	script(t, filepath.Join(store, "claude"), body)
	put(t, filepath.Join(store, "2.0.11"), body, 0600)
	mkdir(t, filepath.Join(store, "2.0.12"))
	foreign := script(t, filepath.Join(f.root, "foreign", versionDir, "2.0.13"), body)
	link(t, filepath.Join(store, "2.0.13"), foreign)

	if got := f.findTools("claude"); len(got) != 2 || !slices.Contains(got, active) || !slices.Contains(got, alternate) {
		t.Errorf("Claude Code candidates without a launcher = %v, want %s and %s", got, active, alternate)
	}

	launcher := link(t, filepath.Join(f.home, ".local", "bin", "claude"), active)
	inherited := script(t, filepath.Join(f.bin, "claude"), body)
	if got, want := f.findTools("claude"), []string{inherited, launcher, alternate}; !slices.Equal(got, want) {
		t.Errorf("Claude Code candidates with PATH and launcher = %v, want %v", got, want)
	}
	for _, candidate := range []struct{ path, version string }{{launcher, "2.0.9"}, {alternate, "2.0.10"}} {
		if got := f.version(context.Background(), "claude", candidate.path, MetadataOnly); got != candidate.version {
			t.Errorf("Claude Code metadata version for %s = %q, want %q", candidate.path, got, candidate.version)
		}
	}

	linkedStore := newDiscoveryFixture(t, runtime.GOOS)
	link(t, filepath.Join(linkedStore.home, versionDir), store)
	if got := linkedStore.findTools("claude"); len(got) != 0 {
		t.Errorf("Claude Code candidates from a linked version directory = %v, want none", got)
	}
	missing(t, marker)
}

func physicalPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestFindToolsRejectsConflictingInstallationEvidence(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	put(t, filepath.Join(f.home, ".codex", "config.toml"), "", 0o600)
	put(t, filepath.Join(f.home, ".config", "opencode", "opencode.json"), "{}", 0o600)
	if len(f.findTools("codex")) != 0 || len(f.findTools("opencode")) != 0 {
		t.Fatal("empty provider configuration must not count as an installation")
	}
	foreign := script(t, filepath.Join(f.root, "unrelated"), "exit 0")
	link(t, filepath.Join(f.bin, "codex"), foreign)
	misnamed := script(t, filepath.Join(f.root, "node_modules", "other", "bin", "opencode"), "exit 0")
	put(t, filepath.Join(f.root, "node_modules", "other", "package.json"), `{"name":"other","version":"9.1.0","bin":{"opencode":"bin/opencode"}}`, 0o600)
	link(t, filepath.Join(f.bin, "opencode"), misnamed)
	if len(f.findTools("codex")) != 0 {
		t.Error("an alias to an unrelated executable must be excluded")
	}
	if len(f.findTools("opencode")) != 0 {
		t.Error("an unrelated npm package exporting the same bin name must be excluded")
	}
}

func TestFindToolsRejectsEditorCopilotLauncher(t *testing.T) {
	f := newDiscoveryFixture(t, "darwin")
	editor := filepath.Join(f.root, "Visual Studio Code.app", "Contents", "Resources", "app")
	put(t, filepath.Join(editor, "product.json"), "{}", 0o600)
	shim := script(t, filepath.Join(editor, "bin", "copilot-shim", "copilot"), "exit 0")
	link(t, filepath.Join(f.bin, "copilot"), shim)
	own := script(t, filepath.Join(f.home, ".local", "bin", "copilot"), "exit 0")
	if !slices.Equal(f.findTools("copilot"), []string{own}) {
		t.Error("the editor launcher must not hide the standalone CLI")
	}
}

func TestFindToolsRejectsBrokenAndForeignShims(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	pkg := filepath.Join(f.bin, "node_modules", "opencode-ai")
	put(t, filepath.Join(pkg, "package.json"), `{"name":"opencode-ai","version":"1.1.9","bin":{"opencode":"bin/opencode"}}`, 0o600)
	shim := script(t, filepath.Join(f.bin, "opencode"), "exec \"$basedir/node_modules/opencode-ai/bin/opencode\" \"$@\"")
	assertExcluded := func() {
		t.Helper()
		if len(f.findTools("opencode")) != 0 || Version(context.Background(), "opencode", shim, MetadataOnly) != "" {
			t.Error("a missing or foreign shim target must leave installation and version unknown")
		}
	}
	assertExcluded()
	foreign := script(t, filepath.Join(f.root, "claude"), "exit 0")
	link(t, filepath.Join(pkg, "bin", "opencode"), foreign)
	assertExcluded()
	script(t, shim, fmt.Sprintf("exec '%s' \"$@\"", foreign))
	assertExcluded()
}

func TestOpenCodeInstallPathsAreReadOnly(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	marker := filepath.Join(f.root, "opencode-ran")
	body := fmt.Sprintf("printf ran > '%s'\nprintf '9.9.9\\n'", marker)
	standalone := script(t, filepath.Join(f.home, ".opencode", "bin", "opencode"), body)
	pkg := filepath.Join(f.root, "node_modules", "@opencode", "cli-linux-x64-baseline-musl")
	native := script(t, filepath.Join(pkg, "bin", "opencode"), body)
	put(t, filepath.Join(pkg, "package.json"), `{"name":"@opencode/cli-linux-x64-baseline-musl","version":"2.0.0"}`, 0o600)
	npm := link(t, filepath.Join(f.bin, "opencode"), native)
	if got := f.findTools("opencode"); !slices.Equal(got, []string{npm, standalone}) {
		t.Error("the npm v2 and off-PATH standalone installations must both be discoverable")
	}
	if got := Version(context.Background(), "opencode", npm, MetadataOnly); got != "2.0.0" {
		t.Error("OpenCode v2 platform package must report its static version")
	}
	if got := Version(context.Background(), "opencode", standalone, AllowNativeVersion); got != "" {
		t.Error("an unpackaged OpenCode version must stay unknown")
	}
	missing(t, marker)
}

func TestLookupCacheRefresh(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	path := script(t, filepath.Join(f.bin, "workbench"), "exit 0")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	setTimes(t, f.bin, f.now().Add(-time.Second))
	checkMissing := func(path string) {
		t.Helper()
		if _, err := f.lookPath(path); !errors.Is(err, exec.ErrNotFound) {
			t.Error("expected an executable lookup miss")
		}
	}
	checkMissing("workbench")
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	checkMissing("workbench")
	f.forget()
	if got, err := f.lookPath("workbench"); err != nil || got != path {
		t.Error("Forget must reveal an in-place executable permission change")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	checkMissing("workbench")
	setTimes(t, f.bin, f.now())
	checkMissing("workbench")
	script(t, path, "exit 0")
	setTimes(t, f.bin, f.now())
	if got, err := f.lookPath("workbench"); err != nil || got != path {
		t.Error("a directory inside the settle window must reveal a same-tick installation")
	}
}

func TestUnwrapUsesStaticMiseAndRtxInstallations(t *testing.T) {
	for _, manager := range []string{"mise", "rtx"} {
		t.Run(manager, func(t *testing.T) {
			f := newDiscoveryFixture(t, "linux")
			marker := filepath.Join(f.root, "manager-ran")
			command := script(t, filepath.Join(f.bin, manager), fmt.Sprintf("printf ran > '%s'", marker))
			store := filepath.Join(f.home, ".local", "share", manager)
			install := func(ver string) string {
				return script(t, filepath.Join(store, "installs", "claude", ver, "bin", "claude"), "exit 0")
			}
			pinned := install("1.2.3")
			newest := install("2.0.0")
			wrapper := script(t, filepath.Join(f.bin, "claude"), fmt.Sprintf("exec %s x \"claude@1.2.3\" -- \"claude\" \"$@\"", command))
			shim := link(t, filepath.Join(store, "shims", "claude"), command)

			if got := f.unwrap("claude", wrapper); got != pinned {
				t.Error("the script must resolve to the installed version it pins")
			}
			if got := f.unwrap("claude", shim); got != newest {
				t.Error("the static manager shim must resolve to the highest installed version")
			}
			if got := f.findTools("claude"); !slices.Equal(got, []string{pinned, newest}) {
				t.Error("manager wrappers and links must collapse to their executable versions")
			}
			script(t, wrapper, fmt.Sprintf("exec %s exec claude@9.0.0 -- claude \"$@\"", command))
			if got := f.unwrap("claude", wrapper); got != wrapper {
				t.Error("a missing pinned version must not resolve to another version")
			}
			missing(t, marker)
		})
	}
}

func TestFindNativeToolsRequiresManagedPackageEntrypoint(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	root := filepath.Join(f.home, ".local", "share", "mise")
	manager := script(t, filepath.Join(f.root, "mise"), "exit 1")
	link(t, filepath.Join(root, "shims", "pi"), manager)
	script(t, filepath.Join(root, "installs", "pi", "2.0.0", "bin", "pi"), "exit 1")
	prefix := filepath.Join(root, "installs", "pi", "1.5.2")
	pkg := filepath.Join(prefix, "lib", "node_modules", "@earendil-works", "pi-coding-agent")
	path := script(t, filepath.Join(pkg, "dist", "cli.js"), "exit 1")
	link(t, filepath.Join(prefix, "bin", "pi"), path)
	put(t, filepath.Join(pkg, "package.json"), `{"name":"@earendil-works/pi-coding-agent","version":"1.5.2"}`, 0600)
	if got := f.findTools("pi"); len(got) != 0 {
		t.Fatalf("same-name manager install and package without a declared entrypoint were discovered: %v", got)
	}
	put(t, filepath.Join(pkg, "package.json"), `{"name":"@earendil-works/pi-coding-agent","version":"1.5.2","bin":{"pi":"dist/cli.js"}}`, 0600)
	if got := f.findTools("pi"); !slices.Equal(got, []string{physicalPath(t, path)}) {
		t.Fatalf("managed Pi candidate paths = %v; want declared entrypoint %s", got, path)
	}
}

func TestVersionReadsOnlyOwnedMetadataBeforeProbing(t *testing.T) {
	f := newDiscoveryFixture(t, "darwin")
	f.probe = runVersion
	marker := func(name string) string { return filepath.Join(f.root, name+"-ran") }
	body := func(name string) string {
		return fmt.Sprintf("printf ran > '%s'\nprintf '9.1.0\\n'", marker(name))
	}
	pkg := filepath.Join(f.root, "node_modules", "@earendil-works", "pi-coding-agent")
	pi := script(t, filepath.Join(pkg, "dist", "cli.js"), body("pi"))
	put(t, filepath.Join(pkg, "package.json"), `{"name":"@earendil-works/pi-coding-agent","version":"1.5.2","bin":{"pi":"dist/cli.js"}}`, 0o600)
	piLink := link(t, filepath.Join(f.bin, "pi"), pi)

	opencode := filepath.Join(f.bin, "node_modules", "opencode-ai")
	script(t, filepath.Join(opencode, "bin", "opencode"), body("opencode"))
	put(t, filepath.Join(opencode, "package.json"), `{"name":"opencode-ai","version":"1.1.9","bin":{"opencode":"bin/opencode"}}`, 0o600)
	shim := script(t, filepath.Join(f.bin, "opencode"),
		"basedir=\"$(dirname \"$0\")\"\nexec \"$basedir/node_modules/opencode-ai/bin/opencode\" \"$@\"")
	claude := script(t, filepath.Join(f.home, ".local", "share", "claude", "versions", "2.0.9"), body("claude"))
	claudeLink := link(t, filepath.Join(f.bin, "claude"), claude)

	for _, tc := range []struct{ name, path, want string }{
		{"pi", piLink, "1.5.2"},
		{"opencode", shim, "1.1.9"},
		{"claude", claudeLink, "2.0.9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := f.version(context.Background(), tc.name, tc.path, AllowNativeVersion); got != tc.want {
				t.Errorf("version = %q, want %q from static metadata", got, tc.want)
			}
			missing(t, marker(tc.name))
		})
	}
}

func TestVersionPolicyDeniesOtherCLIsAndShellLaunchers(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	marker := filepath.Join(f.root, "cli-ran")
	body := fmt.Sprintf("printf ran > '%s'\nprintf '9.1.0\\n'", marker)
	for _, name := range []string{"claude", "opencode", "gemini", "copilot"} {
		path := script(t, filepath.Join(f.bin, name), body)
		if got := Version(context.Background(), name, path, AllowNativeVersion); got != "" {
			t.Errorf("%s must remain unknown without static version evidence", name)
		}
		missing(t, marker)
	}
	claude := filepath.Join(f.bin, "claude")
	alias := link(t, filepath.Join(f.bin, "pi"), claude)
	launcher := script(t, filepath.Join(f.bin, "codex"), fmt.Sprintf("exec '%s' \"$@\"", claude))
	for _, tc := range []struct{ name, path string }{{"pi", alias}, {"codex", launcher}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() { _ = os.Remove(marker) })
			if got := Version(context.Background(), tc.name, tc.path, AllowNativeVersion); got != "" {
				t.Error("a native name must not authorize an alias or launcher for another CLI")
			}
			missing(t, marker)
		})
	}
}

func TestVersionFailureCacheAndTimeout(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	f.probe = runVersion
	calls := filepath.Join(f.root, "calls")
	path := script(t, filepath.Join(f.bin, "codex"), fmt.Sprintf("printf x >> '%s'\nexit 4", calls))
	ctx := context.Background()
	if got := f.version(ctx, "codex", path, MetadataOnly); got != "" {
		t.Fatal("metadata-only must leave an unpackaged version unknown")
	}
	missing(t, calls)
	for i := 0; i < 2; i++ {
		if got := f.version(ctx, "codex", path, AllowNativeVersion); got != "" {
			t.Errorf("a failed probe must not supply a version, got %q", got)
		}
	}
	data, err := os.ReadFile(calls)
	if err != nil || string(data) != "x" {
		t.Error("the same failed executable must be run only once")
	}
	f.forget()
	f.version(ctx, "codex", path, AllowNativeVersion)
	data, err = os.ReadFile(calls)
	if err != nil || string(data) != "xx" {
		t.Error("Forget must retry an unchanged failed executable")
	}
	script(t, path, "printf 'codex-cli 0.172.1\\n' >&2")
	if got := f.version(ctx, "codex", path, AllowNativeVersion); got != "0.172.1" {
		t.Error("replacing a failed executable must allow the new version to be reported")
	}

	f.probe = func(ctx context.Context, path string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
		defer cancel()
		return runVersion(ctx, path)
	}
	started := filepath.Join(f.root, "started")
	slow := script(t, filepath.Join(f.bin, "pi"), fmt.Sprintf(
		"if [ ! -f '%s' ]; then printf x > '%s'; exec /bin/sleep 20; fi\nprintf '1.5.3\\n'", started, started))
	if got := f.version(ctx, "pi", slow, AllowNativeVersion); got != "" {
		t.Error("a timed out probe must leave the version unknown")
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatal("timeout fixture did not start before its deadline")
	}
	if got := f.version(ctx, "pi", slow, AllowNativeVersion); got != "1.5.3" {
		t.Error("a deadline must allow a later probe of the same executable")
	}
}

func TestVersionRejectsOutputFromFailedCommand(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	f.probe = runVersion
	path := script(t, filepath.Join(f.bin, "codex"), "printf 'codex-cli 0.172.1\\n'\nexit 1")
	if got := f.version(context.Background(), "codex", path, AllowNativeVersion); got != "" {
		t.Fatalf("failed version command returned version %q", got)
	}
}

func TestProbeDeadlineClosesInheritedOutput(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	path := script(t, filepath.Join(f.bin, "pi"), "/bin/sleep 4 &\nexit 0")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if got, err := runVersion(ctx, path); got != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Error("a descendant holding the output stream must hit the probe deadline")
	}
	if time.Since(start) > 2*time.Second {
		t.Error("waiting for inherited output exceeded the probe bound")
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("codex-cli 0.172.2")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestVersionProbesExplicitNativeExecutable(t *testing.T) {
	f := newDiscoveryFixture(t, "linux")
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	path := put(t, filepath.Join(f.bin, "codex"), string(bin), 0o700)
	if got := Version(context.Background(), "codex", path, MetadataOnly); got != "" {
		t.Error("metadata-only policy must not execute the native fixture")
	}
	if got := Version(context.Background(), "codex", path, AllowNativeVersion); got != "0.172.2" {
		t.Error("the explicit native version policy must accept the executable's version")
	}
}
