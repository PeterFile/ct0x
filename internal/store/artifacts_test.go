package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func (f *testFixture) saveVersions(t *testing.T, run domain.ID, versions ...domain.ArtifactVersion) {
	t.Helper()
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		turn := domain.Turn{ID: run, Scope: f.scope, SessionID: "session", MemberID: "owner", DeliveryID: "delivery", WakeupID: "wake",
			ClaimToken: string(run), State: domain.RunSucceeded, CreatedAt: f.at, UpdatedAt: f.at}
		requireOK(t, tx.InsertTurn(turn))
		for _, v := range versions {
			if v.PreviousRootKey != "" {
				requireOK(t, tx.LinkArtifactRoots(turn, v.RootKey, v.PreviousRootKey))
			}
		}
		requireOK(t, tx.InsertArtifactVersions(turn, versions))
		return tx.InsertArtifactVersions(turn, versions)
	}))
	f.at = f.at.Add(time.Second)
}

func TestArtifactHistoryAndScope(t *testing.T) {
	f := newChatChanges(t)
	page := domain.ArtifactVersion{ID: "one", RootKey: "root-a", RepositoryID: "a", RepositoryName: "前端", Path: "ui/index.html", Created: true,
		FileKey: "first-key", TreeID: "tree-a", Source: "worktree", Digest: "content", Size: 7, Chunks: []domain.ArtifactChunk{{Hash: "hidden-chunk", Size: 7}},
		Resources: []domain.ArtifactResource{{Path: "ui/main.css", Size: 5, Digest: "blue", Chunks: []domain.ArtifactChunk{{Hash: "secret-chunk", Size: 5}}}}}
	other := page
	other.ID, other.RootKey, other.RepositoryID, other.TreeID = "other", "root-b", "b", "tree-b"
	f.saveVersions(t, "first", page, other)
	page.ID, page.Created, page.PreviousDigest, page.FileKey = "two", false, page.Digest, "second-key"
	page.Resources[0].Digest = "green"
	f.saveVersions(t, "second", page)
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		read := func(q domain.ArtifactQuery, want int) domain.Page[domain.ArtifactVersion] {
			t.Helper()
			p, err := r.ArtifactVersions(f.scope, q)
			requireOK(t, err)
			if len(p.Items) != want {
				t.Fatalf("query %+v got %+v", q, p)
			}
			return p
		}
		p := read(domain.ArtifactQuery{}, 2)
		if p.Items[0].ID != "two" || p.Items[0].Version != 2 || len(p.Items[0].Resources) != 0 || p.Items[0].MemberName != "owner" || p.Items[0].TriggerMessageID != "source" {
			t.Fatalf("latest %+v", p)
		}
		byKey := read(domain.ArtifactQuery{RunID: "first", FileKey: "first-key", RepositoryID: "a", Query: "INDEX."}, 1)
		if byKey.Items[0].ID != "one" {
			t.Fatal(byKey)
		}
		read(domain.ArtifactQuery{MemberID: "worker"}, 0)
		read(domain.ArtifactQuery{TaskID: "missing"}, 0)
		q := domain.ArtifactQuery{ArtifactID: p.Items[0].ArtifactID, PageQuery: domain.PageQuery{Limit: 1}}
		recent := read(q, 1)
		q.Before = recent.NextCursor
		if q.Before == "" || recent.Items[0].ID != "two" || read(q, 1).Items[0].ID != "one" {
			t.Fatalf("history %+v", recent)
		}
		old, err := r.ArtifactVersion("p", "one")
		requireOK(t, err)
		if len(old.Resources) != 1 || old.Resources[0].Digest != "blue" || old.Resources[0].Chunks[0].Hash != "secret-chunk" || old.Chunks[0].Hash != "hidden-chunk" {
			t.Fatalf("manifest %+v", old)
		}
		asset, err := r.ArtifactFile("p", "one", "ui/main.css")
		requireOK(t, err)
		if asset.Digest != "blue" || len(asset.Chunks) != 1 {
			t.Fatalf("asset %+v", asset)
		}
		main, err := r.ArtifactFile("p", "one", "")
		requireOK(t, err)
		if main.Path != "ui/index.html" || main.Digest != "content" {
			t.Fatalf("content %+v", main)
		}
		for _, bad := range []string{"ui/index.html", "ui/other.css", "ui/../ui/main.css", "hidden-chunk"} {
			if _, err := r.ArtifactFile("p", "one", bad); !errors.Is(err, domain.NotFound) {
				t.Fatalf("unlisted path %s: %v", bad, err)
			}
		}
		if _, err := r.ArtifactFile("other", "one", "ui/main.css"); !errors.Is(err, domain.NotFound) {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(old)
		requireOK(t, err)
		if strings.Contains(string(encoded), "chunk") || strings.Contains(string(encoded), "root-a") {
			t.Fatal(string(encoded))
		}
		paths, err := r.ArtifactEntrypoints("p", "root-a", []string{"ui/main.css"})
		requireOK(t, err)
		if len(paths) != 1 || paths[0] != page.Path {
			t.Fatalf("dependencies %+v", paths)
		}
		if _, err := r.ArtifactVersion("other", "one"); !errors.Is(err, domain.NotFound) {
			t.Fatal(err)
		}
		return nil
	}))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		ch, err := tx.Channel(f.scope)
		requireOK(t, err)
		ch.ArchivedAt = &f.at
		return tx.SaveChannelMetadata(ch)
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		list, err := r.ArtifactVersions(f.scope, domain.ArtifactQuery{})
		requireOK(t, err)
		if _, err := r.ArtifactFile("p", "one", "ui/main.css"); !errors.Is(err, domain.NotFound) {
			t.Fatal(err)
		}
		_, err = r.ArtifactVersion("p", "one")
		if len(list.Items) != 0 || !errors.Is(err, domain.NotFound) {
			t.Fatalf("archive: %+v %v", list, err)
		}
		return nil
	}))
}

