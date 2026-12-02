//go:build unix

package artifactfs

import (
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestConflictPreservesThreeImmutableVersionsAndDiff(t *testing.T) {
	s, _, _ := fixture(t, 4096)
	version := func(id, content string) domain.ArtifactVersion {
		t.Helper()
		blob, err := s.Put(strings.NewReader(content))
		must(t, err)
		return domain.ArtifactVersion{ID: domain.ID(id), ArtifactID: "document", BlobHash: blob.Hash, Size: blob.Size}
	}
	base := version("a", "shared\noriginal\n")
	current := version("b", "shared\naccepted\n")
	conflict := version("c", "shared\nother proposal")
	conflict.ExpectedVersionID, conflict.ObservedVersionID = base.ID, current.ID
	for _, item := range []struct {
		version domain.ArtifactVersion
		content string
	}{
		{base, "shared\noriginal\n"}, {current, "shared\naccepted\n"}, {conflict, "shared\nother proposal"},
	} {
		got, err := s.ReadVersion(item.version)
		if err != nil || got.Content != item.content || got.Version != item.version || got.Encoding != "utf-8" {
			t.Fatalf("read %+v: %+v %v", item, got, err)
		}
	}
	diff, err := s.DiffVersions(current, conflict)
	if err != nil || diff.BaseVersionID != current.ID || diff.VersionID != conflict.ID || !strings.Contains(diff.Diff, "-accepted\n+other proposal\n") || strings.Contains(diff.Diff, "-shared") {
		t.Fatalf("diff=%+v %v", diff, err)
	}
	wrongSize := current
	wrongSize.Size++
	if _, err := s.ReadVersion(wrongSize); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("mismatched size=%v", err)
	}
	binary := version("d", "\xff\x00")
	data, err := s.ReadVersion(binary)
	if err != nil || data.Content != "/wA=" || data.Encoding != "base64" {
		t.Fatalf("binary=%+v %v", data, err)
	}
}
