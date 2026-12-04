package platform_test

import (
	"context"
	"encoding/json"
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

func TestProviderUsesCurrentWorktreeGrantBetweenSourceAttempts(t *testing.T) {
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
	base := git("rev-parse", "HEAD")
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
	if _, err := f.s.LeaveMember(f.ctx, f.scope, previous.ID, key("leave before starting")); err != nil {
		t.Fatal(err)
	}
	inbox, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(inbox.Items) != 1 || inbox.Items[0].Kind != domain.HandoverDecision {
		t.Fatalf("handover decision: %+v %v", inbox, err)
	}
	handover := inbox.Items[0]
	if _, err := f.s.AnswerDecision(f.ctx, handover.ID, domain.AnswerInput{Version: handover.Version, MemberID: worker.ID}, key("authorize both directories")); err != nil {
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
		args := fmt.Sprintf(`{"idempotency_key":%q,"name":"本次变更","content":%q,"write_grant_id":%q,"write_path":%q,"expected_hash":%q}`,
			content, content, id, name, key(before).PayloadSHA256)
		return f.tool(run, domain.MemberMCPPath, "publish_artifact", args)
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
	start := func(in domain.AttemptInput, label string) taskRun {
		t.Helper()
		attempt, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, in, key(label))
		if err != nil {
			t.Fatal(err)
		}
		run := f.next(t)
		if run.identity.AttemptID != attempt.ID || run.identity.TaskID != task.ID {
			t.Fatalf("provider ran attempt %s of task %s, want %s of %s", run.identity.AttemptID, run.identity.TaskID, attempt.ID, task.ID)
		}
		return run
	}
	source := f.next(t)
	sourcePrompt := prompt(source)
	rootRW, otherRW := "read_write:"+string(root.ID), "read_write:"+string(other.ID)
	if sourcePrompt.Worktree != nil || !slices.Contains(sourcePrompt.Permissions, rootRW) || !slices.Contains(sourcePrompt.Permissions, otherRW) {
		t.Fatalf("source attempt permissions: %s", source.request.Prompt)
	}
	toolResponse[domain.ArtifactVersion](t, write(source, root.ID, "source", "base"))
	checkFile(repo, "source")
	settle(source)
	t.Log("first provider turn wrote to the source through its authorized grant")

	tree := start(domain.AttemptInput{UseWorktree: true, BaseCommit: base}, "start in worktree")
	current, err := f.s.AgentRun(f.ctx, tree.identity.TurnID)
	if err != nil || current.Attempt == nil || current.Attempt.Worktree == nil {
		t.Fatalf("missing persisted worktree: %+v %v", current.Attempt, err)
	}
	checkout := current.Attempt.Worktree
	if checkout.State != domain.WorktreeActive || checkout.BaseCommit != base || checkout.Path == project.RootPath || tree.request.CWD != checkout.Path {
		t.Fatalf("provider directory %q disagrees with Git worktree %+v", tree.request.CWD, checkout)
	}
	checkFile(checkout.Path, "base")
	t.Log("second provider turn launched in the persisted independent worktree")
	treePrompt := prompt(tree)
	if treePrompt.Worktree == nil || treePrompt.Worktree.Path != checkout.Path || treePrompt.Worktree.WriteGrantID != root.ID {
		t.Fatalf("worktree path and effective write grant missing from provider input (native session %q, after_sequence %d): %s",
			tree.request.NativeSessionID, treePrompt.AfterSequence, tree.request.Prompt)
	}
	if tree.request.NativeSessionID != "" || treePrompt.AfterSequence != 0 || tree.request.PromptCacheKey != source.request.PromptCacheKey {
		t.Fatalf("worktree run must receive a fresh baseline with the same cache key: native session %q, after_sequence %d",
			tree.request.NativeSessionID, treePrompt.AfterSequence)
	}
	if !slices.Contains(treePrompt.Permissions, rootRW) || !slices.Contains(treePrompt.Permissions, "read_only:"+string(other.ID)) || slices.Contains(treePrompt.Permissions, otherRW) {
		t.Fatalf("worktree attempt permissions: %v", treePrompt.Permissions)
	}
	denied := response[struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}](t, write(tree, other.ID, "outside", "base"), http.StatusOK)
	var problem domain.Problem
	if !denied.Result.IsError || len(denied.Result.Content) != 1 || json.Unmarshal([]byte(denied.Result.Content[0].Text), &problem) != nil || problem.Code != domain.Forbidden {
		t.Fatalf("MCP write to another authorized root: %+v", denied)
	}
	toolResponse[domain.ArtifactVersion](t, write(tree, treePrompt.Worktree.WriteGrantID, "worktree", "base"))
	checkFile(checkout.Path, "worktree")
	checkFile(repo, "source")
	settle(tree)

	returned := start(domain.AttemptInput{}, "return to source")
	returnedPrompt := prompt(returned)
	if returned.request.CWD != source.request.CWD || returned.request.NativeSessionID != "" || returnedPrompt.AfterSequence != 0 ||
		returnedPrompt.Worktree != nil || strings.Contains(returned.request.Prompt, checkout.Path) || !slices.Contains(returnedPrompt.Permissions, otherRW) {
		t.Fatalf("return to source retained worktree context: %s", returned.request.Prompt)
	}
	toolResponse[domain.ArtifactVersion](t, write(returned, root.ID, "returned", "source"))
	checkFile(repo, "returned")
	checkFile(checkout.Path, "worktree")
	settle(returned)
}
