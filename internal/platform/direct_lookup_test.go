package platform_test

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectLookupDoesNotStartTurn(t *testing.T) {
	f, chat := teamFixture(t, "不应执行")
	f.documentBot(t, "小圆")
	out, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "我能找到小圆吗", LocalInput: true}, key("lookup"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{AfterSequence: out.Message.Sequence})
	if err != nil || len(page.Items) != 1 || page.Items[0].SourceKind != domain.SourcePlatform {
		t.Fatalf("查询应同步产生一条平台消息，得到 %d 条，错误 %v", len(page.Items), err)
	}
	activity, err := f.s.DirectActivity(f.ctx, chat.ID)
	if err != nil || activity.TurnID != "" || len(out.Deliveries) != 0 || f.executor.(*directTestDriver).pid.Load() != 0 {
		t.Fatalf("查询触发执行或投递，状态 %s，错误 %v", activity.State, err)
	}
}

const lookupPrivateRole = "不公开的内部任务"

func saveLookupBot(t *testing.T, f fixture, id domain.ID, name, role, request string) domain.ID {
	t.Helper()
	bot, err := f.s.SaveBot(f.ctx, id, domain.BotInput{Name: name, Role: lookupPrivateRole, ProviderID: "test", PublicRole: &role}, key(request))
	if err != nil {
		t.Fatal(err)
	}
	return bot.ID
}

func askLookup(t *testing.T, f fixture, chat domain.ID, text, name string) domain.DirectLookup {
	t.Helper()
	out, err := f.s.SendDirectMessage(f.ctx, chat, domain.DirectMessageInput{Content: text, LocalInput: true}, key(text))
	if err != nil || out.Message.Content != text || !out.Message.HasBotLookup || out.Message.SenderID != domain.LocalUser ||
		out.Message.SourceKind != domain.SourceUser || len(out.Deliveries) != 0 || len(out.DeliveryOutcomes) != 0 {
		t.Fatalf("只读查询丢失输入身份或产生投递 %v", err)
	}
	page, err := f.s.DirectHistory(f.ctx, chat, domain.HistoryQuery{AfterSequence: out.Message.Sequence})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("需同步得到一项查询回复，实际 %d，错误 %v", len(page.Items), err)
	}
	message := page.Items[0]
	if !message.HasBotLookup || message.SourceKind != domain.SourcePlatform || message.SenderID != domain.Platform ||
		message.DirectChatID != chat || message.HasTeamPlan || message.ReplySteps != nil ||
		strings.Count(message.Content, lookupPrivateRole) != strings.Count(text, lookupPrivateRole) {
		t.Fatal("不是独立的平台查询结果")
	}
	if _, err := f.s.DirectLookup(f.ctx, chat, out.Message.ID); !errors.Is(err, domain.NotFound) {
		t.Fatal("普通用户消息被当作查询凭据", err)
	}
	result, err := f.s.DirectLookup(f.ctx, chat, message.ID)
	if err != nil || result.ChatID != chat || result.MessageID != message.ID ||
		strings.Contains(result.PublicRole, lookupPrivateRole) || result.PublicRole != "" && strings.Contains(message.Content, result.PublicRole) {
		t.Fatal("查询范围有误或公开职责进入了历史正文", err)
	}
	var expected string
	switch result.State {
	case domain.LookupFound:
		expected = "查询时在当前工作区找到了「" + name + "」。"
	case domain.LookupMissing:
		expected = "查询时在当前工作区没有找到「" + name + "」。"
	case domain.LookupAmbiguous:
		expected = "有多位 Bot 的名称与「" + name + "」仅大小写不同，请按完整名称和大小写重新查询。"
	default:
		t.Fatalf("查询返回了意外的状态 %q", result.State)
	}
	if result.Name != name || message.Content != expected {
		t.Fatal("查询没有按本次提问给出确切结果，或附带了其他内容")
	}
	return result
}

