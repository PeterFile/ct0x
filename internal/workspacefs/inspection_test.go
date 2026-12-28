package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectionCodeBoundaries(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	write := func(file, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(outside, "hidden.go")
	write(source, "// TODO outside")
	for _, name := range []string{".hidden/unsafe.go", ".git/history.go", "vendor/pkg.go", "secrets.go", "private/hidden.go", ".env.test", "auth.json", "node_modules/check.js", "test.txt"} {
		write(filepath.Join(root, name), "// TODO sensitive")
	}
	write(filepath.Join(root, "src", "ok.go"), "package main\n// TODO 修复并发\nvar name = \"FIXME 不处理\"\n")
	write(filepath.Join(root, "worker.py"), "# FIXME check state")
	write(filepath.Join(root, "binary.go"), "// TODO binary\n\x00")
	if err := os.Symlink(source, filepath.Join(root, "symlink.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "redirect")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(source, filepath.Join(root, "hardlink.go")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InspectCode(t.Context(), root, info, nil, 32, func() error { return os.ErrPermission }); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("authorization %v", err)
	}
	out, err := InspectCode(t.Context(), root, info, nil, 32, func() error { return nil })
	if err != nil || out.Partial || len(out.Todos) != 2 {
		t.Fatalf("scan %+v %v", out, err)
	}
	for _, mark := range out.Todos {
		if mark.Path != "src/ok.go" && mark.Path != "worker.py" {
			t.Fatal(mark)
		}
		current, err := InspectionTodo(t.Context(), root, info, mark.Path, mark.Line, nil)
		if err != nil || current.Text != mark.Text {
			t.Fatalf("link %+v %+v %v", mark, current, err)
		}
	}
	for _, p := range []string{"../unsafe.go", "redirect/hidden.go", "symlink.go", "hardlink.go", ".hidden/unsafe.go", "private/hidden.go"} {
		if text, err := InspectionTodo(t.Context(), root, info, p, 1, nil); err == nil || text.Text != "" {
			t.Fatalf("unexpected read %+v %v", text, err)
		}
	}
	if err := os.Rename(root, root+".before"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Rename(root+".before", root) })
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectCode(t.Context(), root, info, nil, 32, func() error { return nil }); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("root change %v", err)
	}
}

func TestInspectionCodeBounds(t *testing.T) {
	root := t.TempDir()
	for i := range 25 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%d.go", i)), []byte(strings.Repeat("x", 128<<10)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := InspectCode(t.Context(), root, info, nil, 32, func() error { return nil })
	if err != nil || !out.Partial || out.Files != 16 || len(out.Todos) != 0 {
		t.Fatalf("limits %+v %v", out, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := InspectCode(ctx, root, info, nil, 32, func() error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel %v", err)
	}
}
