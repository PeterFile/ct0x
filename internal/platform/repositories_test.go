package platform_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func repositoryFixture(t *testing.T, root, content string) answerWorkspace {
	t.Helper()
	repo := answerWorkspace{root: root}
	repo.git(t, "init", "-q")
	if content != "" {
		file := filepath.Join(root, ".agent-workspace", "setup.sh")
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		repo.git(t, "add", ".")
	}
	repo.git(t, "commit", "--allow-empty", "-qm", "base")
	return repo
}

func TestProjectRepositoriesHTTP(t *testing.T) {
	repo := repositoryFixture(t, directProjectRoot(t), "")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo.root)
	id := f.scope.ProjectID
	server := libraryAPI(t, f)
	path := "/api/v1/projects/" + string(id) + "/repositories"
	list := func() []domain.ProjectRepository {
		t.Helper()
		return libraryResponse[[]domain.ProjectRepository](t, libraryRequest(t, server, "GET", path, "", "", nil), 200)
	}
	rows := list()
	if len(rows) != 1 || !rows[0].Primary || rows[0].ID != id || rows[0].RootPath != repo.root {
		t.Fatalf("primary: %+v", rows)
	}
	if got := libraryRequest(t, server, "DELETE", path+"/"+string(id), "remove-primary", "", json.RawMessage("null")).Code; got != 409 {
		t.Fatalf("removed primary: %d", got)
	}
	if got := libraryRequest(t, server, "GET", path, "", "member", nil).Code; got != 403 {
		t.Fatalf("member listing: %d", got)
	}
	extra := repositoryFixture(t, directProjectRoot(t), "echo test\n")
	body := map[string]string{"name": " 前端 ", "root_path": extra.root}
	add := func() domain.ProjectRepository {
		t.Helper()
		return libraryResponse[domain.ProjectRepository](t, libraryRequest(t, server, "POST", path, "add", "", body), 201)
	}
	added := add()
	if added.ID == id || added.Primary || added.ProjectID != id || added.NodeID != rows[0].NodeID || added.Name != "前端" || added.SetupPath != ".agent-workspace/setup.sh" || added.ID != add().ID {
		t.Fatalf("added: %+v", added)
	}
	rowPath := path + "/" + string(added.ID)
	updated := libraryResponse[domain.ProjectRepository](t, libraryRequest(t, server, "PATCH", rowPath, "rename", "", map[string]any{"name": "网页端", "revision": added.Revision}), 200)
	if updated.Name != "网页端" || updated.Revision == added.Revision {
		t.Fatalf("revised: %+v", updated)
	}
	if got := libraryRequest(t, server, "PATCH", rowPath, "stale", "", map[string]any{"name": "旧名称", "revision": added.Revision}).Code; got != 412 {
		t.Fatalf("stale write: %d", got)
	}
	reopenFixture(t, &f)
	server = libraryAPI(t, f)
	if rows := list(); len(rows) != 2 || rows[1].Name != "网页端" {
		t.Fatalf("reopened: %+v", rows)
	}
	if got := libraryRequest(t, server, "DELETE", rowPath, "remove", "", json.RawMessage("null")).Code; got != 200 {
		t.Fatalf("remove: %d", got)
	}
	if rows := list(); len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("after removal: %+v", rows)
	}
	if _, err := os.Stat(filepath.Join(extra.root, added.SetupPath)); err != nil {
		t.Fatal(err)
	}
	if got := libraryRequest(t, server, "GET", rowPath+"/setup", "", "", nil).Code; got != 404 {
		t.Fatalf("removed preview: %d", got)
	}
}

