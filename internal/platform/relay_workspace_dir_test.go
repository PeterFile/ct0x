package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func relayFSCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func relayWorkService(t *testing.T) *Service {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	relayFSCheck(t, err)
	path := filepath.Join(parent, "data")
	relayFSCheck(t, os.Mkdir(path, 0700))
	identity, err := os.Stat(path)
	relayFSCheck(t, err)
	return &Service{cfg: Config{DataDir: path}, dataIdentity: identity}
}

func relayTestWork(t *testing.T, s *Service) (string, string) {
	t.Helper()
	chat := newID()
	dir, key, err := s.newRelayWork(chat)
	relayFSCheck(t, err)
	work, saved, err := s.directWork(chat, false)
	relayFSCheck(t, err)
	if dir != filepath.Join(s.cfg.DataDir, "direct", string(chat), "work") || work != dir || saved != key || key == "" {
		t.Fatal("relay and direct chat disagree about the work directory")
	}
	return dir, key
}

func relayAssertEmpty(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	relayFSCheck(t, err)
	if len(entries) != 0 {
		t.Fatalf("unexpected entries: %v", entries)
	}
}

func TestRelayWorkspaceExclusive(t *testing.T) {
	s := relayWorkService(t)
	for _, id := range []domain.ID{"", "..", domain.ID("../" + strings.Repeat("0", 29)), domain.ID(strings.Repeat("A", 32))} {
		if _, _, err := s.newRelayWork(id); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("invalid chat %q: %v", id, err)
		}
	}
	relayAssertEmpty(t, s.cfg.DataDir)
	dir, _ := relayTestWork(t, s)
	chat := filepath.Dir(dir)
	id := domain.ID(filepath.Base(chat))
	info, err := os.Stat(dir)
	relayFSCheck(t, err)
	if _, _, err := s.newRelayWork(id); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("existing empty work directory: %v", err)
	}
	after, err := os.Stat(dir)
	relayFSCheck(t, err)
	if !os.SameFile(info, after) {
		t.Fatal("replaced existing work directory")
	}
	relayAssertEmpty(t, dir)
	relayFSCheck(t, os.Remove(dir))
	if _, _, err := s.newRelayWork(id); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("existing empty chat directory: %v", err)
	}
	relayAssertEmpty(t, chat)
	relayTestWork(t, s)
}

func TestRelayWorkspaceParents(t *testing.T) {
	for _, change := range []string{"data-replaced", "data-symlink", "direct-symlink", "data-permissions", "direct-permissions"} {
		t.Run(change, func(t *testing.T) {
			s := relayWorkService(t)
			data := s.cfg.DataDir
			direct := filepath.Join(data, "direct")
			outside := data + "-other"
			check := data
			switch change {
			case "data-replaced", "data-symlink":
				relayFSCheck(t, os.Rename(data, outside))
				if change == "data-replaced" {
					relayFSCheck(t, os.Mkdir(data, 0700))
				} else {
					relayFSCheck(t, os.Symlink(outside, data))
				}
			case "direct-symlink":
				relayFSCheck(t, os.Mkdir(outside, 0700))
				relayFSCheck(t, os.Symlink(outside, direct))
				check = outside
			case "data-permissions":
				relayFSCheck(t, os.Chmod(data, 0750))
			case "direct-permissions":
				relayFSCheck(t, os.Mkdir(direct, 0700))
				relayFSCheck(t, os.Chmod(direct, 0750))
				check = direct
			}
			if dir, key, err := s.newRelayWork(newID()); err == nil || dir != "" || key != "" {
				t.Fatal("issued a workspace under an untrusted parent")
			}
			relayAssertEmpty(t, check)
		})
	}
}

func TestRelayWorkspaceBeforeFirstOpen(t *testing.T) {
	for _, change := range []string{"empty-key", "other-key", "swapped", "symlink", "non-private", "occupied"} {
		t.Run(change, func(t *testing.T) {
			s := relayWorkService(t)
			dir, key := relayTestWork(t, s)
			old := dir + "-old"
			output := filepath.Join(dir, "step-2.md")
			switch change {
			case "empty-key":
				key = ""
			case "other-key":
				_, key = relayTestWork(t, s)
			case "swapped", "symlink":
				relayFSCheck(t, os.Rename(dir, old))
				if change == "swapped" {
					relayFSCheck(t, os.Mkdir(dir, 0700))
					chat := domain.ID(filepath.Base(filepath.Dir(dir)))
					path, newKey, err := s.directWork(chat, false)
					relayFSCheck(t, err)
					if path != dir || newKey == key {
						t.Fatal("expected a new directory at the same direct chat path")
					}
				} else {
					relayFSCheck(t, os.Symlink(old, dir))
				}
			case "non-private":
				relayFSCheck(t, os.Chmod(dir, 0750))
			case "occupied":
				relayFSCheck(t, os.WriteFile(output, []byte("keep"), 0600))
			}
			w, err := newRelayWorkspace(dir, key, "step-1.md", "step-2.md", []byte("已批准"))
			if w != nil || !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("reserved files in a different workspace: %v", err)
			}
			if change == "occupied" {
				data, err := os.ReadFile(output)
				relayFSCheck(t, err)
				if string(data) != "keep" {
					t.Fatal("overwrote an existing file")
				}
				relayFSCheck(t, os.Remove(output))
			}
			relayAssertEmpty(t, dir)
			if change == "swapped" {
				relayAssertEmpty(t, old)
			}
		})
	}
}