func TestArtifactIdentity(t *testing.T) {
	f := newChatChanges(t)
	add := func(id domain.ID, path, oldPath, before, after string, created bool) domain.ArtifactVersion {
		t.Helper()
		v := domain.ArtifactVersion{ID: id, RootKey: "root", Path: path, OldPath: oldPath, Source: "native", Attribution: "observed", Created: created, PreviousDigest: before, Digest: after, Deleted: after == ""}
		f.saveVersions(t, id, v)
		requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
			var err error
			v, err = r.ArtifactVersion("p", id)
			return err
		}))
		return v
	}
	one := add("1", "a", "", "", "red", true)
	moved := add("2", "b", "a", "red", "red", false)
	copy := add("3", "a", "", "", "red", true)
	deleted := add("4", "b", "", "red", "", false)
	reborn := add("5", "b", "", "", "red", true)
	concurrent := add("6", "b", "", "blue", "green", false)
	if moved.Version != 2 || moved.ArtifactID != one.ArtifactID || copy.ArtifactID == one.ArtifactID || deleted.Version != 3 || deleted.ArtifactID != one.ArtifactID ||
		reborn.ArtifactID == one.ArtifactID || concurrent.ArtifactID == reborn.ArtifactID || concurrent.Version != 1 {
		t.Fatalf("identity %+v %+v %+v %+v %+v %+v", one, moved, copy, deleted, reborn, concurrent)
	}
}

func TestArtifactWorktreeContinuation(t *testing.T) {
	f := newChatChanges(t)
	first := domain.ArtifactVersion{ID: "old", RootKey: "tree1", Source: "worktree", Path: "index.html", Created: true, Digest: "v1",
		Resources: []domain.ArtifactResource{{Path: "app.js", Digest: "old-js"}}}
	f.saveVersions(t, "a", first)
	f.saveVersions(t, "b", domain.ArtifactVersion{ID: "middle", RootKey: "tree2", PreviousRootKey: "tree1", Source: "worktree", Path: "unrelated.txt", Created: true, Digest: "other"})
	f.saveVersions(t, "empty")
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		turn, err := tx.Turn("empty")
		requireOK(t, err)
		requireOK(t, tx.LinkArtifactRoots(turn, "empty-tree", "tree2"))
		requireOK(t, tx.LinkArtifactRoots(turn, "empty-tree", "tree2"))
		if err := tx.LinkArtifactRoots(turn, "empty-tree", "other"); !errors.Is(err, domain.Conflict) {
			t.Fatalf("rebound a continuation: %v", err)
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		entries, err := r.ArtifactEntrypoints("p", "empty-tree", []string{"app.js"})
		requireOK(t, err)
		if len(entries) != 1 || entries[0] != "index.html" {
			t.Fatalf("dependencies lost across worktrees %v", entries)
		}
		return nil
	}))
	first.ID, first.RootKey, first.PreviousRootKey = "new", "tree3", "empty-tree"
	first.Created, first.PreviousDigest = false, "v1"
	first.Resources[0].Digest = "new-js"
	f.saveVersions(t, "c", first)
	first.ID, first.RootKey, first.PreviousRootKey = "sibling", "fork", "tree1"
	f.saveVersions(t, "d", first)
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		current, err := r.ArtifactVersion("p", "new")
		requireOK(t, err)
		sibling, err := r.ArtifactVersion("p", "sibling")
		requireOK(t, err)
		if current.ArtifactID != "old" || current.Version != 2 || sibling.ArtifactID == current.ArtifactID {
			t.Fatalf("incorrect tree lineage %+v %+v", current, sibling)
		}
		return nil
	}))
}
