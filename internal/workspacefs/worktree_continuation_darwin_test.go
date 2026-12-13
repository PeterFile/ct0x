package workspacefs

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorktreeVolumeContinuation(t *testing.T) {
	ctx := t.Context()
	parent := volumeTestParent(t)
	source := filepath.Join(parent, "project")
	must(t, os.Mkdir(source, 0700))
	t.Cleanup(func() { os.RemoveAll(source) })
	newReviewRepository(t, source)
	base := reviewGit(t, source, "rev-parse", "HEAD")
	branch := reviewGit(t, source, "symbolic-ref", "HEAD")
	git, err := volumeAppleGit(ctx, parent)
	must(t, err)
	_, _, format, err := volumeSource(ctx, git, source, base, parent)
	must(t, err)
	original := reviewGit(t, source, "worktree", "list", "--porcelain")
	build := func(prior *WorktreeContinuation) WorktreeVolumeCheckout {
		t.Helper()
		dir, err := os.MkdirTemp(parent, "checkout-test-")
		must(t, err)
		t.Cleanup(func() { os.RemoveAll(dir) })
		must(t, buildVolumeCheckout(ctx, git, parent, dir, source, base, format, filepath.Join(dir, "checkout"), prior))
		checked, err := checkVolumeCheckout(ctx, WorktreeVolume{}, dir, parent, volumeCheckoutJournal{Source: source, Base: base})
		must(t, err)
		return checked
	}
	first := build(nil)
	writeWorktreeFile(t, first.WorktreePath, "first.txt", "first\n")
	var prior *WorktreeContinuation
	_, err = inspectVolumeGitSnapshot(ctx, first, parent, func(s WorktreeVolumeSnapshot, command func(...string) *exec.Cmd, _ string) error {
		d := WorktreeDiff{base: base, tree: s.Tree, command: command}
		var err error
		prior, err = d.Continuation(parent, branch)
		return err
	})
	must(t, err)
	defer prior.Close()
	second := build(prior)
	data, err := os.ReadFile(filepath.Join(second.WorktreePath, "first.txt"))
	must(t, err)
	if string(data) != "first\n" {
		t.Fatalf("未恢复上轮写入 %q", data)
	}
	writeWorktreeFile(t, second.WorktreePath, "second.txt", "second\n")
	snapshot, err := inspectVolumeGitSnapshot(ctx, second, parent, func(s WorktreeVolumeSnapshot, command func(...string) *exec.Cmd, _ string) error {
		d := WorktreeDiff{base: base, tree: s.Tree, command: command}
		increment, err := d.Since(prior)
		if err != nil {
			return err
		}
		files, partial, err := increment.Changes(nil)
		if err != nil {
			return err
		}
		if partial || len(files) != 1 || files[0].Path != "second.txt" {
			t.Fatalf("本轮改动 %+v", files)
		}
		return nil
	})
	must(t, err)
	if len(snapshot.Paths) != 2 || reviewGit(t, source, "worktree", "list", "--porcelain") != original || reviewGit(t, source, "status", "--porcelain") != "" {
		t.Fatal("私有工作树与源目录不符")
	}
}
