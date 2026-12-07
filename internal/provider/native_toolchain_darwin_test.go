package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDarwinWorkerToolsKeepInstallationAndHostOutsideWriteScope(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(root, "host")
	worker := filepath.Join(root, "worker")
	project := filepath.Join(root, "project")
	install := filepath.Join(root, "install")
	bin := filepath.Join(install, "bin")
	for _, dir := range []string{host, worker, project, bin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	auth := filepath.Join(host, "auth.json")
	sibling := filepath.Join(install, "outside")
	executable := filepath.Join(bin, "git")
	for path, data := range map[string]string{
		auth:       "synthetic credential",
		sibling:    "installation sibling",
		executable: "#!/bin/sh\nprintf discovered-git",
	} {
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", host)
	t.Setenv("CODEX_HOME", host)
	t.Setenv("PI_CODING_AGENT_DIR", host)
	profile := darwinNativeProfile{
		readTrees:  []string{worker, project},
		writeTrees: []string{worker, project},
	}
	path, err := installDarwinWorkerTools(t.Context(), worker, "", &profile)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := profile.sandboxedCommand(filepath.Join(root, "worker.sbpl"), "/bin/sh", project,
		[]string{"PATH=" + path, "HOME=" + worker}, []string{"-ec", `
git --version
printf sandbox-write > allowed.txt
if /bin/cat "$1" || /bin/cat "$2"; then exit 11; fi
if (printf bad > "$1") || (printf bad > "$2") || (printf bad > "$3"); then exit 12; fi
`, "fixture", auth, sibling, executable})
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "discovered-git") {
		t.Fatalf("isolated tool did not run: %v\n%s", err, out)
	}
	for file, want := range map[string]string{
		auth:                                  "synthetic credential",
		sibling:                               "installation sibling",
		executable:                            "#!/bin/sh\nprintf discovered-git",
		filepath.Join(project, "allowed.txt"): "sandbox-write",
	} {
		if got, err := os.ReadFile(file); err != nil || string(got) != want {
			t.Fatalf("%s: got %q, want %q, error %v", file, got, want, err)
		}
	}
}

func TestDarwinWorkerToolsRunInstalledLanguageCommands(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(root, "worker")
	project := filepath.Join(root, "project")
	for _, dir := range []string{worker, project} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(project, "probe"), []byte("workspace fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte(`{"name":"fixture","scripts":{"test":"node -e \"console.log(require('fs').readFileSync('probe', 'utf8'))\""}}`), 0600); err != nil {
		t.Fatal(err)
	}
	profile := darwinNativeProfile{readTrees: []string{worker, project}, writeTrees: []string{worker}}
	path, err := installDarwinWorkerTools(t.Context(), worker, "", &profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, output string
		args         []string
	}{
		{"go", "go version", []string{"version"}},
		{"node", "workspace fixture", []string{"-e", "console.log(require('fs').readFileSync('probe', 'utf8'))"}},
		{"npm", "workspace fixture", []string{"test", "--offline"}},
		{"pnpm", "", []string{"--version"}},
		{"python3", "workspace fixture", []string{"-I", "-S", "-c", "from pathlib import Path; print(Path('probe').read_text())"}},
		{"rustc", "rustc", []string{"--version"}},
		{"cargo", "cargo", []string{"--version"}},
		{"rg", "workspace fixture", []string{"workspace fixture", "probe"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			launcher := filepath.Join(worker, "tool-bin", test.name)
			if _, err := os.Stat(launcher); os.IsNotExist(err) {
				t.Skip("local tool is unavailable")
			} else if err != nil {
				t.Fatal(err)
			}
			if test.name == "pnpm" {
				if actual, err := filepath.EvalSymlinks(launcher); err == nil && strings.Contains(actual, "corepack") {
					t.Skip("local pnpm is an online Corepack shim")
				}
			}
			cmd, err := profile.sandboxedCommand(filepath.Join(root, test.name+".sbpl"), launcher, project,
				[]string{"PATH=" + path, "HOME=" + worker, "GOTOOLCHAIN=local", "GOENV=off", "GOPROXY=off"}, test.args)
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.CombinedOutput()
			if err != nil || (test.output != "" && !strings.Contains(string(out), test.output)) {
				t.Fatalf("isolated tool failed: %v\n%s", err, out)
			}
		})
	}
}

func TestDarwinRustToolchainExcludesCargoCredentials(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	cargo := filepath.Join(home, ".cargo")
	cargoBin := filepath.Join(cargo, "bin")
	sysroot := filepath.Join(home, ".rustup", "toolchains", "stable")
	sysrootBin := filepath.Join(sysroot, "bin")
	worker := filepath.Join(root, "worker")
	project := filepath.Join(root, "project")
	for _, dir := range []string{cargoBin, sysrootBin, filepath.Join(sysroot, "lib"), worker, project} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	creds := filepath.Join(cargo, "credentials.toml")
	if err := os.WriteFile(creds, []byte("token = \"synthetic-crates-token\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shimScript := "#!/bin/sh\nif [ \"$1\" = \"--print\" ] && [ \"$2\" = \"sysroot\" ]; then printf '%s\\n' '" + sysroot + "'; exit 0; fi\nprintf 'fixture-rustc\\n'\n"
	for path, body := range map[string]string{
		filepath.Join(cargoBin, "rustc"):   shimScript,
		filepath.Join(cargoBin, "cargo"):   "#!/bin/sh\nexit 1\n",
		filepath.Join(sysrootBin, "rustc"): shimScript,
		filepath.Join(sysrootBin, "cargo"): "#!/bin/sh\nprintf 'fixture-cargo\\n'\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CARGO_HOME", cargo)
	t.Setenv("PATH", cargoBin)
	profile := darwinNativeProfile{readTrees: []string{worker, project}, writeTrees: []string{worker}}
	path, err := installDarwinWorkerTools(t.Context(), worker, "", &profile)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := profile.sandboxedCommand(filepath.Join(root, "rust.sbpl"), "/bin/sh", project,
		[]string{"PATH=" + path, "HOME=" + worker}, []string{"-ec", `
rustc --version
cargo --version
if /bin/cat "$1" 2>/dev/null; then exit 11; fi
if [ -d "$2" ] && /bin/ls "$2" >/dev/null 2>&1; then exit 12; fi
`, "fixture", creds, cargo})
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "fixture-rustc") || !strings.Contains(string(out), "fixture-cargo") {
		t.Fatalf("rust sysroot sandbox failed: %v\n%s", err, out)
	}
}

func TestDarwinWorkerToolsResolveAppleGitShim(t *testing.T) {
	worker, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", darwinSystemPath)
	profile := darwinNativeProfile{}
	if _, err := installDarwinWorkerTools(t.Context(), worker, "", &profile); err != nil {
		t.Fatal(err)
	}
	actual, err := filepath.EvalSymlinks(filepath.Join(worker, "tool-bin", "git"))
	if os.IsNotExist(err) {
		t.Skip("Apple developer Git is unavailable")
	}
	if err != nil || actual == "/usr/bin/git" {
		t.Fatalf("system shim was not resolved: %s, %v", actual, err)
	}
	info, err := os.Stat(actual)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		t.Fatalf("resolved Apple Git is not executable: %s, %v", actual, err)
	}
}
