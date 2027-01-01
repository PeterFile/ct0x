package platform_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestProductWorktreeReleaseKeepsUnsubmittedChanges(t *testing.T) {
	testProductWorktreeCleanup(t, false)
}

func TestProductWorktreeDiscardRetainsSourceAndRecoversReceipt(t *testing.T) {
	testProductWorktreeCleanup(t, true)
}

func testProductWorktreeCleanup(t *testing.T, discard bool) {
	t.Helper()
	f := newFixture(t)
	var receipts *discardReceiptStore
	if discard {
		receipts = installDiscardReceiptStore(t, &f)
	}
	repo := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git(repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("unsubmitted.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(repo, "add", ".gitignore")
	git(repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	base := git(repo, "rev-parse", "HEAD")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "工作树项目", RootPath: repo}, key("tree project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "工作树频道"}, key("tree chat"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	worker := f.member(t, "编码", domain.Permanent)
	task, _ := f.startCodingTask(t, worker)
	in := domain.AttemptInput{}
	a, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, in, key("first tree"))
	if err != nil {
		t.Fatal(err)
	}
	executing, done := make(chan string, 1), make(chan struct{})
	f.p.run = func(ctx context.Context, request domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if strings.Contains(request.CWD, "/worktrees/") {
			executing <- request.CWD
			select {
			case <-done:
			case <-ctx.Done():
			}
		}
		if err := events(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if err := events(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "worktree-native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	registered := waitForAttemptWorktree(t, f, a.ID)
	select {
	case path := <-executing:
		if path != registered {
			t.Fatal("执行目录与登记的工作树不符")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("worktree execution did not start")
	}
	path := "/api/v1/projects/" + string(project.ID) + "/attempts/" + string(a.ID) + "/release-worktree"
	if response := productPost(t, f.s, path, "release-in-flight"); response.Code != http.StatusPreconditionFailed {
		t.Errorf("in-flight release: %d %s", response.Code, response.Body.String())
	}
	if discard {
		if _, err := f.s.WorktreeDiscardPreview(f.ctx, project.ID, a.ID); !errors.Is(err, domain.PreconditionFailed) {
			t.Errorf("in-flight discard preview: %v", err)
		}
	}
	close(done)
	attempt := func() domain.Attempt {
		t.Helper()
		page, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.ID == a.ID {
				return item
			}
		}
		t.Fatal("attempt missing")
		return domain.Attempt{}
	}
	waitFor(t, func() bool { return attempt().State == domain.RunSucceeded })
	if changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: task.ID}); err != nil || len(changes.Items) != 0 {
		t.Fatalf("工作树无变更时出现历史记录 %+v %v", changes, err)
	}
	if attempt().Worktree == nil || attempt().Worktree.BaseCommit != base {
		t.Fatalf("worktree did not select current Git HEAD: %+v", attempt().Worktree)
	}
	tree := attempt().Worktree.Path
	draft := filepath.Join(tree, "unsubmitted.txt")
	if err := os.WriteFile(draft, []byte("preserve me"), 0600); err != nil {
		t.Fatal(err)
	}
	if response := productPost(t, f.s, path, "dirty"); response.Code != http.StatusConflict {
		t.Errorf("dirty release: %d %s", response.Code, response.Body.String())
	}
	if content, err := os.ReadFile(draft); err != nil || string(content) != "preserve me" || attempt().Worktree.State != domain.WorktreeActive {
		t.Fatalf("unsubmitted changes were not retained: %q %v", content, err)
	}
	if discard {
		verifyProductWorktreeDiscard(t, f, receipts, project, channel, task, attempt(), repo, base, git)
		return
	}
	moved := tree + "-moved"
	if err := os.Rename(tree, moved); err != nil {
		t.Fatal(err)
	}
	if response := productPost(t, f.s, path, "moved"); response.Code != http.StatusPreconditionFailed {
		t.Errorf("release with stale registration: %d %s", response.Code, response.Body.String())
	}
	if content, err := os.ReadFile(filepath.Join(moved, "unsubmitted.txt")); err != nil || string(content) != "preserve me" ||
		attempt().Worktree.State != domain.WorktreeActive {
		t.Fatalf("unexpected release of a moved worktree: %q %v", content, err)
	}
	if err := os.Rename(moved, tree); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"clean", "clean", "already-released"} {
		if response := productPost(t, f.s, path, key); response.Code != http.StatusOK {
			t.Fatalf("clean release: %d %s", response.Code, response.Body.String())
		}
	}
	if _, err := os.Stat(tree); !os.IsNotExist(err) || attempt().Worktree.State != domain.WorktreeReleased ||
		strings.Contains(git(repo, "worktree", "list", "--porcelain"), tree) {
		t.Fatalf("worktree was not released: %+v %v", attempt().Worktree, err)
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, project.ID, domain.ScopeUpdate{Archived: &archived}, key("archive released project")); err != nil {
		t.Fatal(err)
	}
	if response := productPost(t, f.s, path, "clean"); response.Code != http.StatusOK {
		t.Fatalf("archived release replay: %d %s", response.Code, response.Body)
	}
	if response := productPost(t, f.s, path, "archive-new-key"); response.Code != http.StatusConflict {
		t.Fatalf("archived fresh release: %d %s", response.Code, response.Body)
	}
}

func TestAutomaticWorktreeRejectsReplacedProjectRoot(t *testing.T) {
	f := newFixture(t)
	parent := t.TempDir()
	repo := filepath.Join(parent, "source")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return string(out)
	}
	makeRepo := func(content string) {
		t.Helper()
		if err := os.Mkdir(repo, 0700); err != nil {
			t.Fatal(err)
		}
		git("init", "-q")
		if err := os.WriteFile(filepath.Join(repo, "note.txt"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "note.txt")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	}
	makeRepo("original repository")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "工作树项目", RootPath: repo}, key("replacement project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "工作树频道"}, key("replacement channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	worker := f.member(t, "编码", domain.Permanent)
	task, _ := f.startCodingTask(t, worker)
	a, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("queue worktree before root replacement"))
	if err != nil || a.State != domain.RunStarting || a.Worktree != nil {
		t.Fatalf("could not queue an attempt against the original directory: %+v, %v", a, err)
	}
	if err := os.Rename(repo, filepath.Join(parent, "original")); err != nil {
		t.Fatal(err)
	}
	makeRepo("replacement repository")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, attempt := range page.Items {
			if attempt.ID == a.ID {
				return attempt.State == domain.RunNotStarted && attempt.Worktree == nil && attempt.TurnID == ""
			}
		}
		return false
	})
	if info, err := f.s.Task(f.ctx, f.scope, task.ID); err != nil || info.Startable {
		t.Fatalf("目录已替换，不能显示可重试 %v", err)
	}
	if retry, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("deny retry with replaced root")); !errors.Is(err, domain.PreconditionFailed) || retry.ID != "" {
		t.Fatalf("retry re-used the replaced directory: %+v, %v", retry, err)
	}
	if list := git("worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 || len(f.p.runs) != 0 {
		t.Fatalf("replacement repository was used for execution: %q", list)
	}
}
