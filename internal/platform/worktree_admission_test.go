package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func pauseWorktreeGit(t *testing.T, root, command string, want error, operation func() error) func() {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
if [ "$3" = "$AW_ROOT" ]; then
	for arg do
		if [ "$arg" = "$AW_COMMAND" ]; then
			: > "$AW_GATE/ready"
			while [ ! -f "$AW_GATE/resume" ]; do sleep 0.02; done
			break
		fi
	done
fi
PATH="$AW_PATH" exec git "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_ROOT", root)
	t.Setenv("AW_GATE", dir)
	t.Setenv("AW_COMMAND", command)
	t.Setenv("AW_PATH", os.Getenv("PATH"))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	done := make(chan struct{})
	var result error
	go func() {
		result = operation()
		close(done)
	}()
	finish := sync.OnceFunc(func() {
		if err := os.WriteFile(filepath.Join(dir, "resume"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		<-done
		if !errors.Is(result, want) {
			t.Errorf("工作树操作返回 %v，预期 %v", result, want)
		}
	})
	t.Cleanup(finish)
	waitForLaunchTest(t, func() bool {
		select {
		case <-done:
			t.Fatalf("工作树操作未执行到 Git %s 就已返回 %v", command, result)
		default:
		}
		_, err := os.Stat(filepath.Join(dir, "ready"))
		return err == nil
	})
	return finish
}

func worktreeProject(t *testing.T, f fixture, name, path string) fixture {
	t.Helper()
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: name, RootPath: path}, key("project-"+name))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: name}, key("channel-"+name))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: ch.ID}
	return f
}

