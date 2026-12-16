package platform_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestExperienceReportBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_EXPERIENCE_E2E") != "1" {
		t.Skip("set AW_RUN_EXPERIENCE_E2E=1 to run the local Chromium flow")
	}
	c := collaborationSetup(t, false)
	owner := c.next(t)
	defer close(owner.release)
	report := response[domain.WorkReport](t, c.request("POST", c.path()+"/handbacks", `{"report":"导出保留初版列顺序"}`, "report", ""), 201)
	coordinator := c.next(t)
	defer close(coordinator.release)
	source := func(content string, reply, subarea domain.ID) domain.Message {
		return c.message(t, domain.MessageInput{
			Content: content, ReplyToMessageID: reply, SubareaID: subarea, RecipientMemberIDs: []domain.ID{c.coordinator.ID},
		}, key(content)).Message
	}
	source("主频道讨论新版导出。", "", "")
	origin := source("CSV-725 导出旧格式。", "", c.task.ID)
	confirmation := source("确认适用旧导出器。", origin.ID, c.task.ID)
	retirement := source("决定停用旧格式。", origin.ID, c.task.ID)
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
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, c.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	evidence := os.Getenv("AW_EXPERIENCE_E2E_EVIDENCE")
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
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "experience")
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("项目经验浏览器测试失败 %v\n%s", err, output)
	}
	page, err := c.s.Experiences(c.ctx, c.scope, "旧版导出顺序", domain.PageQuery{})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("经验列表读取失败 %v，返回 %d 项", err, len(page.Items))
	}
	item := page.Items[0]
	if item.OriginalMessageID != origin.ID || item.ConfirmationMessageID != confirmation.ID || item.ReportID != report.ID ||
		item.TaskID != c.task.ID || item.Retirement == nil || item.Retirement.RetirementMessageID != retirement.ID || item.Retirement.ReplacementVersion != "v2" {
		t.Fatalf("经验来源与界面选择不符 %+v", item)
	}
	collected, err := c.s.Experiences(c.ctx, c.scope, "频道原话", domain.PageQuery{})
	if err != nil || len(collected.Items) != 2 {
		t.Fatalf("勾选收录应只保存两条原话，实际 %d 条，错误 %v", len(collected.Items), err)
	}
	expected := map[domain.ID]string{origin.ID: origin.Content, confirmation.ID: confirmation.Content}
	for _, item := range collected.Items {
		if expected[item.OriginalMessageID] != item.Decision || item.ConfirmedAt.IsZero() {
			t.Fatal("收录条目没有保留完整原话和来源")
		}
		delete(expected, item.OriginalMessageID)
	}
}
