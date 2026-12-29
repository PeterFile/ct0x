package workspacefs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestArtifactFilesPinContentAndScope(t *testing.T) {
	root := nativeTestRoot(t, t.TempDir())
	start, err := ObserveProject(t.Context(), root)
	must(t, err)
	large := bytes.Repeat([]byte("a"), maxSampleBytes+1)
	write := func(name string, b []byte) {
		t.Helper()
		must(t, os.WriteFile(filepath.Join(root.Path, name), b, 0600))
	}
	write("page.html", []byte("original"))
	write("large.bin", large)
	write(".env.local", []byte("private"))
	write("id_ed25519", []byte("private"))
	write("note.txt", []byte("body"))
	must(t, os.Symlink("note.txt", filepath.Join(root.Path, "redirect")))
	_, _, files, err := start.CaptureChanges(t.Context(), nil)
	must(t, err)
	dir, err := files.Open()
	must(t, err)
	defer dir.Close()
	body := func(r io.Reader, n int64) error {
		b, err := io.ReadAll(r)
		if n != int64(len(b)) || string(b) != "original" && !bytes.Equal(b, large) {
			t.Fatalf("内容不符 %d", len(b))
		}
		return err
	}
	must(t, dir.Read("large.bin", body))
	write("page.html", []byte("modified"))
	must(t, dir.Read("page.html", body))
	for _, name := range []string{".env.local", "id_ed25519", "redirect", "../note.txt", "missing", "/outside", ".git/config", "secrets.json"} {
		if err := dir.Read(name, body); !errors.Is(err, ErrPath) {
			t.Fatalf("读取未授权路径 %s %v", name, err)
		}
	}
	must(t, os.Link(filepath.Join(root.Path, "note.txt"), filepath.Join(root.Path, "link")))
	if err := dir.Read("note.txt", body); !errors.Is(err, ErrConflict) {
		t.Fatalf("未拒绝硬链接 %v", err)
	}
	write("large.bin", bytes.Repeat([]byte("b"), len(large)))
	if err := dir.Read("large.bin", func(r io.Reader, n int64) error { _, err := io.Copy(io.Discard, r); return err }); !errors.Is(err, ErrConflict) {
		t.Fatalf("未拒绝已改变的大文件 %v", err)
	}
}

func TestArtifactInventoryBeyondPatchPage(t *testing.T) {
	root := nativeTestRoot(t, t.TempDir())
	before, err := ObserveProject(t.Context(), root)
	must(t, err)
	for i := range maxChangeFiles + 1 {
		must(t, os.WriteFile(filepath.Join(root.Path, fmt.Sprintf("%05d", i)), nil, 0600))
	}
	files, partial, inventory, err := before.CaptureChanges(t.Context(), nil)
	must(t, err)
	if !partial || len(files) != maxChangeFiles || len(inventory.Changes) != maxChangeFiles+1 {
		t.Fatalf("收录被补丁页截断 %d %t %d", len(files), partial, len(inventory.Changes))
	}
}

func TestWorktreeArtifactSnapshot(t *testing.T) {
	ctx := t.Context()
	root := nativeTestRoot(t, t.TempDir())
	_, err := git(ctx, root.Path, "init", "-q")
	must(t, err)
	write := func(name, body string) {
		must(t, os.WriteFile(filepath.Join(root.Path, name), []byte(body), 0600))
	}
	write(".gitignore", "*.tmp\n*.json\n!public.json\n")
	write("private.json", "excluded")
	write("public.json", "{}")
	write("a.bin", "text\x00\xff")
	write("a b.txt", "first")
	write("too-large.bin", strings.Repeat("x", 65))
	must(t, os.Symlink("a.bin", filepath.Join(root.Path, "link")))
	files := ArtifactFiles{Root: root}
	ignored, err := files.Ignored(ctx, []string{"public.json", "private.json", "a.bin", ":option.json"})
	must(t, err)
	if !ignored["private.json"] || !ignored[":option.json"] || ignored["public.json"] || ignored["a.bin"] {
		t.Fatalf("忽略规则有误 %v", ignored)
	}
	_, err = git(ctx, root.Path, "add", "-A")
	must(t, err)
	tree, err := git(ctx, root.Path, "write-tree")
	must(t, err)
	diff := WorktreeDiff{tree: strings.TrimSpace(tree), command: func(args ...string) *exec.Cmd { return worktreeGitCommand(ctx, root.Path, "", args...) }}
	reader, err := diff.OpenArtifacts(64)
	must(t, err)
	defer reader.Close()
	write("a.bin", "modified")
	var got []string
	read := func(r io.Reader, n int64) error {
		b, err := io.ReadAll(r)
		if int64(len(b)) != n {
			t.Errorf("长度有误 %d %d", n, len(b))
		}
		got = append(got, string(b))
		return err
	}
	for _, name := range []string{"link", ".git/config", "../a.bin", "missing", "private.json", "x\na.bin"} {
		if err := reader.Read(name, read); !errors.Is(err, ErrPath) {
			t.Fatalf("拒绝路径 %q %v", name, err)
		}
	}
	if err := reader.Read("too-large.bin", read); !errors.Is(err, ErrNativeInventoryLimit) {
		t.Fatalf("超限对象错误 %v", err)
	}
	must(t, reader.Read("a.bin", read))
	must(t, reader.Read("a b.txt", read))
	must(t, reader.Close())
	if !slices.Equal(got, []string{"text\x00\xff", "first"}) {
		t.Fatalf("历史字节错误 %q", got)
	}
}

func TestArtifactMovementRequiresPhysicalEvidence(t *testing.T) {
	root := nativeTestRoot(t, t.TempDir())
	write := func(name, body string) { must(t, os.WriteFile(filepath.Join(root.Path, name), []byte(body), 0600)) }
	write("empty-old", "")
	write("old", "same")
	write("from", "move")
	snapshot, err := ObserveProject(t.Context(), root)
	must(t, err)
	write("new", "same")
	must(t, os.Remove(filepath.Join(root.Path, "old")))
	must(t, os.Remove(filepath.Join(root.Path, "empty-old")))
	write("empty-new", "")
	must(t, os.Rename(filepath.Join(root.Path, "from"), filepath.Join(root.Path, "to")))
	_, _, files, err := snapshot.CaptureChanges(t.Context(), nil)
	must(t, err)
	expected := map[string]string{"empty-old": "delete", "empty-new": "add", "old": "delete", "new": "add", "to": "rename"}
	for _, file := range files.Changes {
		if file.Type != expected[file.Path] || (file.OldPath == "from") != (file.Path == "to") {
			t.Fatalf("错误连接了来源 %+v", file)
		}
		delete(expected, file.Path)
	}
	if len(expected) > 0 {
		t.Fatalf("缺少记录 %v", expected)
	}
}
