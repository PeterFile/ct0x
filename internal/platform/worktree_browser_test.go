package platform_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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
