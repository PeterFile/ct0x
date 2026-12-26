package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestUnboundProjectSharedWorkspace(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "项目负责人", domain.Permanent)
	delegate := f.member(t, "协作工程师", domain.Permanent)
	task, _ := delegationPromptChat(t, f, owner, "构建共享项目产出")

	dataDir, err := filepath.EvalSymlinks(f.serviceConfig.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	wantWorkDir := filepath.Join(dataDir, "projects", string(f.scope.ProjectID), "work")

	var ownerReq domain.RunRequest
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native-" + string(req.SessionID)}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if !req.SingleUse {
			<-ctx.Done()
		}
		finished := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &finished, NativeSessionID: "native-" + string(req.SessionID), Text: "完成"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	ownerReq = nextRun(t, f.p)
	if ownerReq.CWD != wantWorkDir {
		t.Fatalf("unbound project owner CWD = %q, want %q", ownerReq.CWD, wantWorkDir)
	}
	if info, err := os.Stat(wantWorkDir); err != nil || !info.IsDir() {
		t.Fatalf("managed project workspace dir not provisioned: %v", err)
	}
	var ownerPacket struct {
		WorkspaceDir string `json:"workspace_dir"`
	}
	if err := json.Unmarshal([]byte(ownerReq.Prompt), &ownerPacket); err != nil {
		t.Fatalf("unmarshal owner prompt: %v", err)
	}
	if ownerPacket.WorkspaceDir != wantWorkDir {
		t.Fatalf("owner prompt workspace_dir = %q, want %q", ownerPacket.WorkspaceDir, wantWorkDir)
	}

	var identity domain.ExecutionIdentity
	waitFor(t, func() bool {
		var authErr error
		identity, authErr = f.s.AuthenticateMember(f.ctx, ownerReq.MCPToken)
		return authErr == nil
	})
	api := libraryAPI(t, f)
	if _, err := policyMCP[domain.WorkDelegation](t, api, ownerReq.MCPToken, domain.ToolDelegateWork, domain.ToolDelegateInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "delegate-shared-work"}, TaskID: task.ID,
		DelegationInput: domain.DelegationInput{DelegateMemberID: delegate.ID, Question: "写入共享工作区文件"},
	}); err != nil {
		t.Fatal(err)
	}

	delegateReq := nextRun(t, f.p)
	if delegateReq.CWD != wantWorkDir {
		t.Fatalf("unbound project delegate CWD = %q, want %q", delegateReq.CWD, wantWorkDir)
	}
	_, body, _ := strings.Cut(delegateReq.Prompt, "\n")
	var delegatePacket struct {
		WorkspaceDir string `json:"workspace_dir"`
	}
	if err := json.Unmarshal([]byte(body), &delegatePacket); err != nil {
		t.Fatalf("unmarshal delegate prompt: %v", err)
	}
	if delegatePacket.WorkspaceDir != wantWorkDir {
		t.Fatalf("delegate prompt workspace_dir = %q, want %q", delegatePacket.WorkspaceDir, wantWorkDir)
	}

	var delegateRun domain.AgentRun
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, delegateReq.SessionID)
		if err == nil && run.AcceptedAt != nil {
			delegateRun = run
			return true
		}
		return false
	})
	if delegateRun.WorkspaceAccess == "" || delegateRun.WorkspaceAccess == "未确认" || delegateRun.WorkspaceAccess == "会话目录" {
		t.Fatalf("unbound delegate WorkspaceAccess = %q, want managed project workspace label", delegateRun.WorkspaceAccess)
	}
	ownerRun, err := f.s.AgentRun(f.ctx, identity.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if ownerRun.WorkspaceAccess == "" || ownerRun.WorkspaceAccess == "未确认" || ownerRun.WorkspaceAccess == "会话目录" {
		t.Fatalf("unbound owner WorkspaceAccess = %q, want managed project workspace label", ownerRun.WorkspaceAccess)
	}

	deliverable := filepath.Join(wantWorkDir, "deliverable.txt")
	if err := os.WriteFile(deliverable, []byte("shared-result\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.db, err = store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	f.p.run = nil
	f.s, err = platform.New(f.serviceConfig, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	f.message(t, domain.MessageInput{Content: "重启后检查文件", RecipientMemberIDs: []domain.ID{delegate.ID}}, key("after-restart"))
	afterRestart := nextRun(t, f.p)
	if afterRestart.CWD != wantWorkDir {
		t.Fatalf("after restart CWD = %q, want %q", afterRestart.CWD, wantWorkDir)
	}
	if data, err := os.ReadFile(deliverable); err != nil || string(data) != "shared-result\n" {
		t.Fatalf("shared deliverable lost across restart: %q %v", data, err)
	}
}

func TestCreateProjectRejectsDataDirAndHostCredentials(t *testing.T) {
	f := newFixture(t)
	dataDir, err := filepath.EvalSymlinks(f.serviceConfig.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	insideData := filepath.Join(dataDir, "nested-project")
	if err := os.MkdirAll(insideData, 0700); err != nil {
		t.Fatal(err)
	}
	parentOfData := filepath.Dir(dataDir)

	fakeCodex := t.TempDir()
	fakePi := t.TempDir()
	fakeClaude := t.TempDir()
	t.Setenv("CODEX_HOME", fakeCodex)
	t.Setenv("PI_CODING_AGENT_DIR", fakePi)
	t.Setenv("CLAUDE_CONFIG_DIR", fakeClaude)

	for _, tc := range []struct {
		name string
		path string
	}{
		{"equal-datadir", dataDir},
		{"inside-datadir", insideData},
		{"ancestor-of-datadir", parentOfData},
		{"codex-home", fakeCodex},
		{"pi-home", fakePi},
		{"claude-home", fakeClaude},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "非法目录-" + tc.name, RootPath: tc.path}, key("reject-"+tc.name)); err == nil {
				t.Fatalf("CreateProject accepted forbidden root %q", tc.path)
			}
		})
	}
}

