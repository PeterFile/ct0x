package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const historyBranchPreview = "[![账单预览](/private/thumbnail.png)](/private/original.png)"

func historyBranchStreams(t *testing.T, f fixture) ([]domain.Message, []domain.Message) {
	t.Helper()
	owner := f.member(t, "吴桐", domain.Permanent)
	task := func(title string) domain.ID {
		t.Helper()
		created, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: title}, key(title))
		if err != nil {
			t.Fatal(err)
		}
		return created.ID
	}
	const title = "复核春季账单的日期和金额"
	area, other := task(title), task("核对其他季度")
	prior, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(prior.Items) != 1 || prior.Items[0].SourceKind != domain.SourcePlatform {
		t.Fatal("缺少建频道时的管理员通知", err)
	}
	main := []domain.Message{
		{Content: "频道初版先看总额"},
		{Content: "已安排任务：" + title, TaskID: area, SubareaEntry: true, SenderID: domain.Platform, SourceKind: domain.SourcePlatform},
	}
	sub := []domain.Message{
		{Content: "子区先看开票日", SubareaID: area, TaskID: area},
		{Content: "子区选中付款日", SubareaID: area, TaskID: area, SenderID: owner.ID, SourceKind: domain.SourceMember},
	}
	for i := 1; i <= 104; i++ {
		main = append(main, domain.Message{Content: fmt.Sprintf("第%03d笔对账记录", i)})
	}
	main = append(main, domain.Message{Content: "第105笔对账记录 `handlers[0](42)` 和 `handlers?.[0](/ok/.test(s))`\n\n```js\nconst line = rows[1](record)\nconst hit = 处理器[0](/ok/.test(s))\n```\n\n" + historyBranchPreview}, domain.Message{Content: "频道选中季度汇总"})
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		var err error
		insert := func(m domain.Message) domain.Message {
			if err != nil {
				return domain.Message{}
			}
			if m.SenderID == "" {
				m.SenderID, m.SourceKind = domain.LocalUser, domain.SourceUser
			}
			m.ID, m.Scope, m.CreatedAt = domain.ID(key(m.Content).PayloadSHA256[:32]), f.scope, time.Now().UTC()
			m, err = tx.InsertMessage(m)
			return m
		}
		main[0] = insert(main[0])
		insert(domain.Message{Content: "后台预算更新", Background: true})
		main[1] = insert(main[1])
		sub[0].ReplyToMessageID, sub[0].QuoteExcerpt, sub[0].QuotedSourceKind = main[0].ID, main[0].Content, main[0].SourceKind
		sub[0] = insert(sub[0])
		insert(domain.Message{Content: "其他子区的折扣", SubareaID: other, TaskID: other})
		sub[1].ReplyToMessageID, sub[1].QuoteExcerpt, sub[1].QuotedSourceKind = sub[0].ID, sub[0].Content, sub[0].SourceKind
		sub[1] = insert(sub[1])
		insert(domain.Message{Content: "子区后补汇率", SubareaID: area, TaskID: area})
		for i := 2; i < len(main); i++ {
			main[i] = insert(main[i])
		}
		insert(domain.Message{Content: "频道改用月报"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return append(prior.Items, main...), sub
}

func TestHistoryBranchBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_HISTORY_BRANCH_E2E") != "1" {
		t.Skip("设置 AW_RUN_HISTORY_BRANCH_E2E=1 验证历史分支与项目删除后的只读会话")
	}
	release := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-ctx.Done():
			return ""
		case <-release:
		}
		var packet struct{ Messages []domain.Message }
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.Messages) == 0 {
			t.Error("受控驱动缺少当前私聊消息")
			return ""
		}
		text := packet.Messages[len(packet.Messages)-1].Content
		switch {
		case strings.HasPrefix(text, "核对原表"):
			return "首问迟到的汇总"
		case text == "私聊选中第二列":
			return "第二问的答复"
		case text == "另一私聊的税率":
			return "独立税率已记录"
		}
		return "已完成" + text
	})
	f.executor.(*directTestDriver).status.Models = []domain.ProviderModel{{ID: "review", ThinkingLevels: []string{"low", "high"}}}
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "临时春季账本", RootPath: t.TempDir()}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope.ProjectID = project.ID
	f.scope = runtimeFixtureChannel(t, f, "春季对账")
	main, sub := historyBranchStreams(t, f)
	bot := f.documentBot(t, "林星")
	other := f.documentBot(t, "周舟")
	f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", ProjectID: project.ID, Content: "项目只用人民币核算"}, "memory")
	origin := f.directChat(t, bot, project.ID, "春季原表")
	peer := f.directChat(t, bot, "", "独立税率")
	file, err := f.s.UploadDirectAttachment(f.ctx, origin.ID, "原表.csv", strings.NewReader("原表私有数据"), "original-file")
	if err != nil {
		t.Fatal(err)
	}
	content := "核对原表第一列\n[原表.csv](/api/v1/direct-chats/" + string(origin.ID) + "/attachments/" + string(file.ID) + "/content)"
	first, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{Content: content, AttachmentIDs: []domain.ID{file.ID}}, key("first"))
	if err != nil {
		t.Fatal(err)
	}
	original := nextRun(t, f.p)
	second, err := f.s.SendDirectMessage(f.ctx, origin.ID, domain.DirectMessageInput{Content: "私聊选中第二列", ReplyToMessageID: first.Message.ID}, key("second"))
	if err != nil {
		t.Fatal(err)
	}
	f.directSend(t, peer.ID, "另一私聊的税率")
	nextRun(t, f.p)
	prompt, decision := directPromptForTest(t, f, origin.ID, original, domain.NativeQuestion{Key: "old-operation", Text: "echo private-ledger", Permission: true})
	answer := domain.AnswerInput{Version: decision.Version, DirectSource: sourceForDirect(decision), Permission: domain.DenyOnce}
	if _, err := f.s.AnswerDecision(f.ctx, decision.ID, answer, key("deny-once")); err != nil {
		t.Fatal(err)
	}
	awaitNative(t, prompt)
	if got, err := prompt.Claim(f.ctx); err != nil || got.Permission != domain.DenyOnce {
		t.Fatal("原私聊没有拒绝单次操作", err)
	}
	for _, state := range []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed} {
		if err := prompt.Record(f.ctx, state); err != nil {
			t.Fatal(err)
		}
	}
	prompt.Close()
	close(release)
	nextRun(t, f.p)
	f.directState(t, origin.ID, domain.RunSucceeded)
	f.directState(t, peer.ID, domain.RunSucceeded)
	source, err := f.s.DirectHistory(f.ctx, origin.ID, domain.HistoryQuery{})
	if err != nil || len(source.Items) != 6 || source.Items[3].ID != decision.SourceMessageID || source.Items[4].ID != second.Message.ID || source.Items[1].Content != "首问迟到的汇总" {
		t.Fatal("原私聊没有按两次发问、单次操作和迟到答复的顺序保存", err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_HISTORY_BRANCH_EVIDENCE"), "history-branch")

	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 8 {
		t.Fatalf("应保留两段私聊和六个分支，实际 %d，错误 %v", len(chats.Items), err)
	}
	byTitle := map[string]domain.DirectChat{}
	for _, chat := range chats.Items {
		byTitle[chat.Title] = chat
		if chat.ID == peer.ID {
			if chat.ReadOnly {
				t.Fatal("没有关联项目的私聊变为只读")
			}
			continue
		}
		if !chat.ReadOnly || chat.ProjectID != "" || chat.ProjectName != project.Name {
			t.Fatalf("%s 未保留为原项目的只读历史", chat.Title)
		}
		if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "删除后禁止发送"}, key("retired-send")); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("%s 删除后仍可发送 %v", chat.Title, err)
		}
		input := domain.BranchInput{Source: domain.BranchSource{DirectChatID: chat.ID, MessageID: chat.LastMessageID}, BotID: bot}
		if _, err := f.s.CreateBranch(f.ctx, input, key("retired-branch-"+chat.Title)); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("%s 删除后仍可创建分支 %v", chat.Title, err)
		}
	}
	if _, err := f.s.AnswerDecision(f.ctx, decision.ID, answer, key("deny-once")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("删除后仍可重放旧命令的答复", err)
	}
	if _, err := f.s.DirectAttachmentContent(f.ctx, origin.ID, file.ID); !errors.Is(err, domain.Forbidden) {
		t.Fatal("删除后仍可读取原附件", err)
	}
	current, err := f.s.Bot(f.ctx, bot)
	if err != nil || current.Model != "" || current.ThinkingLevel != "" {
		t.Fatal("分支模型设置改变了原 Bot", err)
	}

	runs := []domain.RunRequest{original}
	verify := func(title string, selected domain.ID, prefix []domain.Message) []domain.Message {
		t.Helper()
		chat := byTitle[title]
		if chat.BotID != selected || chat.Branch == nil || chat.Branch.MessageCount != len(prefix) {
			t.Fatalf("%s 的 Bot、来源或继承条数错误", title)
		}
		anchor := prefix[len(prefix)-1]
		want := domain.BranchSource{DirectChatID: anchor.DirectChatID, MessageID: anchor.ID}
		if want.DirectChatID == "" {
			want.ProjectID, want.ChannelID, want.SubareaID = anchor.ProjectID, anchor.ChannelID, anchor.SubareaID
		}
		if chat.Branch.Source != want {
			t.Fatalf("%s 保存了错误的分支来源", title)
		}
		history, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 200}})
		if err != nil || len(history.Items) != len(prefix)+2 || history.NextCursor != "" {
			t.Fatalf("%s 有 %d 条消息，预期 %d 条和一轮新问答，错误 %v", title, len(history.Items), len(prefix), err)
		}
		slices.Reverse(history.Items)
		copies := history.Items[:len(prefix)]
		if chat.Branch.AnchorMessageID != copies[len(copies)-1].ID || history.Items[len(prefix)].Content != "继续"+title ||
			history.Items[len(prefix)+1].Content != "已完成继续"+title {
			t.Fatalf("%s 未从继承截止点开始单独的一轮问答", title)
		}
		questions, err := f.s.DirectDecisions(f.ctx, chat.ID, domain.PageQuery{})
		if err != nil || len(questions.Items) != 0 {
			t.Fatalf("%s 继承了原始命令或待答 %v", title, err)
		}
		run := nextRun(t, f.p)
		for _, prior := range runs {
			if run.SessionID == prior.SessionID || run.PromptCacheKey == prior.PromptCacheKey || run.CWD == prior.CWD || run.ClaimToken == prior.ClaimToken {
				t.Fatalf("%s 复用了其他会话的执行身份、缓存或目录", title)
			}
		}
		runs = append(runs, run)
		if run.NativeSessionID != "" || run.MCPToken != "" || run.Boundary == nil || len(run.Boundary.WritableRoots) != 0 ||
			strings.Contains(run.Prompt, "项目只用人民币核算") != (selected == bot) {
			t.Fatalf("%s 沿用旧会话、越权使用工具或没有按当前 Bot 加载记忆", title)
		}
		if title == "私聊复核" && (run.ProviderID != "test" || run.Model != "review" || run.ThinkingLevel != "high") {
			t.Fatal("同一 Bot 没有使用分支选择的模型和推理级别")
		}
		checkHistoryBranchInput(t, chat, prefix, copies, run)
		return copies
	}
	slices.Reverse(source.Items)
	verify("频道复核", bot, main)
	verify("入口复核", other, main[:3])
	verify("子区复核", bot, sub)
	parent := verify("私聊复核", bot, source.Items[:2])
	verify("再次复核", other, parent[:1])
	verify("原题复核", bot, source.Items[:3])
	f.directSend(t, peer.ID, "重新核对独立税率")
	later := nextRun(t, f.p)
	f.directState(t, peer.ID, domain.RunSucceeded)
	if len(f.p.runs) != 0 || !strings.Contains(later.Prompt, "重新核对独立税率") || strings.Contains(later.Prompt, "项目只用人民币核算") || strings.Contains(later.Prompt, "原表.csv") {
		t.Fatal("删除后重启了旧会话，或泄露了原项目的记忆或文件")
	}
}

