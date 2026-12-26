package platform_test

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTaskRepositorySelection(t *testing.T) {
	repo := repositoryFixture(t, directProjectRoot(t), "")
	extra := repositoryFixture(t, directProjectRoot(t), "")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), repo.root)
	owner := f.member(t, "开发", domain.Permanent)
	id := f.scope.ProjectID
	added, err := f.s.AddProjectRepository(f.ctx, id, domain.ProjectRepositoryInput{Name: "附仓", RootPath: extra.root}, key("bind"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "别处", RootPath: repositoryFixture(t, directProjectRoot(t), "").root}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	server := libraryAPI(t, f)
	for _, route := range []string{"/tasks", "/subareas"} {
		path := channelAPI(f.scope) + route
		input := map[string]any{"title": "更新项目", "assignee_member_id": owner.ID}
		for i, selection := range []any{nil, []domain.ID{}, []domain.ID{""}, []domain.ID{added.ID, added.ID}, []domain.ID{added.ID, other.ID}} {
			input["repository_ids"] = selection
			if response := libraryRequest(t, server, "POST", path, fmt.Sprintf("bad-%s-%d", route[1:], i), "", input); response.Code != 400 {
				t.Fatalf("invalid selection %v: %d %s", selection, response.Code, response.Body)
			}
		}
		order := []domain.ID{added.ID, id}
		input["repository_ids"] = order
		if response := libraryRequest(t, server, "POST", path, "restricted-"+route[1:], "member", input); response.Code != 403 {
			t.Fatalf("member selection %d", response.Code)
		}
		task := libraryResponse[domain.Task](t, libraryRequest(t, server, "POST", path, "ok-"+route[1:], "", input), 201)
		if !slices.Equal(task.RepositoryIDs, order) {
			t.Fatalf("selection order: %v", task.RepositoryIDs)
		}
	}
	reopenFixture(t, &f)
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 2 {
		t.Fatalf("unexpected tasks: %v %v", tasks, err)
	}
	for _, item := range tasks.Items {
		current, err := f.s.Task(f.ctx, f.scope, item.ID)
		if err != nil || !slices.Equal(current.RepositoryIDs, []domain.ID{added.ID, id}) {
			t.Fatalf("task selection after reopen %v %v", current.RepositoryIDs, err)
		}
	}
	archived := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RemoveProjectRepository(f.ctx, id, added.ID, key("reject removal")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("active archived selection lost: %v", err)
	}
	if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: "群"}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RemoveProjectRepository(f.ctx, id, added.ID, key("remove unused")); err != nil {
		t.Fatal(err)
	}
}

func TestTaskRepositoryRootReplacement(t *testing.T) {
	a := repositoryFixture(t, directProjectRoot(t), "")
	b := repositoryFixture(t, directProjectRoot(t), "")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), a.root)
	member := f.member(t, "开发", domain.Permanent)
	repo, err := f.s.AddProjectRepository(f.ctx, f.scope.ProjectID, domain.ProjectRepositoryInput{Name: "附仓", RootPath: b.root}, key("bind"))
	if err != nil {
		t.Fatal(err)
	}
	in := domain.TaskInput{Title: "只做附仓", AssigneeMemberID: member.ID, RepositoryIDs: []domain.ID{repo.ID}}
	task, err := f.s.CreateTask(f.ctx, f.scope, in, key("create"))
	if err != nil {
		t.Fatal(err)
	}
	original := b.root + "-saved"
	if err := os.Rename(b.root, original); err != nil {
		t.Fatal(err)
	}
	defer os.Rename(original, b.root)
	if err := os.Mkdir(b.root, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(b.root)
	repositoryFixture(t, b.root, "")
	if _, err := f.s.CreateTask(f.ctx, f.scope, in, key("reject replacement")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("accepted changed root: %v", err)
	}
	if _, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("reject attempt")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("started changed root: %v", err)
	}
}
