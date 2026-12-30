package platform_test

import (
	"context"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectActivityShowsCurrentPublicStep(t *testing.T) {
	ready := make(chan func(domain.ProviderEvent) error, 1)
	release := make(chan struct{})
	f := newDirectFixture(t, false, func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		ready <- emit
		select {
		case <-ctx.Done():
			return ""
		case <-release:
			return "已处理"
		}
	})
	defer close(release)
	c := f.directChat(t, f.documentBot(t, "检索员"), "", "检索")
	f.directSend(t, c.ID, "请核对报表")
	nextRun(t, f.p)
	emit := <-ready
	api := libraryAPI(t, f)
	observe := func(activity domain.ProviderActivity) domain.DirectActivity {
		t.Helper()
		if err := emit(domain.ProviderEvent{Activity: &activity}); err != nil {
			t.Fatal(err)
		}
		response := libraryRequest(t, api, "GET", "/api/v1/direct-chats/"+string(c.ID)+"/activity", "", "", nil)
		if strings.Contains(response.Body.String(), "私密") {
			t.Fatal("私聊进度包含了工具参数或推理信息")
		}
		return libraryResponse[domain.DirectActivity](t, response, 200)
	}
	thinking := observe(domain.ProviderActivity{Phase: domain.LiveThinking, PhaseSummary: "私密推理摘要", Text: "私密推理"})
	if thinking.Phase != domain.LiveThinking || thinking.Text != "" {
		t.Fatal("未显示思考阶段或泄露了推理正文")
	}
	tool := domain.ProviderToolActivity{Key: "私密调用编号", Kind: domain.LiveRead, State: domain.LiveToolRunning,
		LiveToolDetails: domain.LiveToolDetails{Name: "私密命令", Detail: "私密路径", Summary: "私密摘要", Error: "私密错误"}}
	reading := observe(domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &tool})
	if reading.Phase != domain.LiveWorking || reading.Tool == nil || reading.Tool.Kind != domain.LiveRead {
		t.Fatal("未显示正在读取文件")
	}
	tool.Key, tool.Kind, tool.Operation = "新步骤", domain.LiveConnector, domain.ToolSendMessage
	sending := observe(domain.ProviderActivity{Tool: &tool})
	if sending.Tool == nil || sending.Tool.Operation != domain.ToolSendMessage {
		t.Fatal("未显示正在发送消息")
	}
	tool.State = domain.LiveToolSucceeded
	if finished := observe(domain.ProviderActivity{Tool: &tool}); finished.Tool != nil {
		t.Fatal("工具执行完成后仍显示进行中")
	}
	tool.Key, tool.Kind, tool.Operation, tool.State = "未知工具", "私密类别", "私密操作", domain.LiveToolRunning
	observe(domain.ProviderActivity{Phase: "私密阶段", Tool: &tool})
	observe(domain.ProviderActivity{Delegated: true, Text: "私密的委派记录"})
	reply := observe(domain.ProviderActivity{Phase: domain.LiveResponding, Text: "处理结果"})
	if reply.Phase != domain.LiveResponding || reply.Tool != nil || reply.Text != "处理结果" {
		t.Fatal("工具步骤没有切回正常的流式回复")
	}
}