func TestProjectRepositoriesIsolation(t *testing.T) {
	f := newFixture(t)
	id := f.scope.ProjectID
	other := repositoryFixture(t, directProjectRoot(t), "")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "另一个", RootPath: other.root}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	add := func(root, name string) (domain.ProjectRepository, error) {
		t.Helper()
		return f.s.AddProjectRepository(f.ctx, id, domain.ProjectRepositoryInput{Name: name, RootPath: root}, key(name))
	}
	if rows, err := f.s.ProjectRepositories(f.ctx, id); err != nil || len(rows) != 0 {
		t.Fatalf("unbound: %+v %v", rows, err)
	}
	if _, err := add(directProjectRoot(t), "notGit"); !errors.Is(err, domain.Invalid) {
		t.Fatalf("not git: %v", err)
	}
	if _, err := add(other.root, "otherRoot"); !errors.Is(err, domain.Conflict) {
		t.Fatalf("other project: %v", err)
	}
	linked := filepath.Join(directProjectRoot(t), "linked")
	other.git(t, "worktree", "add", "-q", "--detach", linked)
	if _, err := add(linked, "linked"); !errors.Is(err, domain.Conflict) {
		t.Fatalf("shared git: %v", err)
	}
	if _, err := add(f.serviceConfig.DataDir, "private"); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("private: %v", err)
	}
	private := directProjectRoot(t)
	t.Setenv("CODEX_HOME", private)
	if _, err := add(private, "host"); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("host: %v", err)
	}
	if alias := strings.ToUpper(private); alias != private {
		if info, err := os.Stat(alias); err == nil && info.IsDir() {
			if _, err := add(alias, "host-alias"); !errors.Is(err, domain.Forbidden) {
				t.Fatalf("host case alias: %v", err)
			}
		}
	}
	repo := repositoryFixture(t, directProjectRoot(t), "")
	bound, err := add(repo.root, "API")
	if err != nil || bound.Primary || bound.ResourceKey == "" {
		t.Fatalf("explicit: %+v %v", bound, err)
	}
	if _, err := f.s.RepositorySetup(f.ctx, project.ID, bound.ID); !errors.Is(err, domain.NotFound) {
		t.Fatalf("cross project: %v", err)
	}
	alias := filepath.Join(directProjectRoot(t), "alias")
	if err := os.Symlink(repo.root, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := add(alias, "alias"); !errors.Is(err, domain.Conflict) {
		t.Fatalf("alias: %v", err)
	}
	nested := filepath.Join(repo.root, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	repositoryFixture(t, nested, "")
	if _, err := add(nested, "nested"); !errors.Is(err, domain.Conflict) {
		t.Fatalf("nested: %v", err)
	}
	if _, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "覆盖", RootPath: nested}, key("overlap")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("reverse overlap: %v", err)
	}
	if err := os.Rename(repo.root, repo.root+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(repo.root, 0700); err != nil {
		t.Fatal(err)
	}
	repositoryFixture(t, repo.root, "")
	if _, err := f.s.RepositorySetup(f.ctx, id, bound.ID); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("replaced root: %v", err)
	}
	if _, err := f.s.RemoveProjectRepository(f.ctx, id, bound.ID, key("unlink")); err != nil {
		t.Fatal(err)
	}
}

func TestProjectRepositorySetupTrust(t *testing.T) {
	const text = "#!/bin/sh\ntouch NOT_EXECUTED\n"
	repo := repositoryFixture(t, directProjectRoot(t), text)
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo.root)
	id := f.scope.ProjectID
	path := "/api/v1/projects/" + string(id) + "/repositories/" + string(id)
	server := libraryAPI(t, f)
	preview := func() domain.RepositorySetupPreview {
		t.Helper()
		raw := libraryRequest(t, server, "GET", path+"/setup", "", "", nil)
		if raw.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable preview")
		}
		return libraryResponse[domain.RepositorySetupPreview](t, raw, 200)
	}
	trust := func(p domain.RepositorySetupPreview, confirmation bool, token, idem string) int {
		return libraryRequest(t, server, "PUT", path+"/setup/trust", idem, token, map[string]any{"confirm": confirmation, "preview_id": p.PreviewID, "expires_at": p.ExpiresAt}).Code
	}
	p := preview()
	if p.Content != text || p.Commit != repo.git(t, "rev-parse", "HEAD") || p.Trusted || p.PreviewID == "" || len(p.SHA256) != 64 {
		t.Fatalf("preview: %+v", p)
	}
	if trust(p, true, "member", "member") != 403 || trust(p, false, "", "implicit") != 400 {
		t.Fatal("implicit trust accepted")
	}
	bad := p
	bad.ExpiresAt = 1
	if trust(bad, true, "", "expired") != 412 {
		t.Fatal("expired trust accepted")
	}
	if trust(p, true, "", "yes") != 200 || !preview().Trusted {
		t.Fatal("not trusted")
	}
	if raw := libraryRequest(t, server, "GET", strings.TrimSuffix(path, "/"+string(id)), "", "", nil); strings.Contains(raw.Body.String(), "NOT_EXECUTED") {
		t.Fatal("listing exposed script")
	}
	reopenFixture(t, &f)
	server = libraryAPI(t, f)
	if !preview().Trusted {
		t.Fatal("trust lost on restart")
	}
	script := filepath.Join(repo.root, p.Path)
	if err := os.WriteFile(script, []byte("echo edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := libraryRequest(t, server, "GET", path+"/setup", "", "", nil).Code; got != 412 {
		t.Fatalf("dirty: %d", got)
	}
	if got := libraryRequest(t, server, "DELETE", path+"/setup/trust", "revoke", "", json.RawMessage("null")).Code; got != 200 {
		t.Fatalf("revoke while dirty: %d", got)
	}
	repo.git(t, "restore", "--", p.Path)
	if preview().Trusted {
		t.Fatal("trust not revoked")
	}
	before := preview()
	repo.git(t, "commit", "--allow-empty", "-qm", "changed base")
	if trust(before, true, "", "old-head") != 412 {
		t.Fatal("accepted stale preview")
	}
	before = preview()
	if trust(before, true, "", "again") != 200 {
		t.Fatal("trust after refresh")
	}
	revoked := libraryResponse[domain.ProjectRepository](t, libraryRequest(t, server, "DELETE", path+"/setup/trust", "again-revoke", "", json.RawMessage("null")), 200)
	if trust(before, true, "", "old-confirmation") != 412 || preview().Trusted {
		t.Fatal("reused confirmation")
	}
	if trust(preview(), true, "", "new") != 200 {
		t.Fatal("trust again")
	}
	if err := os.WriteFile(script, []byte("echo new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	repo.git(t, "commit", "-qam", "new content")
	if preview().Trusted {
		t.Fatal("trusted modified content")
	}
	if got := libraryRequest(t, server, "PATCH", path, "unsafe", "", map[string]any{"revision": revoked.Revision + 1, "setup_path": "../setup"}).Code; got != 400 {
		t.Fatalf("unsafe: %d", got)
	}
	if _, err := os.Stat(filepath.Join(repo.root, "NOT_EXECUTED")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("script ran")
	}
}

func TestProjectRepositoriesRequireProjectNodeAndActiveProject(t *testing.T) {
	f := newFixture(t)
	const remote domain.ExecutionNodeID = "remote"
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.InsertExecutionNode(remote) }); err != nil {
		t.Fatal(err)
	}
	mapped, resolve := nodeBehaviorRoot(t)
	f.serviceConfig.ExecutionNodes = []platform.ExecutionNode{{ID: remote, Transport: f.executor, ResolveRoot: resolve}}
	reopenFixture(t, &f)
	other := nodeBehaviorProject(t, f.db, f.s, remote, "remote-project", "远程项目")
	input := domain.ProjectRepositoryInput{Name: "应用", RootPath: repositoryFixture(t, directProjectRoot(t), "").root}
	id := other.scope.ProjectID
	if _, err := f.s.ProjectRepositories(f.ctx, id); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("remote list: %v", err)
	}
	if _, err := f.s.AddProjectRepository(f.ctx, id, input, key("remote-add")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("remote add: %v", err)
	}
	if _, err := f.s.RepositorySetup(f.ctx, id, id); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("remote read: %v", err)
	}
	input.RootPath = repositoryFixture(t, mapped, "").root
	if _, err := f.s.AddProjectRepository(f.ctx, f.scope.ProjectID, input, key("remote-mapping")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("remote mapping: %v", err)
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AddProjectRepository(f.ctx, f.scope.ProjectID, input, key("archived")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("archived add: %v", err)
	}
}

