package workspacefs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeChangesLargePatch(t *testing.T) {
	source, private := reviewRepository(t)
	tree, err := CreateWorktree(t.Context(), source, private, "changes", "")
	must(t, err)
	writeWorktreeFile(t, tree.Path, "first.txt", "small\n")
	path := "large\tnew\nfile"
	writeWorktreeFile(t, tree.Path, path, strings.Repeat("diff --git a/n b/n\n", 240000))
	writeWorktreeFile(t, tree.Path, "z.txt", "not retained\n")
	_, err = VisitWorktreeDiff(t.Context(), source, private, "changes", tree, func(_ WorktreePreview, diff WorktreeDiff) error {
		files, partial, err := diff.Changes(nil)
		if err != nil {
			return err
		}
		if !partial || len(files) != 3 || files[0].Partial || !strings.Contains(files[0].Patch, "+small\n") ||
			files[1].Path != path || !files[1].Partial || len(files[1].Patch) > 4<<20 ||
			!strings.Contains(files[1].Patch, "+diff --git a/n b/n") || files[1].Additions != 240000 || files[1].Preexisting != nil ||
			files[2].Patch != "" || !files[2].Partial || files[2].Additions != 1 {
			t.Fatal("大文件仅应截断超限部分，保留完整的前序补丁及后续增删统计")
		}
		return nil
	})
	must(t, err)
}

func TestWorktreeChangesTypeChange(t *testing.T) {
	source, private := reviewRepository(t)
	writeWorktreeFile(t, source, "file", "before\n")
	reviewGit(t, source, "add", "file")
	reviewGit(t, source, "commit", "-m", "file")
	tree, err := CreateWorktree(t.Context(), source, private, "types", "")
	must(t, err)
	name := filepath.Join(tree.Path, "file")
	must(t, os.Remove(name))
	must(t, os.Symlink("target", name))
	writeWorktreeFile(t, tree.Path, "target", "other file\n")
	_, err = VisitWorktreeDiff(t.Context(), source, private, "types", tree, func(_ WorktreePreview, diff WorktreeDiff) error {
		files, partial, err := diff.Changes(nil)
		if err != nil {
			return err
		}
		if partial || len(files) != 2 || !strings.Contains(files[0].Patch, "-before") || !strings.Contains(files[0].Patch, "+target") ||
			strings.Contains(files[0].Patch, "+other file") || !strings.Contains(files[1].Patch, "+other file") {
			t.Fatal("文件类型变化的两个补丁段不应错位到相邻文件")
		}
		return nil
	})
	must(t, err)
}
