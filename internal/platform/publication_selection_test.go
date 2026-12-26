package platform_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type publicationPair struct {
	*answerWorkspace
	commands string
	second   domain.ID
}

func newPublicationPair(t *testing.T) publicationPair {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	commands := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("HOME", commands)
	t.Setenv("GH_CONFIG_DIR", commands)
	var sources []answerWorkspace
	for _, name := range []string{"api", "web"} {
		root := filepath.Join(directProjectRoot(t), name)
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		repo := repositoryFixture(t, root, "")
		repo.git(t, "branch", "-M", "main")
		dir := filepath.Join(commands, name)
		repo.git(t, "clone", "-q", "--bare", "--no-hardlinks", root, dir)
		repo.git(t, "remote", "add", "origin", "https://github.com/fixture/"+name+".git")
		preview := domain.PublicationView{}
		preview.Parent, preview.Head, preview.Branch = repo.git(t, "rev-parse", "HEAD"), "HEAD_OID", "SOURCE_BRANCH"
		for _, phase := range []string{"initial", "pushed", "open"} {
			state := ""
			if phase == "open" {
				state = "OPEN"
			}
			raw := publicationRepository(preview, state, "SUCCESS", phase != "initial")
			raw = strings.NewReplacer("fixture/example", "fixture/"+name, `"repo"`, `"`+name+`"`, `"pr"`, `"pr_`+name+`"`).Replace(raw)
			publicationFile(t, filepath.Join(dir, phase+".json"), raw)
		}
		sources = append(sources, repo)
	}
	publicationFile(t, filepath.Join(commands, "git"), `#!/bin/sh
set -eu
case " $* " in
*" push "*)
    case " $* " in
        *" https://github.com/fixture/api.git "*) name=api;;
        *" https://github.com/fixture/web.git "*) name=web;;
        *) exit 91;;
    esac
    for ref do :; done
    dir="$GH_CONFIG_DIR/$name"
    GIT_ALLOW_PROTOCOL=file "`+git+`" -c core.hooksPath=/dev/null push -q --no-verify "$dir" "$ref"
    echo push >> "$dir/log"
    exit 0;;
esac
exec "`+git+`" "$@"
`)
	publicationFile(t, filepath.Join(commands, "gh"), `#!/bin/sh
set -eu
test "$*" = "api graphql --hostname github.com --method POST --input -"
body=$(cat)
case "$body" in
    *'"name":"api"'*|*'"repositoryId":"api"'*|*'"id":"pr_api"'*) name=api;;
    *'"name":"web"'*|*'"repositoryId":"web"'*|*'"id":"pr_web"'*) name=web;;
    *) exit 92;;
esac
cd "$GH_CONFIG_DIR/$name"
if test -e hold; then
    touch waiting
    while test -e hold; do sleep .05; done
fi
test ! -e fail
case "$body" in
    *"query Publication("*)
        branch=$(printf '%s\n' "$body" | sed -n 's/.*"branch":"\([^"]*\)".*/\1/p')
        test -n "$branch"
        head=$("`+git+`" rev-parse --verify --quiet "refs/heads/$branch" || :)
        phase=initial
        if test -n "$head"; then phase=pushed; fi
        if test -f opened && test "$(cat opened)" = "$branch"; then phase=open; fi
        sed "s|HEAD_OID|$head|g; s|SOURCE_BRANCH|$branch|g" "$phase.json";;
    *"mutation CreatePublication("*)
        branch=$(printf '%s\n' "$body" | sed -n 's/.*"headRefName":"\([^"]*\)".*/\1/p')
        test ! -f opened && test -n "$branch"
        echo "$branch" > opened
        echo create >> log
        echo '{"data":{}}';;
    *"query ReviewThreads("*)
        head=$("`+git+`" rev-parse "refs/heads/$(cat opened)")
        printf '{"data":{"node":{"id":"pr_%s","headRefOid":"%s","reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}' "$name" "$head";;
    *) exit 93;;
esac
`)
	t.Setenv("PATH", commands+string(os.PathListSeparator)+os.Getenv("PATH"))
	w := &sources[0]
	w.fixture = newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), w.root)
	w.executor = &simulatedRepositoryProvider{testProvider: w.p, receipt: domain.BoundaryEnforced}
	reopenFixture(t, &w.fixture)
	w.owner = w.member(t, "开发", domain.Permanent)
	second, err := w.s.AddProjectRepository(w.ctx, w.scope.ProjectID, domain.ProjectRepositoryInput{Name: "web", RootPath: sources[1].root}, key("bind"))
	if err != nil {
		t.Fatal(err)
	}
	w.running = make(chan taskRun, 1)
	w.wait = 20 * time.Second
	startAnswerWorkspace(t, w)
	return publicationPair{w, commands, second.ID}
}