func TestManagedWorkspaceRejectsHostAliasesAndParentGit(t *testing.T) {
	f := newFixture(t)
	host := filepath.Dir(f.serviceConfig.DataDir)
	if out, err := exec.Command("git", "-C", host, "init", "-q", "-b", "host-only").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(host, "host-only.txt"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.serviceConfig.DataDir, "projects", string(f.scope.ProjectID), "work")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if changes, err := f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID); err != nil || changes.IsGit || len(changes.Files) != 0 {
		t.Errorf("managed workspace inherited host changes: %+v, %v", changes, err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(host, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.WorkspaceFile(f.ctx, f.scope.ProjectID, "host-only.txt", ""); err == nil {
		t.Error("managed workspace allowed host access through a substituted directory")
	}
	if _, err := f.s.ReferenceFiles(f.ctx, f.scope, "", "host-only"); err == nil {
		t.Error("managed workspace listed host files as project references")
	}
}

func TestManagedConfigWorkspaceRecordsFileChanges(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	f := newFixture(t)
	cfg := f.serviceConfig
	cfg.DataDir = filepath.Join(home, ".config", "agent-workspace")
	f.s, err = platform.New(cfg, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer f.s.Close()
	member := f.member(t, "开发", domain.Permanent)
	f.p.run = func(_ context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "private-project"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if err := os.WriteFile(filepath.Join(req.CWD, "game.html"), []byte("game"), 0600); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		done := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: "完成", AcceptedAt: &at, FinishedAt: &done, NativeSessionID: "private-project", Process: process}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "请实现游戏", RecipientMemberIDs: []domain.ID{member.ID}}, key("managed-changes"))
	req := nextRun(t, f.p)
	if req.CWD != filepath.Join(cfg.DataDir, "projects", string(f.scope.ProjectID), "work") {
		t.Fatalf("unexpected managed workspace %q", req.CWD)
	}
	var changes domain.WorkspaceChanges
	waitFor(t, func() bool {
		changes, err = f.s.WorkspaceChanges(f.ctx, f.scope.ProjectID)
		return err == nil && changes.TurnID != "" && !changes.Live
	})
	if len(changes.Files) != 1 || changes.Files[0].Path != "game.html" {
		t.Fatalf("managed workspace changes missing: %+v", changes)
	}
}
