//go:build unix

package workspacefs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type pinnedVerificationFixture struct {
	source    string
	worktrees string
	store     string
	target    string
	worktree  domain.Worktree
	binding   PinnedVerificationBinding
}

func newPinnedVerificationFixture(t *testing.T, objectFormat ...string) pinnedVerificationFixture {
	t.Helper()
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	fixture := pinnedVerificationFixture{
		source: filepath.Join(dir, "source"), worktrees: filepath.Join(dir, "authors"),
		store: filepath.Join(dir, "store"), target: filepath.Join(dir, "verifiers"),
		binding: PinnedVerificationBinding{Scope: domain.Scope{ProjectID: "project", ChannelID: "channel", ThreadID: "thread"},
			TaskID: "task", AttemptID: "attempt", SubmissionID: "submission"},
	}
	for _, name := range []string{fixture.source, fixture.worktrees, fixture.store, fixture.target} {
		must(t, os.Mkdir(name, 0700))
	}
	call := func(args ...string) string {
		t.Helper()
		out, err := git(ctx, fixture.source, args...)
		must(t, err)
		return strings.TrimSpace(out)
	}
	initArgs := []string{"init", "-q", "-b", "master"}
	if len(objectFormat) != 0 {
		initArgs = append(initArgs, "--object-format="+objectFormat[0])
	}
	call(initArgs...)
	for name, text := range map[string]string{
		".gitattributes": "required.txt export-ignore\n",
		"go.mod":         "module example.invalid/pinned-verification\n\ngo 1.26.0\n",
		"required.txt":   "required despite export-ignore\n",
		"value.go":       "package verification\nfunc Value() int { return 1 }\n",
		"value_test.go": `package verification
import ("os"; "testing")
func TestSubmittedTree(t *testing.T) {
	if value := Value(); value != 7 { t.Fatalf("returned %d", value) }
	if data, err := os.ReadFile("required.txt"); err != nil || string(data) != "required despite export-ignore\n" {
		t.Fatalf("fixed artifact bytes %q: %v", data, err)
	}
	if _, err := os.Stat(".git"); !os.IsNotExist(err) { t.Fatalf("unexpected original Git metadata: %v", err) }
}`,
	} {
		must(t, os.WriteFile(filepath.Join(fixture.source, name), []byte(text), 0600))
	}
	call("add", "-A")
	call("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "base")
	fixture.worktree, err = CreateWorktree(ctx, fixture.source, fixture.worktrees, fixture.binding.AttemptID, "")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(fixture.worktree.Path, "value.go"), []byte("package verification\nfunc Value() int { return 7 }\n"), 0600))
	must(t, os.WriteFile(filepath.Join(fixture.worktree.Path, "script"), []byte("#!/bin/sh\nexit 0\n"), 0755))
	must(t, os.Symlink("required.txt", filepath.Join(fixture.worktree.Path, "aliased.txt")))
	return fixture
}

func (f pinnedVerificationFixture) seal(t *testing.T) (WorktreePreview, PinnedVerificationRef) {
	t.Helper()
	preview, ref, err := SealPinnedVerification(context.Background(), f.source, f.worktrees, f.store, f.binding, f.worktree)
	must(t, err)
	if preview.Branch != "refs/heads/master" || preview.BaseCommit != f.worktree.BaseCommit ||
		preview.Tree != ref.Tree || !strings.Contains(preview.Patch, "return 7") {
		t.Fatalf("inconsistent verification seal: %+v %+v", preview, ref)
	}
	return preview, ref
}

func TestPinnedVerificationSourceIndependence(t *testing.T) {
	f := newPinnedVerificationFixture(t)
	preview, ref := f.seal(t)
	ctx := context.Background()
	if out, err := git(ctx, f.source, "cat-file", "-t", preview.Tree); err == nil {
		t.Fatalf("published change into source repository: %s", out)
	}
	must(t, os.WriteFile(filepath.Join(f.worktree.Path, "value.go"), []byte("package verification\nfunc Value() int { return 88 }\n"), 0600))
	must(t, os.Rename(f.source, f.source+"-moved"))
	must(t, os.Rename(f.worktree.Path, f.worktree.Path+"-moved"))

	first, err := MaterializePinnedVerification(ctx, f.store, f.target, ref, f.binding)
	must(t, err)
	defer first.Close()
	second, err := MaterializePinnedVerification(ctx, f.store, f.target, ref, f.binding)
	must(t, err)
	defer second.Close()
	if !filepath.IsAbs(first.Path) || first.ResourceKey == "" || first.Path == second.Path || first.ResourceKey == second.ResourceKey {
		t.Fatalf("materializations share a path or physical identity: %+v %+v", first, second)
	}
	data, err := os.ReadFile(filepath.Join(first.Path, "aliased.txt"))
	must(t, err)
	if string(data) != "required despite export-ignore\n" {
		t.Fatalf("relative symlink target was omitted: %q", data)
	}
	info, err := os.Stat(filepath.Join(first.Path, "script"))
	must(t, err)
	if info.Mode().Perm() != 0755 {
		t.Fatalf("executable mode lost: %v", info.Mode())
	}

	goCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	goTest := exec.CommandContext(goCtx, "go", "test", "-count=1", "-buildvcs=false", "-mod=readonly", "./...")
	goTest.Dir = first.Path
	goTest.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off")
	if out, err := goTest.CombinedOutput(); err != nil {
		t.Fatalf("real Go test in fixed tree: %v\n%s", err, out)
	}

	must(t, first.Close())
	must(t, first.Close())
	if _, err := os.Stat(first.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("closed materialization remained: %v", err)
	}
	if _, err := os.Stat(second.Path); err != nil {
		t.Fatalf("removed a different verifier's materialization: %v", err)
	}
}

