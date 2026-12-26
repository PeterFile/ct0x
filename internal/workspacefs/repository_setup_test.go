package workspacefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositorySetupOnlyReadsCommittedRegularText(t *testing.T) {
	source, _ := reviewRepository(t)
	info, err := os.Stat(source)
	must(t, err)
	read := func(name string) ([]byte, error) {
		t.Helper()
		base, err := ResolveWorktreeBase(t.Context(), source)
		must(t, err)
		return ReadRepositorySetup(t.Context(), source, info, base, name)
	}
	const name = "scripts/初始化 [local].sh"
	const text = "#!/bin/sh\ntouch MUST_NOT_EXIST\n"
	data, err := read(name)
	if err != nil || data != nil {
		t.Fatalf("missing: %q %v", data, err)
	}
	reject := func(path string) {
		t.Helper()
		if data, err := read(path); err == nil || data != nil {
			t.Fatalf("accepted %s: %q %v", path, data, err)
		}
	}
	for _, invalid := range []string{"", "/tmp/a", "../outside", "./setup.sh", ".git/config", "a\\b", "a\nb", "abc//xyz"} {
		reject(invalid)
	}
	must(t, os.Mkdir(filepath.Join(source, "scripts"), 0700))
	writeWorktreeFile(t, source, name, text)
	reject(name)
	reviewGit(t, source, "add", name)
	reject(name)
	reviewGit(t, source, "commit", "-m", "script")
	data, err = read(name)
	if err != nil || string(data) != text {
		t.Fatalf("content: %q %v", data, err)
	}
	writeWorktreeFile(t, source, name, "changed\n")
	reject(name)
	reviewGit(t, source, "add", name)
	writeWorktreeFile(t, source, name, text)
	reject(name)
	reviewGit(t, source, "reset", "HEAD", "--", name)
	must(t, os.Chmod(filepath.Join(source, name), 0700))
	reject(name)
	must(t, os.Remove(filepath.Join(source, name)))
	reject(name)
	writeWorktreeFile(t, source, "other", text)
	must(t, os.Symlink("../other", filepath.Join(source, name)))
	reject(name)
	reviewGit(t, source, "add", name)
	reviewGit(t, source, "commit", "-m", "symlink")
	reject(name)
	must(t, os.Remove(filepath.Join(source, name)))
	for _, value := range []string{"", "binary\x00", "bad\xff", strings.Repeat("x", 64*1024+1)} {
		writeWorktreeFile(t, source, name, value)
		reviewGit(t, source, "add", name)
		reviewGit(t, source, "commit", "-m", "unsafe")
		reject(name)
	}
	if _, err := os.Stat(filepath.Join(source, "MUST_NOT_EXIST")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview ran script")
	}
}

func TestRepositorySetupRejectsIndirectFilesAndChangedHEAD(t *testing.T) {
	source, _ := reviewRepository(t)
	info, err := os.Stat(source)
	must(t, err)
	const name = "dir/setup.sh"
	must(t, os.Mkdir(filepath.Join(source, "dir"), 0700))
	writeWorktreeFile(t, source, name, "echo hello\n")
	reviewGit(t, source, "add", name)
	reviewGit(t, source, "commit", "-m", "script")
	base, err := ResolveWorktreeBase(t.Context(), source)
	must(t, err)
	reject := func() {
		t.Helper()
		if data, err := ReadRepositorySetup(t.Context(), source, info, base, name); err == nil || data != nil {
			t.Fatalf("read indirect or stale script: %q %v", data, err)
		}
	}
	reviewGit(t, source, "commit", "--allow-empty", "-m", "advance")
	reject()
	base, err = ResolveWorktreeBase(t.Context(), source)
	must(t, err)
	must(t, os.Link(filepath.Join(source, name), filepath.Join(source, "other")))
	reject()
	must(t, os.Remove(filepath.Join(source, "other")))
	must(t, os.Rename(filepath.Join(source, "dir"), filepath.Join(source, "moved")))
	must(t, os.Symlink("moved", filepath.Join(source, "dir")))
	reject()
}

func TestRepositorySetupDoesNotInvokeFilters(t *testing.T) {
	source, _ := reviewRepository(t)
	const content = "echo approved\n"
	writeWorktreeFile(t, source, "setup.sh", content)
	writeWorktreeFile(t, source, ".gitattributes", "setup.sh filter=custom\n")
	reviewGit(t, source, "add", ".")
	reviewGit(t, source, "commit", "-m", "setup")
	reviewGit(t, source, "config", "filter.custom.clean", "touch FILTER_RAN && cat")
	reviewGit(t, source, "config", "filter.custom.smudge", "touch FILTER_RAN && cat")
	info, err := os.Stat(source)
	must(t, err)
	base, err := ResolveWorktreeBase(t.Context(), source)
	must(t, err)
	data, err := ReadRepositorySetup(t.Context(), source, info, base, "setup.sh")
	if err != nil || string(data) != content {
		t.Fatalf("preview: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(source, "FILTER_RAN")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview invoked a Git filter")
	}
}
