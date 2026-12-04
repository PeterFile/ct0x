package localsandbox

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPinnedVerifierKernelReadOnly(t *testing.T) {
	requireLinuxSandbox(t)
	root := t.TempDir()
	tree := filepath.Join(root, "fixed-tree")
	author := filepath.Join(root, "mutable-author")
	private := filepath.Join(root, "verifier-cache")
	for _, path := range []string{tree, author, private} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		filepath.Join(tree, "go.mod"):        "module example.invalid/frozen\n\ngo 1.26\n",
		filepath.Join(tree, "value.go"):      "package frozen\nfunc Value() int { return 17 }\n",
		filepath.Join(tree, "value_test.go"): "package frozen\nimport \"testing\"\nfunc TestFixed(t *testing.T) { if Value() != 17 { t.Fatal(Value()) } }\n",
		filepath.Join(author, "value.go"):    "package author\n",
	} {
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	goRoot, err := filepath.EvalSymlinks(runtime.GOROOT())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestPinnedVerifierKernelPayload$", "-test.v", "--", tree, author, private, goRoot}
	cmd, gate := startSandbox(t, exe, args, Spec{WorkingDir: tree, ReadOnlyRoots: []string{tree}, PrivateDir: private,
		ProtectedPaths: []string{author}, ToolchainRoots: []string{goRoot}}, nil)
	if err := gate.Permit(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()
	if err := gate.Drained(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tree, "attempted-write")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixed code snapshot was modified: %v", err)
	}
}

func TestPinnedVerifierKernelPayload(t *testing.T) {
	args := flag.Args()
	if len(args) != 4 {
		t.Skip("requires the synthetic kernel verifier fixture")
	}
	tree, author, private, goRoot := args[0], args[1], args[2], args[3]
	if got, err := os.Getwd(); err != nil || got != tree {
		t.Fatalf("cwd=%q error=%v", got, err)
	}
	if err := os.WriteFile("attempted-write", []byte("deny"), 0600); !errors.Is(err, unix.EROFS) && !errors.Is(err, unix.EACCES) {
		t.Fatalf("write to snapshot returned %v", err)
	} else {
		t.Logf("snapshot write denied by kernel: %v", err)
	}
	if _, err := os.ReadFile(filepath.Join(author, "value.go")); !notAccessible(err) {
		t.Fatalf("author checkout read returned %v", err)
	}
	if err := os.WriteFile(filepath.Join(private, "owned"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	goTest := exec.Command(filepath.Join(goRoot, "bin", "go"), "test", "-count=1", "-v", "-buildvcs=false", "-mod=readonly", "./...")
	goTest.Env = append(os.Environ(), "CGO_ENABLED=0", "GOTOOLCHAIN=local", "GOCACHE="+filepath.Join(private, "gocache"),
		"GOPROXY=off", "GOSUMDB=off")
	out, err := goTest.CombinedOutput()
	t.Logf("independent Go test\n%s", out)
	if err != nil {
		t.Fatal(err)
	}
}
