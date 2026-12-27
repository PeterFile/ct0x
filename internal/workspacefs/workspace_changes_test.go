package workspacefs

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestExtractDiffPreview(t *testing.T) {
	if got := ExtractDiffPreview("", 6); got != nil {
		t.Fatalf("expected nil for empty patch, got %+v", got)
	}
	if got := ExtractDiffPreview("diff --git a/a b/b\nrename from a\nrename to b\n", 6); got != nil {
		t.Fatalf("expected nil for header-only patch, got %+v", got)
	}

	single := strings.Join([]string{
		"diff --git a/foo.go b/foo.go",
		"--- a/foo.go",
		"+++ b/foo.go",
		"@@ -10,6 +10,7 @@ func demo() {",
		" ctx1",
		" ctx2",
		" ctx3",
		"-oldLine\r",
		"+newLine1\r",
		"+newLine2",
		" tail1",
		" tail2",
		" tail3",
	}, "\n")
	p := ExtractDiffPreview(single, 6)
	if p == nil {
		t.Fatal("expected preview")
	}
	if p.Truncated || p.StartLine != 12 || len(p.Lines) != 4 {
		t.Fatalf("unexpected single-hunk preview: %+v", p)
	}
	wantLines := []domain.DiffPreviewLine{
		{Kind: "context", OldLine: 12, NewLine: 12, Text: "ctx3"},
		{Kind: "del", OldLine: 13, Text: "oldLine"},
		{Kind: "add", NewLine: 13, Text: "newLine1"},
		{Kind: "add", NewLine: 14, Text: "newLine2"},
	}
	for i, want := range wantLines {
		if p.Lines[i] != want {
			t.Fatalf("line %d = %+v, want %+v", i, p.Lines[i], want)
		}
	}

	multi := strings.Join([]string{
		"diff --git a/a.txt b/a.txt",
		"--- a/a.txt",
		"+++ b/a.txt",
		"@@ -1,2 +1,2 @@",
		"-first",
		"+FIRST",
		" keep",
		"@@ -20,3 +20,4 @@",
		" before",
		"+addedA",
		"+addedB",
		"\\ No newline at end of file",
		" after",
	}, "\n")
	mp := ExtractDiffPreview(multi, 6)
	if mp == nil || !mp.Truncated || mp.StartLine != 20 || len(mp.Lines) != 3 {
		t.Fatalf("unexpected multi-hunk preview: %+v", mp)
	}
	if mp.Lines[0].Kind != "context" || mp.Lines[1].Text != "addedA" || mp.Lines[2].Text != "addedB" || mp.Lines[2].NewLine != 22 {
		t.Fatalf("wrong multi-hunk lines: %+v", mp.Lines)
	}

	large := strings.Join([]string{
		"@@ -0,0 +1,10 @@",
		"+l1", "+l2", "+l3", "+l4", "+l5", "+l6", "+l7", "+l8", "+l9", "+l10",
	}, "\n")
	lp := ExtractDiffPreview(large, 6)
	if lp == nil || !lp.Truncated || lp.StartLine != 5 || len(lp.Lines) != 6 || lp.Lines[0].Text != "l5" || lp.Lines[5].Text != "l10" {
		t.Fatalf("unexpected truncated preview: %+v", lp)
	}

	delOnly := strings.Join([]string{
		"@@ -3,3 +0,0 @@",
		"-d1", "-d2", "-d3",
	}, "\n")
	dp := ExtractDiffPreview(delOnly, 6)
	if dp == nil || dp.Truncated || dp.StartLine != 3 || len(dp.Lines) != 3 || dp.Lines[0].OldLine != 3 || dp.Lines[0].NewLine != 0 {
		t.Fatalf("unexpected deletion preview: %+v", dp)
	}

	splitBlocks := strings.Join([]string{
		"@@ -1,6 +1,7 @@",
		"-a",
		"+A",
		" mid1",
		" mid2",
		"+tail",
		" end",
	}, "\n")
	sp := ExtractDiffPreview(splitBlocks, 6)
	if sp == nil || !sp.Truncated || len(sp.Lines) != 2 || sp.Lines[0].Text != "mid2" || sp.Lines[1].Text != "tail" {
		t.Fatalf("unexpected split-block preview: %+v", sp)
	}
}

