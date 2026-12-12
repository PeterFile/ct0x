package platform_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/webassets"
)

func verifyWorktreeBrowser(t *testing.T, service *platform.Service, project, channel, title, branch, mode string) {
	t.Helper()
	if os.Getenv("AW_RUN_WORKTREE_E2E") != "1" {
		return
	}
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, service, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	evidence := os.Getenv("AW_WORKTREE_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	evidence, err = filepath.Abs(evidence)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../web/e2e/worktree.sh")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", script, "http://"+listener.Addr().String(), project, channel, title, branch, evidence, mode)
	command.Dir = evidence
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("浏览器验收失败：%v\n%s", err, output)
	}
	t.Logf("浏览器审阅与合回通过，证据目录 %s", evidence)
}

func TestProjectWorkspaceBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_WORKTREE_E2E") != "1" {
		t.Skip("set AW_RUN_WORKTREE_E2E=1 to run the project workspace browser flow")
	}
	parent, err := os.MkdirTemp("/tmp", "aw-workspace-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(parent) })
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(parent, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(parent, "outside.txt")
	for path, body := range map[string]string{filepath.Join(project, "sample.txt"): investigationSample, sentinel: "untouched"} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f := newFixture(t)
	if _, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "项目成员", Role: "分析", ProviderID: "test"}, key("browser profile")); err != nil {
		t.Fatal(err)
	}
	f.p.run = func(ctx context.Context, req domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunFailed, Process: process, AcceptedAt: &at}
		if err := events(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		if err := performWorkspaceOperation(ctx, f, req); err != nil {
			t.Errorf("工作区操作失败：%v", err)
			return receipt, err
		}
		receipt.State = domain.RunSucceeded
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String(), DataDir: f.serviceConfig.DataDir}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", server.Handler)
	mux.HandleFunc("GET /__fixture/project", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(project)) })
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	scripts, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	evidence := os.Getenv("AW_WORKTREE_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(scripts, "live-chat.sh"), "http://"+listener.Addr().String(), scripts, "project-workspace")
	cmd.Dir = filepath.Join(evidence, "project")
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("工作区浏览器验收失败：%v\n%s", err, output)
	}
	for path, want := range map[string]string{sentinel: "untouched", filepath.Join(project, "sample.txt"): investigationSample, filepath.Join(project, "checked.txt"): "核对通过"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("%s 内容不符：%v", filepath.Base(path), err)
		}
	}
}

func performWorkspaceOperation(ctx context.Context, f fixture, req domain.RunRequest) error {
	identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
	if err != nil {
		return err
	}
	call := func(name domain.ToolName, in any) (any, error) {
		return f.s.CallMemberTool(ctx, identity, domain.MemberCall{Name: name, Input: in, PayloadSHA256: key(string(name)).PayloadSHA256})
	}
	if identity.TaskID == "" {
		run, err := f.s.AgentRun(ctx, identity.TurnID)
		if err != nil {
			return err
		}
		if run.Trigger == nil {
			return errors.New("缺少触发消息")
		}
		need := domain.ReadOnlyInvestigation
		if run.Trigger.Content == "请修改项目样本并测试" {
			need = domain.WorkspaceWrite
		}
		result, err := call(domain.ToolCreateTask, domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "request"}, SourceMessageID: run.Trigger.ID, Title: run.Trigger.Content, WorkspaceNeed: need})
		if err != nil {
			return err
		}
		if result.(domain.MessageResult).Decision == nil {
			return errors.New("未经确认便获准访问陌生项目")
		}
		return nil
	}
	task, err := f.s.Task(ctx, identity.Scope, identity.TaskID)
	if err != nil {
		return err
	}
	if task.Mandate == nil || len(task.Mandate.GrantIDs) != 1 {
		return errors.New("缺少本任务的项目权限")
	}
	grant := task.Mandate.GrantIDs[0]
	read, err := call(domain.ToolReadArtifact, domain.ToolReadArtifactInput{ReadGrantID: grant, Path: "sample.txt"})
	if err != nil {
		return err
	}
	if data := read.(domain.ToolReadArtifactResult); data.Text == nil || *data.Text != investigationSample {
		return errors.New("样本内容不符")
	}
	publish := func(path string) error {
		body := "核对通过"
		_, err := call(domain.ToolPublishArtifact, domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "publish-" + filepath.Base(path)}, PublishInput: domain.PublishInput{Name: "核对结果", Content: &body, WritePath: path, WriteGrantID: grant}})
		return err
	}
	if publish("../outside.txt") == nil {
		return errors.New("项目外写入未被拒绝")
	}
	err = publish("checked.txt")
	summary := "已核对项目样本"
	if task.WorkspaceWrite {
		if err != nil {
			return err
		}
		summary = "已写入验证文件"
	} else if !errors.Is(err, domain.Forbidden) {
		return errors.New("只读任务的写入未被拒绝")
	}
	_, err = call(domain.ToolSubmitResult, domain.ToolSubmitInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "submit"}, Summary: summary})
	return err
}