func TestPinnedVerificationRejectsScopeMismatchAndTampering(t *testing.T) {
	f := newPinnedVerificationFixture(t)
	_, ref := f.seal(t)
	ctx := context.Background()
	for _, wrong := range []PinnedVerificationBinding{
		{Scope: domain.Scope{ProjectID: "another", ChannelID: "channel", ThreadID: "thread"}, TaskID: f.binding.TaskID,
			AttemptID: f.binding.AttemptID, SubmissionID: f.binding.SubmissionID},
		{Scope: f.binding.Scope, TaskID: f.binding.TaskID, AttemptID: f.binding.AttemptID, SubmissionID: "new-submission"},
	} {
		if got, err := MaterializePinnedVerification(ctx, f.store, f.target, ref, wrong); got != nil || !errors.Is(err, ErrPinnedVerificationInvalid) {
			t.Fatalf("mismatched scope materialized: %+v %v", got, err)
		}
	}

	store, err := openPinnedVerificationStore(f.store)
	must(t, err)
	manifest, err := loadPinnedVerificationManifest(store, ref, f.binding)
	must(t, err)
	must(t, store.Close())
	pack := filepath.Join(f.store, "blobs", manifest.PackSHA256)
	bytes, err := os.ReadFile(pack)
	must(t, err)
	bytes[len(bytes)/2] ^= 1
	must(t, os.Chmod(pack, 0600))
	must(t, os.WriteFile(pack, bytes, 0600))
	must(t, os.Chmod(pack, 0400))
	if got, err := MaterializePinnedVerification(ctx, f.store, f.target, ref, f.binding); got != nil || !errors.Is(err, ErrPinnedVerificationInvalid) {
		t.Fatalf("tampered pack materialized: %+v %v", got, err)
	}
	staged, err := os.ReadDir(f.target)
	must(t, err)
	if len(staged) != 0 {
		t.Fatalf("failed materializations left staging directories: %v", staged)
	}
}

func TestPinnedVerificationRefusesExternalFilter(t *testing.T) {
	f := newPinnedVerificationFixture(t)
	ctx := context.Background()
	marker := filepath.Join(filepath.Dir(f.source), "executed-filter")
	_, err := git(ctx, f.source, "config", "filter.custom.clean", "touch "+marker)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(f.worktree.Path, ".gitattributes"), []byte("value.go filter=custom\n"), 0600))
	_, ref, err := SealPinnedVerification(ctx, f.source, f.worktrees, f.store, f.binding, f.worktree)
	if ref != (PinnedVerificationRef{}) || !errors.Is(err, ErrWorktreeFilters) {
		t.Fatalf("configured external filter did not fail closed: %+v %v", ref, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("external filter was executed: %v", err)
	}
}

func TestPinnedVerificationSHA256Objects(t *testing.T) {
	f := newPinnedVerificationFixture(t, "sha256")
	preview, ref := f.seal(t)
	if len(preview.Tree) != 64 {
		t.Fatalf("SHA-256 object ID missing: %s", preview.Tree)
	}
	tree, err := MaterializePinnedVerification(context.Background(), f.store, f.target, ref, f.binding)
	must(t, err)
	defer tree.Close()
	file, err := os.ReadFile(filepath.Join(tree.Path, "value.go"))
	must(t, err)
	if !strings.Contains(string(file), "return 7") {
		t.Fatalf("wrong SHA-256 snapshot bytes: %q", file)
	}
}

func TestPinnedVerificationRejectsEscapingLink(t *testing.T) {
	f := newPinnedVerificationFixture(t)
	link := filepath.Join(f.worktree.Path, "external")
	must(t, os.Symlink("../separate-project", link))
	_, ref := f.seal(t)
	tree, err := MaterializePinnedVerification(context.Background(), f.store, f.target, ref, f.binding)
	if tree != nil || !errors.Is(err, ErrPinnedVerificationEntry) {
		t.Fatalf("out-of-root symbolic link was materialized: %+v %v", tree, err)
	}
	paths, err := os.ReadDir(f.target)
	must(t, err)
	if len(paths) != 0 {
		t.Fatalf("rejected symbolic link left a runnable tree: %v", paths)
	}
}