func TestGitBranchChangesUnbornAndCommitted(t *testing.T) {
	nonGit := t.TempDir()
	if _, _, _, _, err := GitBranchChanges(t.Context(), nonGit); !errors.Is(err, ErrWorktreeUnavailable) {
		t.Fatalf("expected ErrWorktreeUnavailable for non-git dir, got %v", err)
	}

	repo := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, out, err)
		}
		return string(out)
	}
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		must(t, os.MkdirAll(filepath.Dir(p), 0700))
		must(t, os.WriteFile(p, []byte(body), 0600))
	}

	runGit("init", "-q", "-b", "main")
	write("staged.txt", "line1\n")
	write("untracked.txt", "u1\nu2\n")
	write("bin.dat", "\x00\x01\x02")
	write(".env", "SECRET=1\n")
	runGit("add", "staged.txt")

	indexBefore, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	must(t, err)

	branch, files, patches, partial, err := GitBranchChanges(t.Context(), repo)
	must(t, err)
	if branch != "main" || partial {
		t.Fatalf("unborn branch=%q partial=%t", branch, partial)
	}
	indexAfter, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	must(t, err)
	if !bytes.Equal(indexBefore, indexAfter) {
		t.Fatal("GitBranchChanges modified .git/index")
	}

	byPath := make(map[string]domain.WorkspaceFileChange)
	for _, f := range files {
		byPath[f.Path] = f
	}
	if len(byPath) != 3 {
		t.Fatalf("expected 3 unborn files (excluding .env), got %+v", files)
	}
	if _, leaked := byPath[".env"]; leaked {
		t.Fatal(".env leaked into unborn git changes")
	}
	if byPath["staged.txt"].Action != domain.LiveChangeCreated || byPath["staged.txt"].Additions != 1 || byPath["staged.txt"].Preview == nil {
		t.Fatalf("bad staged.txt: %+v", byPath["staged.txt"])
	}
	if byPath["untracked.txt"].Action != domain.LiveChangeCreated || byPath["untracked.txt"].Additions != 2 || byPath["untracked.txt"].Preview == nil || patches["untracked.txt"] == "" {
		t.Fatalf("bad untracked.txt: %+v patch=%q", byPath["untracked.txt"], patches["untracked.txt"])
	}
	if !byPath["bin.dat"].Binary || byPath["bin.dat"].Action != domain.LiveChangeCreated {
		t.Fatalf("bad bin.dat: %+v", byPath["bin.dat"])
	}

	write("keep.txt", "one\ntwo\n")
	write("drop.txt", "bye\n")
	write("old.txt", "rename content\n")
	write("sub/nested.txt", "n1\n")
	runGit("add", "staged.txt", "keep.txt", "drop.txt", "old.txt", "sub/nested.txt")
	runGit("commit", "-qm", "initial")

	write("keep.txt", "one\nchanged\nthree\n")
	must(t, os.Remove(filepath.Join(repo, "drop.txt")))
	must(t, os.Rename(filepath.Join(repo, "old.txt"), filepath.Join(repo, "renamed.txt")))
	runGit("add", "old.txt", "renamed.txt")
	write("sub/nested.txt", "n1\nn2\n")
	write("sub/new_sub.txt", "hello\n")

	branch, files, patches, partial, err = GitBranchChanges(t.Context(), repo)
	must(t, err)
	if branch != "main" || partial {
		t.Fatalf("committed branch=%q partial=%t", branch, partial)
	}
	byPath = make(map[string]domain.WorkspaceFileChange)
	for _, f := range files {
		byPath[f.Path] = f
	}
	if byPath["keep.txt"].Action != domain.LiveChangeEdited || byPath["keep.txt"].Additions != 2 || byPath["keep.txt"].Deletions != 1 || byPath["keep.txt"].Preview == nil || patches["keep.txt"] == "" {
		t.Fatalf("bad keep.txt: %+v", byPath["keep.txt"])
	}
	if byPath["drop.txt"].Action != domain.LiveChangeDeleted || byPath["drop.txt"].Deletions != 1 {
		t.Fatalf("bad drop.txt: %+v", byPath["drop.txt"])
	}
	if byPath["renamed.txt"].Action != domain.LiveChangeEdited || byPath["renamed.txt"].OldPath != "old.txt" {
		t.Fatalf("bad renamed.txt: %+v", byPath["renamed.txt"])
	}
	if byPath["sub/new_sub.txt"].Action != domain.LiveChangeCreated || byPath["sub/new_sub.txt"].Additions != 1 {
		t.Fatalf("bad sub/new_sub.txt: %+v", byPath["sub/new_sub.txt"])
	}

	subBranch, subFiles, _, _, err := GitBranchChanges(t.Context(), filepath.Join(repo, "sub"))
	must(t, err)
	if subBranch != "main" || len(subFiles) != 2 || subFiles[0].Path != "nested.txt" || subFiles[1].Path != "new_sub.txt" {
		t.Fatalf("unexpected subdir changes: branch=%q files=%+v", subBranch, subFiles)
	}

	headSHA := strings.TrimSpace(runGit("rev-parse", "--short", "HEAD"))
	runGit("checkout", "-q", "--detach", "HEAD")
	detachedBranch, _, _, _, err := GitBranchChanges(t.Context(), repo)
	must(t, err)
	if detachedBranch != headSHA {
		t.Fatalf("detached branch=%q want %q", detachedBranch, headSHA)
	}
}