func assertLookupIdle(t *testing.T, f fixture) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var turns, charges int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM direct_turns),(SELECT count(*) FROM budget_charges)`).Scan(&turns, &charges); err != nil {
		t.Fatal(err)
	}
	if turns != 0 || charges != 0 || f.executor.(*directTestDriver).pid.Load() != 0 {
		t.Fatalf("只读查询产生了 %d 次执行、%d 笔费用或启动了模型", turns, charges)
	}
}

func TestDirectLookupPublicBindingAndRestart(t *testing.T) {
	f, chat := teamFixture(t, "不应执行")
	peer := saveLookupBot(t, f, "", "小圆", "核对资料", "first")
	const question = "你可以找到小圆吗？"
	item := askLookup(t, f, chat.ID, question, "小圆")
	if item.State != domain.LookupFound || item.Name != "小圆" || item.BotID != peer || item.PublicRole != "核对资料" {
		t.Fatal("姓名和原始 ID 未绑定到当前公开职责")
	}
	missing := askLookup(t, f, chat.ID, "我能找到小月吗", "小月")
	if missing.State != domain.LookupMissing || missing.BotID != "" || missing.PublicRole != "" {
		t.Fatal("不存在的 Bot 不应提供资料")
	}
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: question, LocalInput: true}, key(question)); err != nil {
		t.Fatal(err)
	}
	history, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 4 {
		t.Fatal("幂等重试重复添加了查询", err)
	}
	for _, m := range history.Items {
		if !m.HasBotLookup || strings.Contains(m.Content, "核对资料") {
			t.Fatal("原文和结果未成对标记，或混入职责")
		}
	}
	other := f.directChat(t, chat.BotID, "", "另一私聊")
	if _, err := f.s.DirectLookup(f.ctx, other.ID, item.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("跨私聊读取成功", err)
	}
	f = restartDirectFixture(t, f)
	check := func(want domain.DirectLookup) {
		t.Helper()
		got, err := f.s.DirectLookup(f.ctx, chat.ID, want.MessageID)
		if err != nil || got != want {
			t.Fatal("历史查询绑定发生错误", err, got.State)
		}
	}
	check(item)
	saveLookupBot(t, f, peer, "小圆", "整理材料", "update")
	item.PublicRole = "整理材料"
	check(item)
	saveLookupBot(t, f, peer, "小圆", "", "withdraw")
	item.PublicRole = ""
	check(item)
	saveLookupBot(t, f, peer, "小月", "新职责", "rename")
	saveLookupBot(t, f, "", "小圆", "接管者", "replacement")
	item.BotID, item.State = "", domain.LookupChanged
	check(item)
	check(missing)
	child := createChatBranch(t, f, chat.BotID, domain.BranchSource{DirectChatID: chat.ID, MessageID: item.MessageID}, "名册历史")
	for _, m := range inheritedMessages(t, f, child) {
		if m.HasBotLookup || strings.Contains(m.Content, "核对资料") || strings.Contains(m.Content, "新职责") {
			t.Fatal("历史分支携带当前或已撤回的资料")
		}
	}
	if _, err := f.s.DirectLookup(f.ctx, child.ID, item.MessageID); !errors.Is(err, domain.Forbidden) {
		t.Fatal("分支可读取原私聊名册", err)
	}
	if _, err := f.s.SetPrimaryBot(f.ctx, peer, key("change-primary")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DirectLookup(f.ctx, chat.ID, item.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("更换主 Bot 后旧私聊仍能核对名册", err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "能找到小圆吗", LocalInput: true}, key("stale")); !errors.Is(err, domain.Conflict) {
		t.Fatal("失去主 Bot 身份后误交给模型", err)
	}
	assertLookupIdle(t, f)
}

func TestDirectLookupCompleteWorkspaceAndCase(t *testing.T) {
	f, chat := teamFixture(t, "不应执行")
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`INSERT INTO workspaces(id,name,is_default) VALUES ('other-workspace','外部',0)`); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		bot, err := tx.Bot(chat.BotID)
		if err != nil {
			return err
		}
		for i := 0; i < 100; i++ {
			bot.ID, bot.Name = domain.ID(fmt.Sprintf("peer-%03d", i)), fmt.Sprintf("同事%03d", i)
			if err := tx.SaveBot(bot); err != nil {
				return err
			}
		}
		bot.ID, bot.Name, bot.WorkspaceID, bot.PublicRole = "foreign", "外部审批人", "other-workspace", "其他工作区内容"
		return tx.SaveBot(bot)
	}); err != nil {
		t.Fatal(err)
	}
	upper := saveLookupBot(t, f, "", "QA Lead", "英文校对", "upper")
	lower := saveLookupBot(t, f, "", "qa Lead", "流程核对", "lower")
	saveLookupBot(t, f, "", "小圆助理", "助理", "longer")
	peace := saveLookupBot(t, f, "", "和平", "核查", "peace")
	if result := askLookup(t, f, chat.ID, "我能找到和平吗", "和平"); result.BotID != peace {
		t.Fatal("完整姓名被按连词拆分")
	}
	saveLookupBot(t, f, peace, "原同事", "核查", "peace-renamed")
	for _, tt := range []struct {
		text  string
		name  string
		state domain.DirectLookupState
		id    domain.ID
	}{
		{"你能找到和平吗", "和平", domain.LookupMissing, ""},
		{"能找到同事099吗", "同事099", domain.LookupFound, "peer-099"},
		{"能找到总管吗", "总管", domain.LookupFound, chat.BotID},
		{"能找到 QA Lead 吗", "QA Lead", domain.LookupFound, upper},
		{"你能找到 @qa Lead 吗？", "qa Lead", domain.LookupFound, lower},
		{"我能找到 qa lead 吗", "qa lead", domain.LookupAmbiguous, ""},
		{"能找到小圆吗", "小圆", domain.LookupMissing, ""},
		{"能找到外部审批人吗", "外部审批人", domain.LookupMissing, ""},
		{"能找到不公开的内部任务吗", "不公开的内部任务", domain.LookupMissing, ""},
	} {
		item := askLookup(t, f, chat.ID, tt.text, tt.name)
		if item.State != tt.state || item.BotID != tt.id || item.PublicRole == "其他工作区内容" ||
			tt.id == "" && item.PublicRole != "" {
			t.Fatalf("%q 匹配了错误的身份 %s %s", tt.text, item.State, item.BotID)
		}
	}
	assertLookupIdle(t, f)
}

func TestDirectLookupOwnerAndUnknownOutcome(t *testing.T) {
	f, chat := teamFixture(t, "不应执行")
	saveLookupBot(t, f, "", "小圆", "核查任务", "owner-peer")
	item := askLookup(t, f, chat.ID, "我能找到小圆吗", "小圆")
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO direct_turns(id,chat_id,input_sequence,state,created_at,updated_at)
		SELECT 'uncertain',chat_id,sequence,'unknown',created_at,created_at FROM direct_messages
		WHERE chat_id=? AND sender_id=?`, chat.ID, domain.LocalUser); err != nil {
		t.Fatal(err)
	}
	in := domain.DirectMessageInput{Content: "你可以找到小圆吗", LocalInput: true}
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, in, key("blocked")); !errors.Is(err, domain.Conflict) {
		t.Fatal("绕过未确认的上一轮执行", err)
	}
	page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
	if err != nil || len(page.Items) != 2 || f.executor.(*directTestDriver).pid.Load() != 0 {
		t.Fatal("未知结果下新增了消息或执行", err)
	}
	if _, err := db.Exec(`UPDATE direct_chats SET owner_id='elsewhere' WHERE id=?`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DirectLookup(f.ctx, chat.ID, item.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("越权读取了别人的查询", err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, in, key("forbidden")); !errors.Is(err, domain.NotFound) {
		t.Fatal("越权查询了别人的名册", err)
	}
}

func TestDirectLookupRetiredProjectStaysHistory(t *testing.T) {
	f, root := teamFixture(t, "不应执行")
	saveLookupBot(t, f, "", "小圆", "公开的工作内容", "project-peer")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "查询范围"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, root.BotID, project.ID, "项目里的查询")
	item := askLookup(t, f, chat.ID, "能找到小圆吗", "小圆")
	if item.PublicRole != "公开的工作内容" {
		t.Fatal("没有按原成员读取公开职责")
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: project.ID}, domain.ScopeDeleteInput{ConfirmName: project.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DirectLookup(f.ctx, chat.ID, item.MessageID); !errors.Is(err, domain.Forbidden) {
		t.Fatal("永久删除项目后仍能查询当前资料", err)
	}
	page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
	if err != nil || len(page.Items) != 2 || strings.Contains(page.Items[0].Content, item.PublicRole) {
		t.Fatal("未保留只读历史或保留了公开职责", err)
	}
	assertLookupIdle(t, f)
}

func TestDirectLookupProjectRootAndOrigin(t *testing.T) {
	f, root := teamFixture(t, "不应执行")
	saveLookupBot(t, f, "", "小圆", "核对资料", "project-member")
	saveLookupBot(t, f, "", "小王", "核对工期", "second-member")
	if _, err := f.s.SendDirectMessage(f.ctx, root.ID, domain.DirectMessageInput{Content: "我能找到小圆吗"}, key("without-local-origin")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("未经核验的输入触发了查询或模型", err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, root.ID, domain.DirectMessageInput{Content: "能找到小圆和小王吗", LocalInput: true}, key("combined")); !errors.Is(err, domain.Invalid) {
		t.Fatal("多人姓名误作单人或交给模型", err)
	}
	dir := filepath.Join(t.TempDir(), "source")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "本机来源", RootPath: dir}, key("bound"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, root.BotID, project.ID, "原项目私聊")
	answer := askLookup(t, f, chat.ID, "我能找到小圆吗", "小圆")
	if err := os.Rename(dir, dir+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DirectLookup(f.ctx, chat.ID, answer.MessageID); err == nil {
		t.Fatal("目录被替换后仍读取了原项目查询")
	}
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "你可以找到小圆吗", LocalInput: true}, key("stale-directory")); err == nil {
		t.Fatal("目录被替换后仍能写入查询")
	}
	page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
	if err != nil || len(page.Items) != 2 {
		t.Fatal("未通过校验的查询被写入历史", err)
	}
	assertLookupIdle(t, f)
}
