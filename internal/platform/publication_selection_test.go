package platform_test

import (
	"errors"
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
	return namedPublicationPair(t, "api", "web")
}

func namedPublicationPair(t *testing.T, primary, secondary string) publicationPair {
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
		local := primary
		if name == "web" {
			local = secondary
		}
		root := filepath.Join(directProjectRoot(t), local)
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		repo := repositoryFixture(t, root, "")
		repo.git(t, "branch", "-M", "main")
		dir := filepath.Join(commands, name)
		repo.git(t, "clone", "-q", "--bare", "--no-hardlinks", root, dir)
		repo.git(t, "remote", "add", "origin", "https://github.com/fixture/"+name+".git")
		writePublicationPairResponses(t, dir, name, repo.git(t, "rev-parse", "HEAD"))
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
        if test -n "$head" && test -e hold-create; then
            if test -e observed; then
                touch waiting-create
                while test -e hold-create; do sleep .05; done
            else
                touch observed
            fi
        fi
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
	second, err := w.s.AddProjectRepository(w.ctx, w.scope.ProjectID, domain.ProjectRepositoryInput{Name: secondary, RootPath: sources[1].root}, key("bind"))
	if err != nil {
		t.Fatal(err)
	}
	w.running = make(chan taskRun, 1)
	w.wait = 20 * time.Second
	startAnswerWorkspace(t, w)
	return publicationPair{w, commands, second.ID}
}

