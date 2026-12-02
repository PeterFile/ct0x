package skills

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"agentworkspace/internal/domain"
)

func TestScopedSourceCollisionsAndPinnedArchive(t *testing.T) {
	here := domain.Scope{ProjectID: "p", ChannelID: "c", ThreadID: "topic"}
	elsewhere := domain.Scope{ProjectID: "p", ChannelID: "elsewhere"}
	roots := []Root{
		{ID: "builtin", Path: t.TempDir(), Source: domain.BuiltinSkill, Priority: 1},
		{ID: "user", Path: t.TempDir(), Source: domain.UserSkill, Priority: 2},
		{ID: "native", Path: t.TempDir(), Source: domain.NativeSkill, Priority: 2},
		{ID: "draft", Path: t.TempDir(), Source: domain.ProjectDraftSkill, Scope: domain.Scope{ProjectID: "p", ChannelID: "c"}, Priority: 3},
	}
	for _, root := range roots {
		put(t, root.Path, "demo/SKILL.md", skill("demo", root.ID))
	}
	put(t, roots[3].Path, "demo/references/raw.bin", "\x00\xffold")
	c := catalog(t, roots, DefaultLimits())
	var draft Identity
	for _, sort := range []struct {
		scope  domain.Scope
		count  int
		winner domain.SkillSource
	}{
		{here, 4, domain.ProjectDraftSkill}, {elsewhere, 3, ""},
	} {
		listing, err := c.ListScope(sort.scope)
		if err != nil || len(listing.Entries) != sort.count {
			t.Fatalf("listing=%+v, %v", listing, err)
		}
		for _, entry := range listing.Entries {
			if !entry.Conflict || entry.Preferred != (entry.Source == sort.winner) {
				t.Fatalf("collision=%+v", entry)
			}
			if entry.Source == domain.ProjectDraftSkill {
				draft = entry.ID
			}
		}
	}
	if _, err := c.SelectScope(elsewhere, draft); !errors.Is(err, ErrInvalid) {
		t.Fatalf("draft escaped scope: %v", err)
	}
	s, err := c.SelectScope(here, draft)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := s.WriteArchive(&archive); err != nil {
		t.Fatal(err)
	}
	record := s.Record()
	if record.ContentSHA256 != fmt.Sprintf("%x", sha256.Sum256(archive.Bytes())) || record.ProjectID != "p" || record.ChannelID != "c" ||
		record.Source != domain.ProjectDraftSkill || len(record.Resources) != 1 {
		t.Fatalf("record=%+v", record)
	}
	put(t, roots[3].Path, "demo/SKILL.md", skill("demo", "new body"))
	put(t, roots[3].Path, "demo/references/raw.bin", "new bytes")
	if _, err := c.SelectScope(here, draft); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale listing selects changed skill: %v", err)
	}
	reopened, err := ReadArchive(bytes.NewReader(archive.Bytes()), record, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	data, err := reopened.ReadResource(record.Resources[0])
	if err != nil || string(data) != "\x00\xffold" || reopened.Body() != s.Body() || reopened.Version() != s.Version() {
		t.Fatalf("archive changed: %q, %v", data, err)
	}
	archive.Bytes()[archive.Len()-1] = 'X'
	if _, err := ReadArchive(bytes.NewReader(archive.Bytes()), record, DefaultLimits()); !errors.Is(err, ErrChanged) {
		t.Fatalf("tampered archive: %v", err)
	}
}