func TestProjectRepositoryNames(t *testing.T) {
	primary := filepath.Join(directProjectRoot(t), "Main")
	if err := os.Mkdir(primary, 0700); err != nil {
		t.Fatal(err)
	}
	repositoryFixture(t, primary, "")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), primary)
	id := f.scope.ProjectID
	additional := repositoryFixture(t, directProjectRoot(t), "")
	add := func(name string) (domain.ProjectRepository, error) {
		t.Helper()
		return f.s.AddProjectRepository(f.ctx, id, domain.ProjectRepositoryInput{RootPath: additional.root, Name: name}, key("add-"+name))
	}
	for _, name := range []string{"Main", "mAIN", " main "} {
		if _, err := add(name); !errors.Is(err, domain.Conflict) {
			t.Fatalf("primary alias %q: %v", name, err)
		}
	}
	for _, name := range []string{"dir/repo", "dir\\repo", "line\nbreak", "\tname"} {
		if _, err := add(name); !errors.Is(err, domain.Invalid) {
			t.Fatalf("unsafe name %q: %v", name, err)
		}
	}
	saved, err := add("界面")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]error{"MAIN": domain.Conflict, "dir/repo": domain.Invalid, "dir\\repo": domain.Invalid, "a\n": domain.Invalid} {
		patch := domain.ProjectRepositoryUpdate{Name: &name, Revision: saved.Revision}
		if _, err := f.s.UpdateProjectRepository(f.ctx, id, saved.ID, patch, key("rename-"+name)); !errors.Is(err, want) {
			t.Fatalf("rename %q: %v", name, err)
		}
	}
	path := "bootstrap.sh"
	if _, err := f.s.UpdateProjectRepository(f.ctx, id, id, domain.ProjectRepositoryUpdate{SetupPath: &path}, key("setup")); err != nil {
		t.Fatal(err)
	}
	same := "main"
	if _, err := f.s.UpdateProjectRepository(f.ctx, id, saved.ID, domain.ProjectRepositoryUpdate{Name: &same, Revision: saved.Revision}, key("rename-persisted")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("persisted primary alias: %v", err)
	}
}
