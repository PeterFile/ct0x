//go:build unix

package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func trustedInfo(t testing.TB, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	must(t, err)
	return info
}

func TestRootBinding(t *testing.T) {
	path := t.TempDir()
	identity := trustedInfo(t, path)
	r, err := Open(path, identity)
	must(t, err)
	must(t, r.Close())
	must(t, r.Close())

	other := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	must(t, os.Symlink(path, alias))
	for _, tc := range []struct {
		name, path string
		identity   os.FileInfo
	}{
		{"missing_identity", path, nil},
		{"different_identity", path, trustedInfo(t, other)},
		{"relative_root", ".", identity},
		{"symlink_root", alias, identity},
		{"symlink_root_trailing_slash", alias + "/", identity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Open(tc.path, tc.identity)
			if got != nil {
				got.Close()
				t.Fatal("invalid root returned a handle")
			}
			if !errors.Is(err, ErrRootChanged) {
				t.Fatalf("Open = %v, want ErrRootChanged", err)
			}
		})
	}
}

func TestRootKeepsTrustedPublicAncestorSymlink(t *testing.T) {
	parent := t.TempDir()
	public := filepath.Join(parent, "public")
	must(t, os.MkdirAll(filepath.Join(public, "child"), 0700))
	must(t, os.WriteFile(filepath.Join(public, "child", "text"), []byte("public"), 0600))
	alias := filepath.Join(parent, "shortcut")
	must(t, os.Symlink(public, alias))
	rootPath := filepath.Join(alias, "child")
	if !IsReferenceFile(rootPath, trustedInfo(t, rootPath), "text") {
		t.Fatal("文件选择器未能读取受信任的上级目录链接")
	}
}

func TestReferenceRootRejectsStagingAliases(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, stagingDirName)
	must(t, os.Mkdir(dir, 0700))
	for _, name := range []string{stagingDirName, ".WORKSPACEFS-STAGING", ".worKspacefs-staging", ".workſpacefs-staging"} {
		handle, err := Open(filepath.Join(parent, name), trustedInfo(t, dir))
		if handle != nil {
			must(t, handle.Close())
		}
		if !errors.Is(err, ErrPath) {
			t.Errorf("Open(%q) = %v, want ErrPath", name, err)
		}
	}
	alias := filepath.Join(parent, "shortcut")
	must(t, os.Symlink(dir, alias))
	must(t, os.Mkdir(filepath.Join(dir, "child"), 0700))
	child := filepath.Join(alias, "child")
	handle, err := Open(child, trustedInfo(t, child))
	if handle != nil {
		must(t, handle.Close())
	}
	if !errors.Is(err, ErrPath) {
		t.Fatalf("Open(%q) = %v, want ErrPath", child, err)
	}
}

func TestBotDocumentRechecksHeldRootBetweenFiles(t *testing.T) {
	for _, action := range []string{"replace", "redirect"} {
		t.Run(action, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			must(t, err)
			parent := filepath.Join(dir, "workspace")
			path := filepath.Join(parent, "data")
			must(t, os.MkdirAll(path, 0700))
			root, err := Open(path, trustedInfo(t, path))
			must(t, err)
			defer root.Close()
			first, err := root.OpenBotDocument(domain.BotDocumentKey{Kind: domain.UserDocument})
			must(t, err)
			must(t, first.Close())
			previous := filepath.Join(dir, "original")
			must(t, os.Rename(parent, previous))
			if action == "redirect" {
				must(t, os.Symlink(previous, parent))
			} else {
				must(t, os.MkdirAll(path, 0700))
			}
			key := domain.BotDocumentKey{BotID: "1234567890abcdef1234567890abcdef", Kind: domain.MemoryDocument}
			if _, err := root.OpenBotDocument(key); !errors.Is(err, ErrRootChanged) {
				t.Fatalf("更换目录后仍可读取另一份文档 %v", err)
			}
			for _, folder := range []string{parent, previous} {
				if _, err := os.Stat(filepath.Join(folder, "data", "bots")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("无法确认目录身份时仍创建了 Bot 目录 %v", err)
				}
			}
		})
	}
}