func writePublicationPairResponses(t *testing.T, dir, name, base string) {
	t.Helper()
	preview := domain.PublicationView{}
	preview.Parent, preview.Head, preview.Branch = base, "HEAD_OID", "SOURCE_BRANCH"
	for _, phase := range []string{"initial", "pushed", "open"} {
		state := ""
		if phase == "open" {
			state = "OPEN"
		}
		raw := publicationRepository(preview, state, "SUCCESS", phase != "initial")
		raw = strings.NewReplacer("fixture/example", "fixture/"+name, `"repo"`, `"`+name+`"`, `"pr"`, `"pr_`+name+`"`).Replace(raw)
		publicationFile(t, filepath.Join(dir, phase+".json"), raw)
	}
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

func (w publicationPair) source(t *testing.T, task domain.ID) domain.ID {
	t.Helper()
	var message domain.ID
	if err := w.db.View(w.ctx, func(r domain.Reader) error {
		q, err := r.ActivePublicationRequest(w.scope, task)
		message = q.SourceMessageID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return message
}

func (w publicationPair) verifyPush(t *testing.T, message domain.ID, tree domain.RepositoryWorktree) {
	t.Helper()
	var head, branch string
	waitFor(t, func() bool {
		if err := w.db.View(w.ctx, func(r domain.Reader) error {
			q, err := r.PublicationRequest(w.scope, message)
			if err != nil {
				return err
			}
			for _, target := range q.Targets {
				if target.TreeID != tree.ID || target.Head == "" {
					continue
				}
				p, err := r.WorktreePublication(w.scope, q.TaskID, target.RepositoryKey)
				if errors.Is(err, domain.NotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				if p.AttemptID == tree.ID && p.PublishedHead == target.Head && p.RemoteHead == target.Head {
					if p.Branch != "worktree/"+string(q.TaskID) || target.RepositoryID != tree.RepositoryID || p.Head != target.Head {
						t.Fatal("push used another target")
					}
					head, branch = target.Head, p.Branch
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return head != ""
	})
	remoteName := "api"
	if tree.RepositoryID == w.second {
		remoteName = "web"
	}
	remote := answerWorkspace{root: filepath.Join(w.commands, remoteName)}
	if remote.git(t, "rev-parse", "refs/heads/"+branch) != head || remote.git(t, "show", head+":shared.txt") != tree.Name+"-"+string(tree.ID) {
		t.Fatal("remote tree or commit differs from the pinned target")
	}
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
	source := w.source(t, w.task.ID)
	trees := w.finish(t, first, "api", "web")
	if len(trees) != 2 || trees[0].ID != first.identity.AttemptID || trees[1].ID == first.identity.AttemptID {
		t.Fatal("invalid owner and tree mapping")
	}
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(api.commands, "waiting")); return err == nil })
	w.verifyPush(t, source, trees[1])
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
	otherSource := w.source(t, independent.ID)
	one := w.finish(t, other, "web")
	if len(one) != 1 || one[0].ID != other.identity.AttemptID || one[0].RepositoryID != w.second {
		t.Fatal("second-only task used primary")
	}
	w.verifyPush(t, otherSource, one[0])
	w.result(t, independent.ID, "fixture/web")
	if p := w.published(t, one[0]); p.PullRequest != 0 || p.TaskID != independent.ID || p.Branch == b.Branch {
		t.Fatal("unrelated task reused publication")
	}
	w.message(t, domain.MessageInput{TaskID: independent.ID, Content: "请给「api」建 PR。"}, key("unselected"))
	w.result(t, independent.ID, "指定的仓库")
	web.expectWrites(t, "push create push")
	api.expectWrites(t, "")
	if err := os.Remove(filepath.Join(api.commands, "hold")); err != nil {
		t.Fatal(err)
	}
	w.verifyPush(t, source, trees[0])
	w.result(t, w.task.ID, "已确认 2 个仓库")
	history, err := w.s.History(w.ctx, w.scope, domain.HistoryQuery{SubareaID: &w.task.ID, SourceKinds: []domain.SourceKind{domain.SourcePlatform}})
	if err != nil {
		t.Fatal(err)
	}
	var notices string
	for _, m := range history.Items {
		notices += m.Content + "\n"
	}
	if err := w.db.View(w.ctx, func(r domain.Reader) error {
		q, err := r.PublicationRequest(w.scope, source)
		if err != nil {
			return err
		}
		for _, name := range []string{"api", "web"} {
			label := "fixture/" + name + " 的远端分支"
			if strings.Count(notices, label) != 1 || strings.Count(q.Result, label) != 1 {
				t.Fatalf("missing or repeated %s result", name)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := w.published(t, trees[0])
	if a.PullRequest != 42 || a.Head == b.Head {
		t.Fatal("first target missing or aliased")
	}
	api.expectWrites(t, "push create")
	review := continueReview(t, w.answerWorkspace, b, "修复评审后只推送「web」的修改。")
	reviewSource := w.source(t, w.task.ID)
	next := w.finish(t, review, "api", "web")
	if next[0].Worktree.BaseCommit != a.Head || next[1].Worktree.BaseCommit != b.Head {
		t.Fatal("review used another repository's published base")
	}
	w.verifyPush(t, reviewSource, next[1])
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
	input, err := w.s.AddWorkInput(w.ctx, w.scope, w.task.ID, domain.WorkInput{Content: "请给「api」建 PR。"}, key("api retry"))
	if err != nil {
		t.Fatal(err)
	}
	w.verifyPush(t, input.SourceMessageID, trees[1])
	w.result(t, w.task.ID, "PR #42")
	p := w.published(t, trees[1])
	if p.PullRequest != 42 || len(w.running) > 0 {
		t.Fatal("pure request launched a run or missed the second tree")
	}
	api.expectWrites(t, "push create")
	web.expectWrites(t, "")
}

func TestPublicationPromptPrivateChatCannotAuthorize(t *testing.T) {
	f := newDirectFixture(t, false, nil)
	repo := repositoryFixture(t, directProjectRoot(t), "")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "测试项目", RootPath: repo.root}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "项目频道"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	chat := f.directChat(t, f.documentBot(t, "私聊助手"), project.ID, "沟通")
	m := f.directSend(t, chat.ID, "修复后请推送并创建 PR。")
	req := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	if req.Boundary == nil || len(req.Boundary.WritableRoots) > 0 || strings.Contains(req.Prompt, "The workspace handles") || strings.Contains(req.Prompt, repo.root) {
		t.Fatal("private chat acquired task permissions")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		for _, s := range []domain.Scope{scope, m.Scope} {
			if _, err := r.PublicationRequest(s, m.ID); !errors.Is(err, domain.NotFound) {
				t.Fatal("private chat became a publication request", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if page, err := f.s.Tasks(f.ctx, scope, domain.PageQuery{}); err != nil || len(page.Items) != 0 {
		t.Fatal("private chat dispatched task work", err)
	}
}

func TestPublicationPromptTargetsSurvivePartialCompletion(t *testing.T) {
	for _, mode := range []string{"restart", "withdraw", "failed"} {
		t.Run(mode, func(t *testing.T) {
			w := newPublicationPair(t)
			api, web := w.remote(t, "api"), w.remote(t, "web")
			flag := "hold"
			if mode == "failed" {
				flag = "fail"
			}
			marker := filepath.Join(api.commands, flag)
			api.write(t, flag, "")
			defer os.Remove(marker)
			task, err := w.s.CreateTask(w.ctx, w.scope, domain.TaskInput{Title: "更新接口", AssigneeMemberID: w.owner.ID, RepositoryIDs: []domain.ID{w.scope.ProjectID, w.second}}, key("task"))
			if err != nil {
				t.Fatal(err)
			}
			trees := w.finish(t, w.next(t), "web", "api")
			in := domain.MessageInput{SubareaID: task.ID, Content: "请推送并建 PR"}
			request := w.message(t, in, key("publish"))
			w.verifyPush(t, request.Message.ID, trees[1])
			w.result(t, task.ID, "fixture/web")
			web.expectWrites(t, "push create")
			api.expectWrites(t, "")
			if mode != "failed" {
				waitFor(t, func() bool { _, err := os.Stat(filepath.Join(api.commands, "waiting")); return err == nil })
				if err := w.db.View(w.ctx, func(r domain.Reader) error {
					q, err := r.PublicationRequest(w.scope, request.Message.ID)
					if err != nil {
						return err
					}
					if q.State != domain.PublicationReady || len(q.Targets) != 2 || q.Targets[0].Head == "" || q.Targets[0].Result != "" || q.Targets[1].Head == "" || !q.Targets[1].Succeeded {
						t.Fatal("concurrent progress lost")
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "restart":
				reopenFixture(t, &w.fixture)
			case "withdraw":
				w.message(t, domain.MessageInput{ReplyToMessageID: request.Message.ID, Content: "先别推送。"}, key("withdraw"))
				w.result(t, task.ID, "已撤销")
			case "failed":
				w.result(t, task.ID, "已确认 1 个仓库")
				w.result(t, task.ID, "1 个仓库未完成发布")
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "restart":
				if err := w.s.Start(w.ctx); err != nil {
					t.Fatal(err)
				}
				w.verifyPush(t, request.Message.ID, trees[0])
				w.result(t, task.ID, "已确认 2 个仓库")
			case "withdraw":
				if _, err := w.s.WorktreePublication(w.ctx, w.scope.ProjectID, trees[0].ID, domain.PublicationPush); err != nil {
					t.Fatal(err)
				}
			case "failed":
				retry := w.message(t, domain.MessageInput{TaskID: task.ID, Content: "只给 api 提 PR。"}, key("retry"))
				w.verifyPush(t, retry.Message.ID, trees[0])
				w.result(t, task.ID, "fixture/api 的远端分支")
			}
			if replay := w.message(t, in, key("publish")); replay.Message.ID != request.Message.ID {
				t.Fatal("original replay changed the request")
			}
			if mode == "withdraw" {
				api.expectWrites(t, "")
			} else {
				api.expectWrites(t, "push create")
			}
			web.expectWrites(t, "push create")
		})
	}
}

func TestPublicationPromptRepositorySuffix(t *testing.T) {
	w := namedPublicationPair(t, "网页", "网页仓")
	api, web := w.remote(t, "api"), w.remote(t, "web")
	create := func(ids ...domain.ID) (domain.Task, []domain.RepositoryWorktree) {
		t.Helper()
		task, err := w.s.CreateTask(w.ctx, w.scope, domain.TaskInput{Title: "修改返回值", AssigneeMemberID: w.owner.ID, RepositoryIDs: ids}, key("task-"+string(ids[0])))
		if err != nil {
			t.Fatal(err)
		}
		return task, w.finish(t, w.next(t), "网页", "网页仓")
	}
	both, trees := create(w.scope.ProjectID, w.second)
	for _, text := range []string{"请给网页仓建 PR。", "只推送网页仓的修改。"} {
		result := w.message(t, domain.MessageInput{TaskID: both.ID, Content: text}, key(text))
		if err := w.db.View(w.ctx, func(r domain.Reader) error {
			if _, err := r.PublicationRequest(w.scope, result.Message.ID); !errors.Is(err, domain.NotFound) {
				t.Fatal("ambiguous repository authorized", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	w.result(t, both.ID, "「准确仓名」")
	api.expectWrites(t, "")
	web.expectWrites(t, "")
	exact := w.message(t, domain.MessageInput{TaskID: both.ID, Content: "只推送「网页仓」的修改。"}, key("quoted"))
	w.verifyPush(t, exact.Message.ID, trees[1])
	w.result(t, both.ID, "fixture/web")
	api.expectWrites(t, "")
	web.expectWrites(t, "push")
	only, single := create(w.second)
	implicit := w.message(t, domain.MessageInput{TaskID: only.ID, Content: "请给网页仓建 PR。"}, key("full-name"))
	w.verifyPush(t, implicit.Message.ID, single[0])
	w.result(t, only.ID, "PR #42")
	api.expectWrites(t, "")
	web.expectWrites(t, "push push create")
}

func TestPublicationPromptNamedWithdrawal(t *testing.T) {
	for _, mode := range []string{"pinned", "pushed", "restart", "ambiguous"} {
		t.Run(mode, func(t *testing.T) {
			primary, secondary := "api", "web"
			if mode == "ambiguous" {
				primary, secondary = "网页", "网页仓"
			}
			w := namedPublicationPair(t, primary, secondary)
			api, web := w.remote(t, "api"), w.remote(t, "web")
			hold, waiting := "hold", "waiting"
			if mode == "pushed" {
				hold, waiting = "hold-create", "waiting-create"
			}
			api.write(t, hold, "")
			web.write(t, "hold", "")
			a, b := filepath.Join(api.commands, hold), filepath.Join(web.commands, "hold")
			defer os.Remove(a)
			defer os.Remove(b)
			task, err := w.s.CreateTask(w.ctx, w.scope, domain.TaskInput{Title: "修改接口", AssigneeMemberID: w.owner.ID, RepositoryIDs: []domain.ID{w.scope.ProjectID, w.second}}, key("task"))
			if err != nil {
				t.Fatal(err)
			}
			trees := w.finish(t, w.next(t), primary, secondary)
			request := w.message(t, domain.MessageInput{TaskID: task.ID, Content: "请给两个仓库都建 PR。"}, key("request"))
			waitFor(t, func() bool { _, err := os.Stat(filepath.Join(web.commands, "waiting")); return err == nil })
			pushed := ""
			if mode == "pushed" {
				w.verifyPush(t, request.Message.ID, trees[0])
				pushed = "push"
			}
			waitFor(t, func() bool { _, err := os.Stat(filepath.Join(api.commands, waiting)); return err == nil })
			read := func() domain.PublicationRequest {
				t.Helper()
				var q domain.PublicationRequest
				if err := w.db.View(w.ctx, func(r domain.Reader) error {
					var err error
					q, err = r.PublicationRequest(w.scope, request.Message.ID)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if len(q.Targets) != 2 || q.Targets[0].Head == "" || q.Targets[1].Head == "" {
					t.Fatal("both heads must be pinned")
				}
				return q
			}
			before := read()
			switch mode {
			case "pinned":
				w.message(t, domain.MessageInput{SubareaID: task.ID, Content: "请先不要推送「api」仓库的修改。"}, key("cancel"))
			case "restart":
				w.message(t, domain.MessageInput{ReplyToMessageID: request.Message.ID, Content: "别给「api」建 PR。"}, key("cancel"))
			case "pushed":
				if _, err := w.s.AddWorkInput(w.ctx, w.scope, task.ID, domain.WorkInput{Content: "请撤销给「api」创建 PR 的请求。"}, key("cancel")); err != nil {
					t.Fatal(err)
				}
			case "ambiguous":
				w.message(t, domain.MessageInput{TaskID: task.ID, Content: "别给网页仓建 PR。"}, key("cancel"))
			}
			after := read()
			if mode == "ambiguous" {
				w.result(t, task.ID, "无法唯一确定仓库")
				if after.State != domain.PublicationSettled {
					t.Fatal("ambiguous withdrawal left a live request")
				}
			} else {
				w.result(t, task.ID, "api：已撤销")
				if after.State != domain.PublicationReady || !after.Targets[0].Revoked || after.Targets[1] != before.Targets[1] || after.ExpiresAt != before.ExpiresAt {
					t.Fatal("named withdrawal changed the wrong target")
				}
			}
			if mode == "restart" {
				reopenFixture(t, &w.fixture)
				if q := read(); !q.Targets[0].Revoked || q.State != domain.PublicationReady {
					t.Fatal("withdrawal did not survive restart")
				}
			}
			if err := os.Remove(a); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(b); err != nil {
				t.Fatal(err)
			}
			if mode == "restart" {
				if err := w.s.Start(w.ctx); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := w.s.WorktreePublication(w.ctx, w.scope.ProjectID, trees[0].ID, ""); err != nil {
				t.Fatal(err)
			}
			if mode == "ambiguous" {
				if _, err := w.s.WorktreePublication(w.ctx, w.scope.ProjectID, trees[1].ID, ""); err != nil {
					t.Fatal(err)
				}
				web.expectWrites(t, "")
			} else {
				w.verifyPush(t, request.Message.ID, trees[1])
				w.result(t, task.ID, "已确认 1 个仓库发布成功。已撤销 1 个仓库的自动发布。")
				if mode == "pushed" {
					w.result(t, task.ID, "api：已确认推送。创建 PR 的请求已撤销。")
				}
				if q := read(); q.State != domain.PublicationSettled || !q.Targets[0].Revoked || !q.Targets[1].Succeeded {
					t.Fatal("unaffected repository was not published")
				}
				web.expectWrites(t, "push create")
			}
			api.expectWrites(t, pushed)
			if len(w.running) != 0 {
				t.Fatal("withdrawal launched a task")
			}
		})
	}
}