func TestReadWorkspaceFile(t *testing.T) {
	root, key, _, err := ResolveRoot(t.TempDir())
	must(t, err)
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(root, rel)
		must(t, os.MkdirAll(filepath.Dir(p), 0700))
		must(t, os.WriteFile(p, data, 0600))
	}

	write("src/hello.txt", []byte("你好世界\n"))
	write("bin.dat", []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01})
	write(".env", []byte("SECRET=1\n"))
	write(".git/config", []byte("[core]\n"))
	must(t, os.Symlink("src/hello.txt", filepath.Join(root, "link.txt")))
	must(t, os.Symlink("src", filepath.Join(root, "linkdir")))

	big := bytes.Repeat([]byte("a"), maxWorkspaceFileBytes-1)
	big = append(big, []byte("中尾")...)
	write("big.txt", big)

	content, binary, deleted, truncated, err := ReadWorkspaceFile(t.Context(), root, key, "src/hello.txt")
	must(t, err)
	if content != "你好世界\n" || binary || deleted || truncated {
		t.Fatalf("unexpected text read: %q %t %t %t", content, binary, deleted, truncated)
	}

	content, binary, deleted, truncated, err = ReadWorkspaceFile(t.Context(), root, key, "missing/file.txt")
	must(t, err)
	if !deleted || content != "" || binary || truncated {
		t.Fatalf("expected deleted=true, got %q %t %t %t", content, binary, deleted, truncated)
	}

	content, binary, deleted, truncated, err = ReadWorkspaceFile(t.Context(), root, key, "bin.dat")
	must(t, err)
	if !binary || content != "" || deleted || truncated {
		t.Fatalf("expected binary=true, got %q %t %t %t", content, binary, deleted, truncated)
	}

	content, binary, deleted, truncated, err = ReadWorkspaceFile(t.Context(), root, key, "big.txt")
	must(t, err)
	if !truncated || binary || deleted || len(content) != maxWorkspaceFileBytes-1 {
		t.Fatalf("expected truncated valid utf-8 text, got len=%d binary=%t deleted=%t truncated=%t", len(content), binary, deleted, truncated)
	}

	for _, bad := range []string{"../escape", "/etc/passwd", ".env", ".git/config", "link.txt", "linkdir/hello.txt", "src"} {
		if _, _, _, _, err := ReadWorkspaceFile(t.Context(), root, key, bad); err == nil {
			t.Errorf("expected error for unsafe path %q", bad)
		}
	}
	if _, _, _, _, err := ReadWorkspaceFile(t.Context(), root, "workspace:0:0", "src/hello.txt"); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("expected ErrRootChanged for mismatched key, got %v", err)
	}
}

func TestWorktreeFileContentUsesReviewedSnapshot(t *testing.T) {
	ctx := t.Context()
	source, private := reviewRepository(t)
	base, err := ResolveWorktreeBase(ctx, source)
	must(t, err)
	tree, err := CreateWorktree(ctx, source, private, "attempt", base)
	must(t, err)
	writeWorktreeFile(t, tree.Path, "[new].txt", "snapshot")
	writeWorktreeFile(t, tree.Path, "empty.txt", "")
	writeWorktreeFile(t, tree.Path, "binary.txt", "ab\x00c")
	writeWorktreeFile(t, tree.Path, "large.txt", strings.Repeat("a", maxWorkspaceFileBytes-1)+"中文")
	writeWorktreeFile(t, tree.Path, ".env", "private")
	must(t, os.Symlink("[new].txt", filepath.Join(tree.Path, "link")))
	_, err = VisitWorktreeDiff(ctx, source, private, "attempt", tree, func(_ WorktreePreview, diff WorktreeDiff) error {
		writeWorktreeFile(t, tree.Path, "[new].txt", "later")
		for _, name := range []string{"link", "../escape", ".env", "missing.txt"} {
			if _, _, _, err := diff.FileContent(name); err == nil {
				t.Errorf("unexpected worktree content for %q", name)
			}
		}
		for name, expected := range map[string]string{
			"[new].txt": "snapshot", "empty.txt": "", "binary.txt": "", "large.txt": strings.Repeat("a", maxWorkspaceFileBytes-1),
		} {
			content, binary, truncated, err := diff.FileContent(name)
			if err != nil || content != expected || binary != (name == "binary.txt") || truncated != (name == "large.txt") {
				t.Errorf("worktree %s = %d bytes, binary=%t, truncated=%t, err=%v", name, len(content), binary, truncated, err)
			}
		}
		return nil
	})
	must(t, err)
}
