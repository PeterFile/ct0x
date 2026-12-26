package platform

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTaskArtifactDirectoryRejectsAliases(t *testing.T) {
	for _, point := range []string{"task-artifacts", "task-artifacts/p", "task-artifacts/p/t", "task-artifacts/p/t/owner-first"} {
		t.Run(point, func(t *testing.T) {
			data, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			s := Service{cfg: Config{DataDir: data}}
			outside := t.TempDir()
			link := filepath.Join(data, point)
			if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			if _, err := s.prepareTaskArtifactSpace("p", "t", taskArtifactSlot("first", "")); err == nil {
				t.Error("aliased path was granted")
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Errorf("wrote outside task: %v, %v", entries, err)
			}
			if err := os.WriteFile(filepath.Join(outside, "other.md"), []byte("private"), 0600); err != nil {
				t.Fatal(err)
			}
			if found := scanTaskArtifacts(filepath.Join(data, "task-artifacts/p/t"), ""); len(found) != 0 {
				t.Fatalf("listed unrelated artifacts: %v", found)
			}
		})
	}
}

func TestTaskArtifactListingCannotCrowdOutInstructions(t *testing.T) {
	data, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Service{cfg: Config{DataDir: data}}
	owner, err := s.prepareTaskArtifactSpace("p", "t", taskArtifactSlot("first", ""))
	if err != nil {
		t.Fatal(err)
	}
	dir := owner.WriteDir
	for range 6 {
		dir = filepath.Join(dir, strings.Repeat("a", 50))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 64 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file-%02d.txt", i)), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []domain.ID{"a", "b"} {
		peer, err := s.prepareTaskArtifactSpace("p", "t", taskArtifactSlot("first", id))
		if err != nil {
			t.Fatal(err)
		}
		if len(peer.Files) == 0 || peer.ReadDir != owner.ReadDir || peer.WriteDir == owner.WriteDir {
			t.Fatalf("unexpected grant: %+v", peer)
		}
		metadata, err := json.Marshal(peer.Files)
		if err != nil || len(metadata) > 8192 {
			t.Fatalf("metadata uses %d bytes, want at most 8192: %v", len(metadata), err)
		}
	}
}