func (w publicationPair) remote(t *testing.T, name string) publicationFixture {
	t.Helper()
	return publicationFixture{fixture: w.fixture, commands: filepath.Join(w.commands, name)}
}

func (w publicationPair) result(t *testing.T, task domain.ID, text string) {
	t.Helper()
	publicationFixture{fixture: w.fixture}.publicationMessage(t, task, text)
}

func (w publicationPair) finish(t *testing.T, run taskRun, changed ...string) []domain.RepositoryWorktree {
	t.Helper()
	trees := selectedTrees(t, w.answerWorkspace, run)
	for _, tree := range trees {
		for _, name := range changed {
			if tree.Name == name {
				writeProjectFile(t, tree.Worktree.Path, "shared.txt", name+"-"+string(tree.ID))
			}
		}
	}
	w.complete(t, run)
	return trees
}

func (w publicationPair) published(t *testing.T, tree domain.RepositoryWorktree) domain.PublicationView {
	t.Helper()
	p, err := w.s.WorktreePublication(w.ctx, w.scope.ProjectID, tree.ID, "")
	if err != nil || p.AttemptID != tree.ID || p.Repository != "fixture/"+tree.Name || p.Status != "succeeded" || p.Head != p.PublishedHead || p.Head != p.RemoteHead {
		t.Fatalf("%s: status=%s tree=%s err=%v", tree.Name, p.Status, p.AttemptID, err)
	}
	return p
}

