package platform_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func directSkillTurn(t *testing.T, f fixture, chat domain.DirectChat, text string, resume bool, want ...domain.SkillSnapshot) domain.RunRequest {
	t.Helper()
	f.directSend(t, chat.ID, text)
	req := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	var packet struct {
		Messages []domain.Message       `json:"messages"`
		Skills   []domain.SkillSnapshot `json:"skills"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if (req.NativeSessionID != "") != resume || len(packet.Messages) == 0 || packet.Messages[len(packet.Messages)-1].Content != text {
		t.Fatalf("私聊 %s 续接状态或当前消息不符", chat.Title)
	}
	if len(packet.Skills) != len(want) {
		t.Fatalf("私聊 %s 发送了 %d 份技能，期望 %d 份", chat.Title, len(packet.Skills), len(want))
	}
	for _, skill := range want {
		if !slices.ContainsFunc(packet.Skills, func(got domain.SkillSnapshot) bool {
			return got.Name == skill.Name && got.Content == skill.Content
		}) || strings.Contains(req.SystemPrompt, skill.Content) {
			t.Fatalf("技能 %s 未完整保留在用户上下文中", skill.Name)
		}
	}
	return req
}

func TestDirectChatSkillDelivery(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	save := func(name, detail, body string) domain.SkillSnapshot {
		t.Helper()
		skill, err := f.s.SaveSkill(f.ctx, domain.SkillInput{Name: name, Content: skillMarkdown(name, detail) + body}, key(detail))
		if err != nil {
			t.Fatal(err)
		}
		return skill
	}
	short := save("check-title", "核对标题", "")
	long := save("check-body", "核对正文", strings.Repeat("x", 16<<10))
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "校对", Role: "报告校对", ProviderID: "test", Skills: []string{short.Name, long.Name}}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	private := true
	const secret = "只在私聊讨论内部报告"
	f.applyBotMemory(t, f.readBotMemory(t, bot.ID), domain.MemoryAction{Action: "save", Content: secret, Private: &private}, "secret")
	t.Run("首轮只装得下短技能", func(t *testing.T) {
		c := f.directChat(t, bot.ID, "", "大报告")
		first := directSkillTurn(t, f, c, strings.Repeat("甲", 18000), false, short)
		next := directSkillTurn(t, f, c, "请复核", true, long)
		if !strings.Contains(first.Prompt, secret) || !strings.Contains(next.Prompt, secret) || strings.Contains(next.SystemPrompt, secret) {
			t.Fatal("补发技能时私密记忆应仅出现在当轮消息包中")
		}
		directSkillTurn(t, f, c, "继续", true)
	})
	t.Run("旧会话缺少技能交付记录", func(t *testing.T) {
		c := f.directChat(t, bot.ID, "", "旧私聊")
		directSkillTurn(t, f, c, "之前的报告", false, short, long)
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			current, err := tx.DirectChat(c.ID)
			if err != nil {
				return err
			}
			s := current.Session
			return tx.SaveDirectSession(c.ID, s, domain.DirectSession{
				ID: s.ID, Generation: s.Generation, Revision: s.Revision, NativeID: s.NativeID,
				Delivered: s.Delivered, Sandboxed: s.Sandboxed, BotRosterJSON: s.BotRosterJSON,
			})
		}); err != nil {
			t.Fatal(err)
		}
		directSkillTurn(t, f, c, "升级后首次校对", true, short, long)
		directSkillTurn(t, f, c, "再校对", true)
	})
	c := f.directChat(t, bot.ID, "", "常规校对")
	first := directSkillTurn(t, f, c, "第一份", false, short, long)
	f = restartDirectFixture(t, f)
	next := directSkillTurn(t, f, c, "第二份", true)
	if first.SessionID != next.SessionID || !strings.Contains(first.Prompt, secret) || !strings.Contains(next.Prompt, secret) {
		t.Fatal("重启后未续接原私聊或未逐轮发送私密记忆")
	}
	short = save(short.Name, "核对新版标题", "")
	rotated := directSkillTurn(t, f, c, "第三份", false, short, long)
	if first.SessionID == rotated.SessionID {
		t.Fatal("技能更新后未更换会话")
	}
	directSkillTurn(t, f, c, "第四份", true)

	a := save(short.Name, "检查全部标题", strings.Repeat("a", 36<<10))
	b := save(long.Name, "检查全部正文", strings.Repeat("b", 36<<10))
	if a.ID > b.ID {
		a, b = b, a
	}
	directSkillTurn(t, f, c, "分别检查", false, a)
	f = restartDirectFixture(t, f)
	directSkillTurn(t, f, c, "检查其余内容", true, b)
	directSkillTurn(t, f, c, "校对结束", true)
}

func TestDirectChatSkillPromotion(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "校对项目"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	const name = "check-table"
	local, err := f.s.SaveSkill(f.ctx, domain.SkillInput{ProjectID: project.ID, Name: name, Content: skillMarkdown(name, "核对列名")}, key("local"))
	if err != nil {
		t.Fatal(err)
	}
	global, err := f.s.SaveSkill(f.ctx, domain.SkillInput{ProjectID: project.ID, PromoteFrom: local.ID}, key("promote"))
	if err != nil {
		t.Fatal(err)
	}
	in := domain.BotInput{Name: "核对", Role: "检查表格", ProviderID: "test", Skills: []string{string(local.ID), string(global.ID)}}
	bot, err := f.s.SaveBot(f.ctx, "", in, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	c := f.directChat(t, bot.ID, project.ID, "核对表格")
	directSkillTurn(t, f, c, "检查第一张", false, local)
	directSkillTurn(t, f, c, "检查第二张", true)
	revised, err := f.s.SaveSkill(f.ctx, domain.SkillInput{ProjectID: project.ID, Name: name, Content: skillMarkdown(name, "核对行名")}, key("revise"))
	if err != nil {
		t.Fatal(err)
	}
	in.Skills[0] = string(revised.ID)
	if _, err := f.s.SaveBot(f.ctx, bot.ID, in, key("update")); err != nil {
		t.Fatal(err)
	}
	directSkillTurn(t, f, c, "检查第三张", false, global, revised)
	directSkillTurn(t, f, f.directChat(t, bot.ID, "", "非项目私聊"), "检查第四张", false, global)
}
