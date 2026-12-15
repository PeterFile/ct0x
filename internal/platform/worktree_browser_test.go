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
	const sample = "样本文案"
	sentinel := filepath.Join(parent, "outside.txt")
	for path, body := range map[string]string{filepath.Join(project, "sample.txt"): sample, sentinel: "untouched"} {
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
		summary, err := performWorkspaceOperation(ctx, f, req, project, sample)
		if err != nil {
			t.Errorf("工作区操作失败：%v", err)
			return receipt, err
		}
		finished := time.Now().UTC()
		receipt.State, receipt.Text, receipt.FinishedAt = domain.RunSucceeded, summary, &finished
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
	for path, want := range map[string]string{sentinel: "untouched", filepath.Join(project, "sample.txt"): sample, filepath.Join(project, "checked.txt"): "核对通过"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("%s 内容不符：%v", filepath.Base(path), err)
		}
	}
}

func performWorkspaceOperation(ctx context.Context, f fixture, req domain.RunRequest, project, sample string) (string, error) {
	if req.CWD != project {
		return "", errors.New("主频道没有在用户选定的项目运行")
	}
	identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
	if err != nil {
		return "", err
	}
	run, err := f.s.AgentRun(ctx, identity.TurnID)
	if err != nil {
		return "", err
	}
	if run.Trigger == nil || identity.TaskID != "" {
		return "", errors.New("主频道操作缺少原话或意外启动任务")
	}
	data, err := os.ReadFile(filepath.Join(req.CWD, "sample.txt"))
	if err != nil || string(data) != sample {
		return "", errors.New("样本内容不符")
	}
	switch run.Trigger.Content {
	case "请只读调查项目中的样本":
		return "已核对项目样本", nil
	case "请修改项目样本并测试":
		return "已写入验证文件", os.WriteFile(filepath.Join(req.CWD, "checked.txt"), []byte("核对通过"), 0600)
	default:
		return "", errors.New("收到非预期的额外请求")
	}
}
