package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func TestProviderUsesCurrentWorktreeGrantAcrossAttempts(t *testing.T) {
	f := collaborationFixture{fixture: newFixture(t), running: make(chan taskRun, 1)}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	const name = "note.txt"
	if err := os.WriteFile(filepath.Join(repo, name), []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", name)
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "工作树项目", RootPath: repo}, key("worktree project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "编码"}, key("worktree channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	previous := f.member(t, "原负责人", domain.Temporary)
	task, _ := f.authorizeWrite(t, previous, repo)
	worker := f.member(t, "编码成员", domain.Permanent)
	grant := func(root, label string) domain.WorkspaceGrant {
		t.Helper()
		g, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: worker.ID, Root: root, Scope: domain.ReadWrite}, key(label))
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	root, other := grant(repo, "root grant"), grant(t.TempDir(), "other grant")
	if err := os.WriteFile(filepath.Join(other.ResolvedRoot, name), []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowWorkspaceChanges: true, AllowedWorkerIDs: []domain.ID{worker.ID}}, key("permit replacement under current policy")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, previous.ID, key("leave before starting")); err != nil {
		t.Fatal(err)
	}
	inbox, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(inbox.Items) != 1 || inbox.Items[0].Kind != domain.HandoverDecision {
		t.Fatalf("handover decision: %+v %v", inbox, err)
	}
	handover := inbox.Items[0]
	if _, err := f.s.AnswerDecision(f.ctx, handover.ID, domain.AnswerInput{Version: handover.Version, MemberID: worker.ID}, key("authorize replacement on the original directory")); err != nil {
		t.Fatal(err)
	}
	f.server, err = httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress, UserVersion: 100}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	var sessions atomic.Int64
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		native := req.NativeSessionID
		if native == "" {
			native = fmt.Sprintf("fixture-%d", sessions.Add(1))
		}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: native}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		run := taskRun{request: req, identity: id, release: make(chan struct{})}
		f.running <- run
		select {
		case <-run.release:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, NativeSessionID: native, Process: process, FinishedAt: &at, Text: "已处理"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	type providerPrompt struct {
		AfterSequence int64    `json:"after_sequence"`
		Permissions   []string `json:"permissions"`
		Worktree      *struct {
			Path         string    `json:"path"`
			WriteGrantID domain.ID `json:"write_grant_id"`
			Instruction  string    `json:"instruction"`
		} `json:"worktree"`
	}
	prompt := func(run taskRun) providerPrompt {
		t.Helper()
		var p providerPrompt
		if err := json.Unmarshal([]byte(run.request.Prompt), &p); err != nil {
			t.Fatalf("provider prompt: %v", err)
		}
		return p
	}
	write := func(run taskRun, id domain.ID, content, before string) *httptest.ResponseRecorder {
		args := fmt.Sprintf(`{"idempotency_key":%q,"content":%q,"write_grant_id":%q,"path":%q,"expected_hash":%q}`,
			content, content, id, name, key(before).PayloadSHA256)
		return f.tool(run, domain.MemberMCPPath, "write_workspace_file", args)
	}
	checkFile := func(dir, want string) {
		t.Helper()
		text, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(text) != want {
			t.Fatalf("file %s/%s = %q, want %q: %v", dir, name, text, want, err)
		}
	}
	settle := func(run taskRun) {
		close(run.release)
		f.waitForSettled(t, run.identity.TurnID)
	}
	start := func(label string) taskRun {
		t.Helper()
		attempt, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key(label))
		if err != nil {
			t.Fatal(err)
		}
		run := f.next(t)
		if run.identity.AttemptID != attempt.ID || run.identity.TaskID != task.ID {
			t.Fatalf("provider ran attempt %s of task %s, want %s of %s", run.identity.AttemptID, run.identity.TaskID, attempt.ID, task.ID)
		}
		return run
	}
	first := f.next(t)
	firstPrompt := prompt(first)
	rootRW, otherRW := "read_write:"+string(root.ID), "read_write:"+string(other.ID)
	if firstPrompt.Worktree == nil || firstPrompt.Worktree.WriteGrantID != root.ID || !slices.Contains(firstPrompt.Permissions, rootRW) || slices.Contains(firstPrompt.Permissions, otherRW) {
		t.Fatalf("first attempt permissions: %s", first.request.Prompt)
	}
	toolResponse[domain.ToolWriteWorkspaceFileResult](t, write(first, root.ID, "first", "base"))
	checkFile(first.request.CWD, "first")
	checkFile(repo, "base")
	settle(first)
	if err := os.WriteFile(filepath.Join(repo, name), []byte("new base"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", name)
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "new base")
	base := git("rev-parse", "HEAD")

	tree := start("start a new worktree")
	current, err := f.s.AgentRun(f.ctx, tree.identity.TurnID)
	if err != nil || current.Attempt == nil || current.Attempt.Worktree == nil {
		t.Fatalf("missing persisted worktree: %+v %v", current.Attempt, err)
	}
	checkout := current.Attempt.Worktree
	if checkout.State != domain.WorktreeActive || checkout.BaseCommit != base || checkout.Path == project.RootPath || tree.request.CWD != checkout.Path {
		t.Fatalf("provider directory %q disagrees with Git worktree %+v", tree.request.CWD, checkout)
	}
	checkFile(checkout.Path, "new base")
	treePrompt := prompt(tree)
	if treePrompt.Worktree == nil || treePrompt.Worktree.Path != checkout.Path || treePrompt.Worktree.WriteGrantID != root.ID {
		t.Fatalf("worktree path and effective write grant missing from provider input (native session %q, after_sequence %d): %s",
			tree.request.NativeSessionID, treePrompt.AfterSequence, tree.request.Prompt)
	}
	for _, expected := range []string{"完成后直接调用 submit_result", "工作树变更会随提交进入验收", "已有原生修改无需重复调用 publish_artifact", "read_workspace_file", "write_workspace_file"} {
		if !strings.Contains(treePrompt.Worktree.Instruction, expected) {
			t.Errorf("worktree prompt does not explain %q: %s", expected, treePrompt.Worktree.Instruction)
		}
	}
	if tree.request.NativeSessionID != "" || treePrompt.AfterSequence != 0 || tree.request.PromptCacheKey == first.request.PromptCacheKey ||
		strings.Contains(tree.request.Prompt, first.request.CWD) {
		t.Fatalf("worktree run must receive a fresh baseline and cache key: native session %q, after_sequence %d",
			tree.request.NativeSessionID, treePrompt.AfterSequence)
	}
	if !slices.Contains(treePrompt.Permissions, rootRW) || slices.Contains(treePrompt.Permissions, otherRW) {
		t.Fatalf("worktree attempt permissions: %v", treePrompt.Permissions)
	}
	denied := write(tree, other.ID, "outside", "base")
	if denied.Code != http.StatusOK || !strings.Contains(denied.Body.String(), `"isError":true`) || !strings.Contains(denied.Body.String(), "forbidden") {
		t.Fatalf("replacement assignee could write outside the original directory: %d %s", denied.Code, denied.Body.String())
	}
	toolResponse[domain.ToolWriteWorkspaceFileResult](t, write(tree, treePrompt.Worktree.WriteGrantID, "worktree", "new base"))
	checkFile(other.ResolvedRoot, "base")
	checkFile(checkout.Path, "worktree")
	checkFile(repo, "new base")
	checkFile(first.request.CWD, "first")
	args := `{"idempotency_key":"submit","summary":"此版本已经提交"}`
	submitted := toolResponse[domain.Submission](t, f.tool(tree, domain.MemberMCPPath, "submit_result", args))
	if err := os.WriteFile(filepath.Join(checkout.Path, name), []byte("changed after submission"), 0600); err != nil {
		t.Fatal(err)
	}
	settle(tree)
	if _, err := f.s.Review(f.ctx, f.scope, task.ID, domain.ReviewInput{SubmissionID: submitted.ID, Outcome: domain.ReviewAccepted}, key("accept submitted version")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("accepted an out-of-date worktree submission: %v", err)
	}
	preview, err := f.s.WorktreeReview(f.ctx, project.ID, current.Attempt.ID, domain.WorktreeReviewQuery{})
	if err != nil || preview.ApplyAllowed || !strings.Contains(preview.ApplyReason, "验收") {
		t.Fatalf("changes after submission were eligible for merge: %+v %v", preview, err)
	}
	_, err = f.s.ApplyWorktree(f.ctx, project.ID, current.Attempt.ID, domain.WorktreeApplyInput{Revision: preview.Revision}, key("apply changed version"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("changes after submission were applied: %v", err)
	}
	checkFile(repo, "new base")
}
