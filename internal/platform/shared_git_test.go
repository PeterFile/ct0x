package platform_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func TestChatSharesPhysicalGitDirectory(t *testing.T) {
	repo := answerWorkspace{root: directProjectRoot(t)}
	repo.git(t, "init", "-q")
	repo.git(t, "commit", "--allow-empty", "-qm", "base")
	worktree := func(name string) string {
		t.Helper()
		dir := filepath.Join(directProjectRoot(t), name)
		repo.git(t, "worktree", "add", "-q", "-b", name, dir)
		return dir
	}
	first, second := worktree("author"), worktree("reviewer")
	other := answerWorkspace{root: directProjectRoot(t)}
	other.git(t, "init", "-q")
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), first)
	channel := func(name, root string) fixture {
		t.Helper()
		project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: name, RootPath: root}, key("project-"+name))
		if err != nil {
			t.Fatal(err)
		}
		ch, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: name}, key("channel-"+name))
		if err != nil {
			t.Fatal(err)
		}
		g := f
		g.scope = domain.Scope{ProjectID: project.ID, ChannelID: ch.ID}
		return g
	}
	g, h := channel("同仓库", second), channel("另一个仓库", other.root)
	author, reviewer, outsider := f.member(t, "甲", domain.Permanent), g.member(t, "乙", domain.Permanent), h.member(t, "丙", domain.Permanent)

	holding := make(chan domain.ID, 1)
	release := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if req.CWD == first {
			id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return domain.ExecutionReceipt{}, err
			}
			holding <- id.TurnID
			select {
			case <-release:
			case <-ctx.Done():
			}
			return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process, AcceptedAt: &at}, nil
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: "已处理", Process: process, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	send := func(to fixture, member domain.Member, body string) {
		t.Helper()
		to.message(t, domain.MessageInput{Content: body, RecipientMemberIDs: []domain.ID{member.ID}}, key(body))
	}
	send(f, author, "请提交当前改动")
	if got := nextRun(t, f.p); got.CWD != first {
		t.Fatal("提交没有进入用户指定的工作目录")
	}
	var turn domain.ID
	select {
	case turn = <-holding:
	case <-time.After(4 * time.Second):
		t.Fatal("首轮未确认接收")
	}
	_, common, _, err := workspacefs.ResolveRoot(filepath.Join(repo.root, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	checkClaim := func() {
		t.Helper()
		claims := nodeBehaviorClaims(t, f, turn)
		if len(claims) != 2 || !slices.ContainsFunc(claims, func(c domain.ResourceClaim) bool { return c.Key == common }) {
			t.Fatalf("未同时占用工作目录和真实公共目录 %+v", claims)
		}
	}
	checkClaim()
	if run, err := f.s.AgentRun(f.ctx, turn); err != nil || run.WorkspaceAccess != "项目原目录" {
		t.Fatalf("工作位置失真 %q %v", run.WorkspaceAccess, err)
	}
	for i, body := range []string{"请查看 git status 和提交历史，不要提交", "把评估表提交到仓库的输出目录"} {
		send(g, reviewer, body)
		if got := nextRun(t, f.p); got.CWD != second {
			t.Fatalf("普通操作被阻塞 %q", body)
		}
		waitFor(t, func() bool {
			runs, err := g.s.AgentRuns(g.ctx, g.scope, reviewer.ID, domain.PageQuery{})
			return err == nil && len(runs.Items) == i+1 && runs.Items[0].State == domain.RunSucceeded
		})
	}
	send(g, reviewer, "请切换到 feature 分支")
	if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, turn, key("stop")); err != nil {
		t.Fatal(err)
	}
	checkClaim()
	close(release)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, turn)
		return err == nil && run.State == domain.RunUnknown
	})
	checkClaim()
	waitFor(t, func() bool {
		var queued bool
		err := f.db.View(f.ctx, func(r domain.Reader) error {
			pending, err := r.PendingChatWakeups(g.scope, reviewer.ID, 1)
			queued = len(pending) == 1
			return err
		})
		return err == nil && queued
	})
	send(h, outsider, "执行 git add README.md")
	if got := nextRun(t, f.p); got.CWD != other.root {
		t.Fatalf("共享仓库提前开始或独立仓库被阻塞，工作目录 %s", got.CWD)
	}
	in := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, turn, in, key("busy")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("仍在运行时允许释放占用 %v", err)
	}
	checkClaim()
	f.p.inspect.Store(domain.ProcessAbsent)
	if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, turn, in, key("exit")); err != nil {
		t.Fatal(err)
	}
	if claims := nodeBehaviorClaims(t, f, turn); len(claims) != 0 {
		t.Fatalf("核实退出后仍占用目录 %+v", claims)
	}
	if got := nextRun(t, f.p); got.CWD != second {
		t.Fatal("等待切换分支的原请求没有恢复")
	}
}
