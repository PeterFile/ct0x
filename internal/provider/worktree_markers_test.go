package provider

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func TestWorktreeMarkersRequireAuthorizedFiles(t *testing.T) {
	main, extra, outside := canonicalPath(t.TempDir()), canonicalPath(t.TempDir()), canonicalPath(t.TempDir())
	first, second := filepath.Join(main, ".git"), filepath.Join(extra, ".git")
	for _, path := range []string{first, filepath.Join(outside, ".git"), filepath.Join(main, "other")} {
		if err := os.WriteFile(path, []byte("gitdir: /fixture\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scope := domain.RunBoundary{ProjectWorkDir: main, WritableRoots: []string{extra}}
	plain := scope.Fingerprint()
	scope.WorktreeMarkers = []string{first}
	if scope.Fingerprint() == plain || validateRunBoundary(&scope) != nil {
		t.Fatal("worktree marker missing from boundary")
	}
	for _, markers := range [][]string{
		{first, second}, {first, first}, {first, filepath.Join(outside, ".git")},
		{filepath.Join(main, "other")}, {filepath.Join(outside, ".git")}, {".git"},
	} {
		scope.WorktreeMarkers = markers
		if err := validateRunBoundary(&scope); !errors.Is(err, domain.Invalid) {
			t.Fatalf("markers %v: %v", markers, err)
		}
	}
	scope.WorktreeMarkers = []string{first, second}
	for _, create := range []func() error{
		func() error { return os.Symlink(first, second) },
		func() error { return os.Link(filepath.Join(outside, ".git"), second) },
		func() error { return os.Mkdir(second, 0700) },
	} {
		if err := create(); err != nil {
			t.Fatal(err)
		}
		if err := validateRunBoundary(&scope); !errors.Is(err, domain.Invalid) {
			t.Fatalf("accepted unsafe worktree marker: %v", err)
		}
		if err := os.Remove(second); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorktreeMarkerAdapter(t *testing.T) {
	args := flag.Args()
	if len(args) != 7 || args[0] != "worktree-marker-test" {
		return
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	result := "ok"
	for _, tree := range args[2:4] {
		marker := filepath.Join(tree, ".git")
		created := filepath.Join(tree, args[1])
		if _, err := os.ReadFile(marker); err != nil {
			result = "marker missing"
		}
		if err := os.WriteFile(filepath.Join(tree, "tracked"), []byte(args[1]), 0600); err != nil {
			result = "tracked blocked"
		}
		if err := os.WriteFile(created, []byte(tree), 0600); err != nil {
			result = "create blocked"
		}
		if os.WriteFile(marker, []byte("changed"), 0600) == nil || os.Rename(created, marker) == nil ||
			os.Link(marker, marker+"-link") == nil || os.Remove(marker) == nil {
			result = "marker writable"
		}
	}
	for _, dir := range args[4:] {
		if os.WriteFile(filepath.Join(dir, "ungranted"), nil, 0600) == nil {
			result = "unauthorized write"
		}
	}
	for _, source := range args[5:] {
		if os.WriteFile(filepath.Join(source, ".git", "ungranted"), nil, 0600) == nil {
			result = "source git writable"
		}
	}
	fmt.Printf("{\"version\":1,\"status\":\"succeeded\",\"text\":%q}\n", result)
	os.Exit(0)
}

func TestWorktreeMarkersProtectTwoWritableRoots(t *testing.T) {
	requireBoundaryOrSkip(t)
	if runtime.GOOS == "linux" && os.Getenv("AW_REQUIRE_LINUX_SANDBOX") != "1" {
		if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
			t.Skip("bubblewrap unavailable")
		}
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := canonicalPath(t.TempDir())
	data := filepath.Join(base, "data")
	private := filepath.Join(data, "worktrees")
	if err := os.MkdirAll(private, 0700); err != nil {
		t.Fatal(err)
	}
	var trees, sources, markers []string
	var original [][]byte
	for _, name := range []string{"server", "client"} {
		source := filepath.Join(base, name)
		if err := os.Mkdir(source, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, "tracked"), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "tracked"}, {"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "initial"}} {
			cmd := exec.CommandContext(t.Context(), "git", args...)
			cmd.Dir = source
			cmd.Env = append(cleanProcessEnv(os.Environ(), source), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		tree, err := workspacefs.CreateWorktree(t.Context(), source, private, domain.ID(name), "")
		if err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(tree.Path, ".git")
		content, err := os.ReadFile(marker)
		if err != nil {
			t.Fatal(err)
		}
		trees, sources = append(trees, tree.Path), append(sources, source)
		markers, original = append(markers, marker), append(original, content)
	}

	scope := &domain.RunBoundary{DataDir: data, ProjectWorkDir: trees[0], WritableRoots: trees[1:], ProtectedHomes: sources, WorktreeMarkers: markers}
	req := domain.RunRequest{ProviderID: "worktrees", SessionID: "multi", ClaimToken: "local", CWD: trees[0], Prompt: "write", SingleUse: true, Boundary: scope}
	modes := []string{"direct", "scoped"}
	if runtime.GOOS == "linux" {
		modes = append(modes, "direct-pty")
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			if mode == "scoped" {
				requireProductionOfflineSandbox(t)
			}
			d := AdapterDescriptor{ID: req.ProviderID, Version: "1.0", Path: canonicalPath(program), RuntimeDir: data,
				Transport: TransportNonInteractive, NoAccount: true, Timeout: 20 * time.Second,
				Capabilities: domain.DriverCapabilities{Workspace: true, Direct: mode != "scoped"},
				Args:         []string{"-test.run=^TestWorktreeMarkerAdapter$", "--", "worktree-marker-test", mode, trees[0], trees[1], private, sources[0], sources[1]}}
			if mode == "direct-pty" {
				d.Transport, d.PTYAgent = TransportPTY, true
			}
			driver, err := NewAdapterDriver(d)
			if err != nil {
				t.Fatal(err)
			}
			r := NewDriverRegistry()
			defer r.Close()
			if err := r.Register(driver); err != nil {
				t.Fatal(err)
			}
			if mode == "direct" {
				denied := errors.New("launch denied")
				rejected, err := r.Run(t.Context(), req, func(e domain.ProviderEvent) error {
					if e.Process != nil {
						return denied
					}
					return nil
				})
				if !errors.Is(err, denied) || rejected.State != domain.RunNotStarted {
					t.Fatalf("rejected launch: state=%s err=%v", rejected.State, err)
				}
				for _, tree := range trees {
					if _, err := os.Lstat(filepath.Join(tree, mode)); !os.IsNotExist(err) {
						t.Fatal("worker ran before receiving a permit")
					}
				}
			}
			receipt, err := r.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
			if mode == "direct-pty" {
				if !errors.Is(err, domain.Unavailable) || receipt.State != domain.RunNotStarted || receipt.Process.PID != 0 {
					t.Fatalf("ungated PTY launch: state=%s err=%v", receipt.State, err)
				}
				return
			}
			if err != nil || receipt.State != domain.RunSucceeded || receipt.BoundaryEnforcement != domain.BoundaryEnforced || receipt.Text != "ok" {
				t.Fatalf("run=%s boundary=%s result=%s reason=%s err=%v", receipt.State, receipt.BoundaryEnforcement, receipt.Text, receipt.Reason, err)
			}
			for i, tree := range trees {
				for path, want := range map[string][]byte{
					markers[i]: original[i], filepath.Join(tree, "tracked"): []byte(mode), filepath.Join(tree, mode): []byte(tree),
					filepath.Join(sources[i], "tracked"): []byte("original"),
				} {
					if body, err := os.ReadFile(path); err != nil || !bytes.Equal(body, want) {
						t.Errorf("%s = %q, want %q (err=%v)", path, body, want, err)
					}
				}
			}
		})
	}
}