func prepareIndependentApply(t *testing.T, f fixture, owner domain.Member) func() error {
	t.Helper()
	task, _ := f.startCodingTask(t, owner)
	attempt, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("peer"))
	if err != nil {
		t.Fatal(err)
	}
	f.p.run = func(_ context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if filepath.Base(req.CWD) == string(attempt.ID) {
			if err := os.WriteFile(filepath.Join(req.CWD, "peer.txt"), []byte("peer"), 0600); err != nil {
				return domain.ExecutionReceipt{}, err
			}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	waitForLaunchTest(t, func() bool {
		page, err := f.s.Attempts(f.ctx, f.scope, task.ID, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].State == domain.RunSucceeded
	})
	review, err := f.s.WorktreeReview(f.ctx, f.scope.ProjectID, attempt.ID, domain.WorktreeReviewQuery{})
	if err != nil || !review.ApplyAllowed {
		t.Fatalf("独立仓库不能合回 %+v %v", review, err)
	}
	in := domain.WorktreeApplyInput{Revision: review.Revision, Author: domain.WorktreeAuthor{Name: "Test", Email: "test@example.invalid"}}
	return func() error {
		_, err := f.s.ApplyWorktree(f.ctx, f.scope.ProjectID, attempt.ID, in, key("apply peer"))
		return err
	}
}

func TestWorktreeAdmissionDuringApply(t *testing.T) {
	for _, command := range []string{"write-tree", "pack-objects"} {
		t.Run(command, func(t *testing.T) {
			testWorktreeAdmission(t, command)
		})
	}
}

func TestWorktreeAdmissionDuringSync(t *testing.T) {
	testWorktreeAdmission(t, "sync")
}

func TestWorktreeAdmissionDuringCleanup(t *testing.T) {
	for _, command := range []string{"release", "discard"} {
		t.Run(command, func(t *testing.T) {
			testWorktreeAdmission(t, command)
		})
	}
}

func testWorktreeAdmission(t *testing.T, command string) {
	f := sealedWorktree(t, false, false)
	nextRun(t, f.p)
	f.p.run = nil
	root, err := filepath.EvalSymlinks(filepath.Dir(f.note))
	if err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(directProjectRoot(t), "linked")
	if command == "release" {
		linked = filepath.Join(root, "nested")
		f.git("init", "-q", linked)
	} else {
		f.git("worktree", "add", "-q", "-b", "linked", linked)
	}
	other := answerWorkspace{root: directProjectRoot(t)}
	other.git(t, "init", "-q")
	other.git(t, "commit", "--allow-empty", "-qm", "base")
	g := worktreeProject(t, f.fixture, "同仓", linked)
	h := worktreeProject(t, f.fixture, "独立", other.root)
	members := []domain.Member{
		f.member(t, "原目录", domain.Permanent),
		g.member(t, "同仓目录", domain.Permanent),
		h.member(t, "独立目录", domain.Permanent),
	}
	var applyPeer func() error
	if command == "write-tree" {
		applyPeer = prepareIndependentApply(t, h, members[2])
	} else if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	project, attempt := f.scope.ProjectID, f.attempt.ID
	var finish func()
	switch command {
	case "sync":
		f.git("commit", "--allow-empty", "-qm", "new baseline")
		review, err := f.s.WorktreeReview(f.ctx, project, attempt, domain.WorktreeReviewQuery{})
		if err != nil || !review.SyncPreview {
			t.Fatalf("同步预览失败 %v", err)
		}
		plan, err := f.s.WorktreeThreeWay(f.ctx, project, attempt, review.Revision)
		if err != nil || !plan.SyncAllowed {
			t.Fatalf("同步计划失败 %v", err)
		}
		in := domain.WorktreeSyncInput{Revision: review.Revision, MergeVersion: plan.Version}
		finish = pauseWorktreeGit(t, f.attempt.Worktree.Path, "write-tree", nil, func() error {
			_, err := f.s.SyncWorktree(f.ctx, project, attempt, in, key("sync"))
			return err
		})
	case "release":
		if err := os.WriteFile(filepath.Join(f.attempt.Worktree.Path, "note.txt"), []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
		finish = pauseWorktreeGit(t, root, "worktree", nil, func() error {
			_, err := f.s.ReleaseWorktree(f.ctx, project, attempt, key("release"))
			return err
		})
	case "discard":
		preview, err := f.s.WorktreeDiscardPreview(f.ctx, project, attempt)
		if err != nil {
			t.Fatal(err)
		}
		in := domain.WorktreeDiscardInput{Revision: preview.Revision, Confirmation: preview.Confirmation}
		finish = pauseWorktreeGit(t, root, "worktree", nil, func() error {
			_, err := f.s.DiscardWorktree(f.ctx, project, attempt, in, key("discard"))
			return err
		})
	default:
		review, err := f.s.WorktreeReview(f.ctx, project, attempt, domain.WorktreeReviewQuery{})
		if err != nil || !review.ApplyAllowed {
			t.Fatalf("合回预览失败 %+v %v", review, err)
		}
		var want error
		if command == "pack-objects" {
			want = domain.Conflict
		}
		finish = pauseWorktreeGit(t, f.attempt.Worktree.Path, command, want, func() error {
			_, err := f.s.ApplyWorktree(f.ctx, project, attempt, domain.WorktreeApplyInput{Revision: review.Revision}, key("apply"))
			return err
		})
	}
	if applyPeer != nil {
		applied := make(chan error, 1)
		go func() { applied <- applyPeer() }()
		select {
		case err := <-applied:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(launchTestTimeout):
			finish()
			<-applied
			t.Fatal("独立仓库的合回受阻")
		}
		if data, err := os.ReadFile(filepath.Join(other.root, "peer.txt")); err != nil || string(data) != "peer" {
			t.Fatalf("独立仓库没有收到合回内容 %q %v", data, err)
		}
	}
	sent := make(chan error, 1)
	go func() {
		for i, dst := range []fixture{f.fixture, g, h} {
			in := domain.MessageInput{Content: "请提交当前改动", RecipientMemberIDs: []domain.ID{members[i].ID}}
			if i == 0 && command == "discard" {
				in.Content = "请检查文件标题"
			}
			if _, err := dst.s.SendMessage(dst.ctx, dst.scope, in, key("send-"+members[i].Name)); err != nil {
				sent <- err
				return
			}
		}
		sent <- nil
	}()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		finish()
		<-sent
		t.Fatalf("%s 暂停时，消息投递受阻", command)
	}
	select {
	case req := <-f.p.runs:
		if req.CWD != other.root {
			t.Fatalf("同源仓库在工作树操作完成前启动 %s", req.CWD)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("Git %s 暂停时，独立仓库没有开始执行", command)
	}
	for i, dst := range []fixture{f.fixture, g} {
		if err := dst.db.View(dst.ctx, func(r domain.Reader) error {
			pending, err := r.PendingChatWakeups(dst.scope, members[i].ID, 1)
			if err == nil && len(pending) != 1 {
				t.Errorf("%s 的消息没有留在队列中", members[i].Name)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if command == "pack-objects" {
		if _, err := f.s.LeaveMember(f.ctx, f.scope, f.task.AssigneeMemberID, key("leave")); err != nil {
			t.Fatal(err)
		}
	}
	finish()
	if command == "pack-objects" && (f.git("rev-list", "--count", "HEAD") != "1" ||
		f.git("for-each-ref", "--format=%(objectname)", "refs/agent-workspace/worktree-review/") != "") {
		t.Fatal("成员离开后仍写入了目标分支或留下待合回的提交")
	}
	for i, dst := range []fixture{f.fixture, g} {
		waitForLaunchTest(t, func() bool {
			runs, err := dst.s.AgentRuns(dst.ctx, dst.scope, members[i].ID, domain.PageQuery{})
			return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
		})
	}
}
