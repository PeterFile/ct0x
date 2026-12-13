package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWorktreeContinuation(t *testing.T) {
	ctx := t.Context()
	source, private := reviewRepository(t)
	writeWorktreeFile(t, source, "existing", "original")
	reviewGit(t, source, "add", ".")
	reviewGit(t, source, "commit", "-qm", "base")
	base, err := ResolveWorktreeBase(ctx, source)
	must(t, err)
	first, err := CreateWorktree(ctx, source, private, "first", base)
	must(t, err)
	writeWorktreeFile(t, source, "existing", "user")
	writeWorktreeFile(t, first.Path, "existing", "member")
	writeWorktreeFile(t, first.Path, "bin", "\x00\xff\x01")
	writeWorktreeFile(t, first.Path, "ignored.txt", "private")
	var seed *WorktreeContinuation
	preview, err := VisitWorktreeDiff(ctx, source, private, "first", first, func(p WorktreePreview, d WorktreeDiff) error {
		var err error
		seed, err = d.Continuation(private, p.Branch)
		return err
	})
	must(t, err)
	defer seed.Close()
	writeWorktreeFile(t, first.Path, "existing", "later")
	next, err := CreateWorktreeFrom(ctx, source, private, "second", base, seed)
	must(t, err)
	got, err := PreviewWorktree(ctx, source, private, "second", next)
	must(t, err)
	if got != preview || reviewGit(t, next.Path, "diff", "--cached", "--name-only") != "" {
		t.Fatalf("unexpected restored tree %+v", got)
	}
	if _, err := os.Stat(filepath.Join(next.Path, "ignored.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("导入了被忽略的文件")
	}
	if _, err := git(ctx, source, "cat-file", "-e", preview.Tree); err == nil {
		t.Fatal("封存树进入原项目对象库")
	}
	if _, err := CreateWorktreeFrom(ctx, source, private, "second", base, seed); !errors.Is(err, ErrWorktreeDirty) {
		t.Fatalf("复用了已有目录 %v", err)
	}
	for _, file := range []struct{ root, name, want string }{
		{source, "existing", "user"}, {first.Path, "existing", "later"}, {next.Path, "existing", "member"}, {next.Path, "bin", "\x00\xff\x01"},
	} {
		data, err := os.ReadFile(filepath.Join(file.root, file.name))
		if err != nil || string(data) != file.want {
			t.Fatalf("%s %q %v", file.name, data, err)
		}
	}
	writeWorktreeFile(t, next.Path, "existing", "original")
	_, err = VisitWorktreeDiff(ctx, source, private, "second", next, func(_ WorktreePreview, d WorktreeDiff) error {
		d, err := d.Since(seed)
		if err != nil {
			return err
		}
		files, partial, err := d.Changes(nil)
		if err != nil {
			return err
		}
		if partial || len(files) != 1 || files[0].Path != "existing" || files[0].Additions != 1 || files[0].Deletions != 1 {
			t.Fatalf("增量差异 %+v", files)
		}
		return nil
	})
	must(t, err)
	reviewGit(t, source, "commit", "--allow-empty", "-m", "new base")
	if _, err := CreateWorktreeFrom(ctx, source, private, "third", base, seed); !errors.Is(err, ErrWorktreeReviewChanged) {
		t.Fatalf("工作树起点已变化 %v", err)
	}
}