func checkHistoryBranchInput(t *testing.T, chat domain.DirectChat, prefix, copies []domain.Message, run domain.RunRequest) {
	t.Helper()
	var input struct {
		Inherited   []domain.Message `json:"inherited_messages"`
		Messages    []domain.Message
		Attachments []json.RawMessage
	}
	if err := json.Unmarshal([]byte(run.Prompt), &input); err != nil || len(input.Inherited) != len(copies) || len(input.Attachments) != 0 ||
		len(input.Messages) != 1 || input.Messages[0].Content != "继续"+chat.Title || input.Messages[0].DirectChatID != chat.ID {
		t.Fatalf("%s 首轮没有分开交付继承资料与新输入，或携带旧文件 %v", chat.Title, err)
	}
	for _, marker := range []string{"后台预算更新", "其他子区的折扣", "子区后补汇率", "频道改用月报", "首问迟到的汇总", "第二问的答复", "另一私聊的税率", "private-ledger", "拒绝本次", "原表私有数据", "/attachments/", "thumbnail.png", "original.png"} {
		if strings.Contains(run.Prompt, marker) {
			t.Fatalf("%s 首轮出现不属于选点的资料 %s", chat.Title, marker)
		}
	}
	ids := map[domain.ID]domain.ID{}
	for i, src := range prefix {
		m, sent := copies[i], input.Inherited[i]
		if m.ID == src.ID || m.InheritedAuthor == "" || m.DirectChatID != chat.ID || !m.CreatedAt.Equal(src.CreatedAt) ||
			m.ReplyToMessageID != ids[src.ReplyToMessageID] || m.ReplyToMessageID == "" && m.QuoteExcerpt != "" ||
			m.TaskID != "" || m.SubareaID != "" || m.SubareaEntry || len(m.References) != 0 {
			t.Fatalf("%s 第 %d 条的作者、时间、引用或任务范围错误", chat.Title, i+1)
		}
		ids[src.ID] = m.ID
		if strings.Contains(src.Content, "/attachments/") {
			if !strings.Contains(m.Content, "核对原表第一列") || !strings.Contains(m.Content, "原表.csv") || strings.Contains(m.Content, "/api/") {
				t.Fatal("继承附件未保留正文和显示名，或包含旧下载地址")
			}
		} else if m.Content != strings.ReplaceAll(src.Content, historyBranchPreview, "账单预览") {
			t.Fatalf("%s 第 %d 条内容或顺序不一致", chat.Title, i+1)
		}
		if sent.ID != m.ID || sent.Content != m.Content || sent.InheritedAuthor != m.InheritedAuthor || sent.ReplyToMessageID != m.ReplyToMessageID || sent.DirectChatID != chat.ID {
			t.Fatalf("%s 第 %d 条与驱动收到的继承内容不符", chat.Title, i+1)
		}
	}
}