func TestPublicationPromptSelectedRepositories(t *testing.T) {
	w := newPublicationPair(t)
	api, web := w.remote(t, "api"), w.remote(t, "web")
	api.write(t, "hold", "")
	defer os.Remove(filepath.Join(api.commands, "hold"))
	var err error
	w.task, err = w.s.CreateTask(w.ctx, w.scope, domain.TaskInput{Title: "修复两个仓库的接口，完成后分别推送并创建 PR。", Kind: domain.CodingTask, AssigneeMemberID: w.owner.ID, RepositoryIDs: []domain.ID{w.scope.ProjectID, w.second}}, key("both"))
	if err != nil {
		t.Fatal(err)
	}
	first := w.next(t)
	checkPublicationGuidance(t, first.request, domain.PublicationCreate)
	trees := w.finish(t, first, "api", "web")
	if len(trees) != 2 || trees[0].ID != first.identity.AttemptID || trees[1].ID == first.identity.AttemptID {
		t.Fatal("invalid owner and tree mapping")
	}
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(api.commands, "waiting")); return err == nil })
	w.result(t, w.task.ID, "fixture/web")
	b := w.published(t, trees[1])
	if b.PullRequest != 42 {
		t.Fatal("missing second PR")
	}
	web.expectWrites(t, "push create")
	api.expectWrites(t, "")
	independent, err := w.s.CreateSubarea(w.ctx, w.scope, domain.SubareaInput{TaskInput: domain.TaskInput{Title: "更新显示后请推送", AssigneeMemberID: w.owner.ID, RepositoryIDs: []domain.ID{w.second}}}, key("second only"))
	if err != nil {
		t.Fatal(err)
	}
	other := w.next(t)
	one := w.finish(t, other, "web")
	if len(one) != 1 || one[0].ID != other.identity.AttemptID || one[0].RepositoryID != w.second {
		t.Fatal("second-only task used primary")
	}
	w.result(t, independent.ID, "fixture/web")
	if p := w.published(t, one[0]); p.PullRequest != 0 || p.TaskID != independent.ID || p.Branch == b.Branch {
		t.Fatal("unrelated task reused publication")
	}
	web.expectWrites(t, "push create push")
	api.expectWrites(t, "")
	if err := os.Remove(filepath.Join(api.commands, "hold")); err != nil {
		t.Fatal(err)
	}
	w.result(t, w.task.ID, "已确认 2 个仓库")
	a := w.published(t, trees[0])
	if a.PullRequest != 42 || a.Head == b.Head {
		t.Fatal("first target missing or aliased")
	}
	api.expectWrites(t, "push create")
	review := continueReview(t, w.answerWorkspace, b, "修复评审后只推送「web」的修改。")
	next := w.finish(t, review, "api", "web")
	if next[0].Worktree.BaseCommit != a.Head || next[1].Worktree.BaseCommit != b.Head {
		t.Fatal("review used another repository's published base")
	}
	w.result(t, w.task.ID, "提交为")
	update := w.published(t, next[1])
	if update.Parent != b.Head || update.PullRequest != b.PullRequest || update.Branch != b.Branch || update.Head == b.Head {
		t.Fatal("review did not fast-forward existing PR")
	}
	api.expectWrites(t, "push create")
	web.expectWrites(t, "push create push push")
}

func TestPublicationPromptSelectedResults(t *testing.T) {
	w := newPublicationPair(t)
	api, web := w.remote(t, "api"), w.remote(t, "web")
	var err error
	w.task, err = w.s.CreateSubarea(w.ctx, w.scope, domain.SubareaInput{TaskInput: domain.TaskInput{Title: "修改接口", AssigneeMemberID: w.owner.ID, RepositoryIDs: []domain.ID{w.second, w.scope.ProjectID}}}, key("reverse"))
	if err != nil {
		t.Fatal(err)
	}
	trees := w.finish(t, w.next(t), "api")
	for i, text := range []string{"只推送「we」的修改", "给「unknown」建 PR"} {
		w.message(t, domain.MessageInput{TaskID: w.task.ID, Content: text}, key(text))
		if i == 0 {
			w.result(t, w.task.ID, "指定的仓库")
		}
	}
	api.expectWrites(t, "")
	web.expectWrites(t, "")
	api.write(t, "fail", "")
	in := domain.MessageInput{TaskID: w.task.ID, Content: "请给两个仓库都建 PR。"}
	first := w.message(t, in, key("both"))
	w.result(t, w.task.ID, "本次没有可发布的改动")
	w.result(t, w.task.ID, "已确认 0 个仓库")
	if err := os.Remove(filepath.Join(api.commands, "fail")); err != nil {
		t.Fatal(err)
	}
	if sent := w.message(t, in, key("both")); sent.Message.ID != first.Message.ID {
		t.Fatal("source replay duplicated")
	}
	api.expectWrites(t, "")
	web.expectWrites(t, "")
	if _, err := w.s.AddWorkInput(w.ctx, w.scope, w.task.ID, domain.WorkInput{Content: "请给「api」建 PR。"}, key("api retry")); err != nil {
		t.Fatal(err)
	}
	w.result(t, w.task.ID, "PR #42")
	p := w.published(t, trees[1])
	if p.PullRequest != 42 || len(w.running) > 0 {
		t.Fatal("pure request launched a run or missed the second tree")
	}
	api.expectWrites(t, "push create")
	web.expectWrites(t, "")
}
