//go:build linux

package provider

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDiscoverLinuxToolchainRoots(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	cargo := filepath.Join(home, ".cargo")
	cargoBin := filepath.Join(cargo, "bin")
	goRoot := filepath.Join(root, "go-tool")
	nodeRoot := filepath.Join(root, "node-tool")
	rustSysroot := filepath.Join(home, ".rustup", "toolchains", "stable")
	blockedRoot := filepath.Join(root, "blocked-tool")
	for _, dir := range []string{
		cargoBin,
		filepath.Join(goRoot, "bin"),
		filepath.Join(nodeRoot, "bin"),
		filepath.Join(rustSysroot, "bin"),
		filepath.Join(blockedRoot, "bin"),
	} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(goRoot, "bin", "go"):         "#!/bin/sh\nexit 0\n",
		filepath.Join(nodeRoot, "bin", "node"):     "#!/bin/sh\nexit 0\n",
		filepath.Join(nodeRoot, "bin", "pnpm"):     "#!/bin/sh\nexit 0\n",
		filepath.Join(blockedRoot, "bin", "rg"):    "#!/bin/sh\nexit 0\n",
		filepath.Join(cargoBin, "cargo"):           "#!/bin/sh\nexit 0\n",
		filepath.Join(cargoBin, "rustc"):           "#!/bin/sh\nprintf '%s\\n' '" + rustSysroot + "'\n",
		filepath.Join(rustSysroot, "bin", "rustc"): "#!/bin/sh\nexit 0\n",
		filepath.Join(rustSysroot, "bin", "cargo"): "#!/bin/sh\nexit 0\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CARGO_HOME", cargo)
	t.Setenv("PATH", filepath.Join(goRoot, "bin")+":"+filepath.Join(nodeRoot, "bin")+":"+cargoBin+":"+filepath.Join(blockedRoot, "bin"))

	got := discoverLinuxToolchainRoots(goRoot, []string{blockedRoot})
	for _, want := range []string{goRoot, nodeRoot, rustSysroot} {
		if !slices.Contains(got, want) {
			t.Fatalf("missing toolchain root %q in %v", want, got)
		}
	}
	for _, forbidden := range []string{cargo, blockedRoot, "/usr", "/"} {
		if slices.Contains(got, forbidden) {
			t.Fatalf("unexpected root %q included in %v", forbidden, got)
		}
	}
}
