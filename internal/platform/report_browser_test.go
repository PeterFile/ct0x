package platform_test

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestWorkReportBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_REPORT_E2E") != "1" {
		t.Skip("设置 AW_RUN_REPORT_E2E=1 运行任务报告浏览器检查")
	}
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	d := response[domain.WorkDelegation](t, f.request(http.MethodPost, f.path()+"/delegations",
		fmt.Sprintf(`{"delegate_member_id":%q,"question":"核对周末样本"}`, f.child.ID), "sample", ""), http.StatusCreated)
	child := f.next(t)
	report := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work",
		fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"周末样本已核对"}`, f.task.ID, d.ID)))
	close(child.release)

	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	evidence := os.Getenv("AW_REPORT_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "reports")
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("浏览器检查失败 %v\n%s", err, output)
	}
	reports, err := f.s.WorkReports(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(reports.Items) != 2 || reports.Items[0].Report != "两组样本已核对" || reports.Items[0].CoordinatorMemberID != f.coordinator.ID ||
		reports.Items[1].ID != report.ID || reports.Items[1].AuthorTurnID != child.identity.TurnID {
		t.Fatalf("交回记录或原报告来源不完整 %v", err)
	}
}
