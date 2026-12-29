package platform_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectChatBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_CHAT_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_CHAT_E2E=1 验证同一 Bot 的两段私聊")
	}
	const global = "共用偏好是用简体中文作答。"
	const first = "核对海棠表格的日期列"
	const second = "只讨论云杉书单"
	const followup = "继续核对海棠表格"
	otherStarted := make(chan struct{})
	var mu sync.Mutex
	seen := map[string]domain.RunRequest{}
	f := newDirectFixture(t, false, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		var input struct {
			Messages    []struct{ Content string }
			Attachments []struct{ Name, Path string }
		}
		if err := json.Unmarshal([]byte(req.Prompt), &input); err != nil || len(input.Messages) == 0 || !strings.Contains(req.Prompt, global) {
			t.Errorf("未收到私聊消息和允许共享的记忆，错误 %v", err)
			return "消息缺失"
		}
		text := input.Messages[len(input.Messages)-1].Content
		mu.Lock()
		if _, duplicate := seen[text]; duplicate {
			mu.Unlock()
			t.Error("私聊消息重复执行")
			return "重复执行"
		}
		seen[text] = req
		mu.Unlock()
		switch {
		case strings.Contains(text, first):
			if strings.Contains(req.Prompt, "云杉") || len(input.Attachments) != 1 || input.Attachments[0].Name != "海棠.csv" || !filepath.IsLocal(input.Attachments[0].Path) {
				t.Error("第一段私聊读取了其他会话或缺少附件")
				return "错误的附件"
			}
			data, err := os.ReadFile(filepath.Join(req.CWD, input.Attachments[0].Path))
			if err != nil || string(data) != "日期,金额\n12月,16" {
				t.Errorf("执行目录没有本条消息的附件原文，错误 %v", err)
				return "无法读取附件"
			}
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveResponding, Text: "正在逐行核对海棠表格"}}); err != nil {
				t.Error(err)
				return "无法接收流式正文"
			}
			select {
			case <-otherStarted:
			case <-ctx.Done():
				return ""
			}
			return "海棠表格有日期和金额两列。"
		case text == second:
			if strings.Contains(req.Prompt, "海棠") || len(input.Attachments) != 0 {
				t.Error("第二段私聊泄露了第一段内容或附件")
			}
			close(otherStarted)
			return "云杉书单已按作者排序。"
		case text == followup:
			if strings.Contains(req.Prompt, "云杉") || !strings.Contains(req.Prompt, first) || !strings.Contains(req.Prompt, "海棠表格有日期和金额两列。") {
				t.Error("复读历史未限定在第一段私聊")
			}
			return "继续核对时保留原表头。"
		default:
			t.Error("执行了本地草稿或意外输入")
			return "输入不符"
		}
	})
	id := f.documentBot(t, "林星")
	f.writeMemoryFile(t, f.readDocument(t, id, domain.MemoryDocument), global)
	f.directChat(t, id, "", "周报核对")
	f.directChat(t, id, "", "阅读计划")
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-chat")
	projects, err := f.s.Projects(f.ctx, domain.PageQuery{})
	if err != nil || len(projects.Items) != 0 {
		t.Fatalf("无项目私聊创建了项目，项目数 %d，错误 %v", len(projects.Items), err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 {
		t.Fatalf("期望两段私聊共三轮，实际 %d", len(seen))
	}
	b := seen[second]
	for text, a := range seen {
		if text != second && (a.CWD == "" || a.CWD == b.CWD || a.SessionID == b.SessionID || a.PromptCacheKey == b.PromptCacheKey || a.NativeSessionID != "" || a.MCPToken != "" || b.MCPToken != "") {
			t.Error("私聊共享执行目录、会话、缓存键或越权使用成员工具")
		}
	}
}

func TestDirectProjectChatBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_CHAT_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_CHAT_E2E=1 验证私聊项目记忆")
	}
	root := t.TempDir()
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if !strings.Contains(req.Prompt, "报表按自然月汇总") || !strings.Contains(req.Prompt, "日期格式用中文") || strings.Contains(req.Prompt, "频道会议清单") ||
			req.CWD == root || req.Boundary == nil || len(req.Boundary.WritableRoots) != 0 || req.MCPToken != "" {
			t.Error("绑定项目后私聊资料范围或执行权限不符")
			return "私聊资料范围错误"
		}
		return "按自然月汇总，日期用中文。"
	})
	bot := f.documentBot(t, "林星")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "月报项目", RootPath: root}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "会议资料"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	memory := f.readBotMemory(t, bot)
	for _, item := range []domain.MemoryAction{
		{Action: "save", Content: "日期格式用中文"},
		{Action: "save", Content: "报表按自然月汇总", ProjectID: project.ID},
		{Action: "save", Content: "频道会议清单", ProjectID: project.ID, ChannelID: ch.ID},
	} {
		memory = f.applyBotMemory(t, memory, item, item.Content)
	}
	f.directChat(t, bot, project.ID, "十二月数据")
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-project-chat")
	if current := f.readBotMemory(t, bot); current.Revision != memory.Revision {
		t.Error("私聊意外修改了共享记忆")
	}
}

func TestDirectReconcileBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_CHAT_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_CHAT_E2E=1 验证私聊未确认结果的核对")
	}
	f := newDirectFixture(t, true, nil)
	driver := f.executor.(*directTestDriver)
	driver.finish = func(req domain.RunRequest, r *domain.ExecutionReceipt) error {
		if strings.Contains(req.Prompt, "待核对的请求") {
			r.State, r.Reason = domain.RunUnknown, "private-receipt-"+req.ClaimToken
		}
		return nil
	}
	bot := f.documentBot(t, "林星")
	chat := f.directChat(t, bot, "", "周报排版")
	m := f.directSend(t, chat.ID, "待核对的请求")
	old := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunUnknown)
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-reconcile")
	f.directNotice(t, chat.ID, m.ID, m.Content)
	next := nextRun(t, f.p)
	if next.SessionID == old.SessionID || next.NativeSessionID != "" || !strings.Contains(next.Prompt, "试试新格式") || strings.Contains(next.Prompt, "待核对的请求") || len(f.p.runs) != 0 {
		t.Fatal("私聊核对后重放旧请求或复用未确认会话")
	}
	f.directState(t, chat.ID, domain.RunSucceeded)
}

func TestDirectRetiredProjectBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_CHAT_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_CHAT_E2E=1 验证项目删除后私聊只读")
	}
	root := t.TempDir()
	target := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(target, []byte("保留原文件"), 0600); err != nil {
		t.Fatal(err)
	}
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if strings.Contains(req.Prompt, "只用公开资料") {
			if strings.Contains(req.Prompt, "海棠") || strings.Contains(req.Prompt, "内部里程碑") {
				t.Error("删除关联项目后，另一段私聊获得了项目内容")
			}
			return "只查公开资料。"
		}
		if !strings.Contains(req.Prompt, "内部里程碑") {
			t.Error("未获得原项目适用的资料")
		}
		return "表格的日期列已经核对。"
	})
	bot := f.documentBot(t, "林星")
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "临时月报", RootPath: root, CreateDefaultChannel: true}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	memory := f.readBotMemory(t, bot)
	f.applyBotMemory(t, memory, domain.MemoryAction{Action: "save", Content: "内部里程碑", ProjectID: p.ID}, "milestone")
	a := f.directChat(t, bot, p.ID, "月报核对")
	f.directChat(t, bot, "", "未关联笔记")
	file, err := f.s.UploadDirectAttachment(f.ctx, a.ID, "海棠.csv", strings.NewReader("日期,金额"), "retired-file")
	if err != nil {
		t.Fatal(err)
	}
	content := "核对海棠表格\n[海棠.csv](/api/v1/direct-chats/" + string(a.ID) + "/attachments/" + string(file.ID) + "/content)"
	_, err = f.s.SendDirectMessage(f.ctx, a.ID, domain.DirectMessageInput{Content: content, AttachmentIDs: []domain.ID{file.ID}}, key("retired-msg"))
	if err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	f.directState(t, a.ID, domain.RunSucceeded)
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-retired-project")
	later := nextRun(t, f.p)
	if len(f.p.runs) != 0 || !strings.Contains(later.Prompt, "只用公开资料") {
		t.Fatal("只读私聊重新启动了执行")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "保留原文件" {
		t.Fatal("项目原文件被改写")
	}
	if _, err := f.s.DirectAttachmentContent(f.ctx, a.ID, file.ID); err == nil {
		t.Fatal("删除后旧附件仍然可读")
	}
}
