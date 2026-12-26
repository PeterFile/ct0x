package platform_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBotSessionChannelAndSubarea(t *testing.T) {
	f, area, _, _, _ := closedSubarea(t)
	other := sliceChannel(t, f, true)
	skill := func(scope domain.Scope, name, text string) domain.ID {
		t.Helper()
		snapshot, err := f.s.SaveSkill(f.ctx, domain.SkillInput{
			Name: name, Content: skillMarkdown(name, text), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
		}, key(text))
		if err != nil {
			t.Fatal(err)
		}
		return snapshot.ID
	}
	local := skill(f.scope, "check-export", "本频道核对导出")
	foreign := skill(other.scope, "other-export", "其他项目专用")
	global := skill(domain.Scope{}, "check-column", "工作区核对表头")
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{
		Name: "核对员", Role: "核对原始数据", ProviderID: "test",
		Skills: []string{"check-export", string(global), string(foreign)},
	}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	override := &domain.BotOverrides{Role: "只核对导出格式", Model: &domain.BotModel{ProviderID: "test", Model: "channel-model"}}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID, BotOverrides: override}, key("join"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	send := func(subarea domain.ID, text string, resume bool) domain.RunRequest {
		t.Helper()
		msg := f.message(t, domain.MessageInput{Content: text, SubareaID: subarea, RecipientMemberIDs: []domain.ID{member.ID}}, key(text))
		req := nextRun(t, f.p)
		run := waitForContextRun(t, f, f.scope, member.ID, msg.Message.ID)
		if run.TaskID != "" || run.Trigger.SubareaID != subarea || req.Model != override.Model.Model ||
			(req.NativeSessionID != "") != resume {
			t.Fatalf("消息 %q 的任务、子区、模型或续接不符 %q %q %q %t", text, run.TaskID, run.Trigger.SubareaID, req.Model, req.NativeSessionID != "")
		}
		var packet struct {
			Role   string      `json:"responsibility"`
			Skills []domain.ID `json:"skill_snapshot_ids"`
			After  int64       `json:"after_sequence"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		want := []domain.ID{global, local}
		slices.Sort(want)
		if (packet.After > 0) != resume || !resume && (packet.Role != override.Role || !slices.Equal(packet.Skills, want)) {
			t.Fatalf("消息 %q 的上下文不符 %+v", text, packet)
		}
		detail, err := f.s.AgentRun(f.ctx, run.ID)
		if err != nil || len(detail.Skills) != 2 || detail.Skills[0].ID != want[0] || detail.Skills[1].ID != want[1] {
			t.Fatalf("消息 %q 的技能绑定不符，期望 %v，错误 %v", text, want, err)
		}
		return req
	}
	main := send("", "主聊核对字段", false)
	if next := send("", "主聊继续讨论", true); next.SessionID != main.SessionID {
		t.Fatal("主聊没有复用会话")
	}
	guest := send(area.ID, "子区只讨论格式", false)
	if main.SessionID == guest.SessionID || strings.Contains(guest.Prompt, "主聊核对字段") {
		t.Fatal("子区带入主聊的原生会话或历史")
	}
	if next := send(area.ID, "子区继续讨论", true); next.SessionID != guest.SessionID {
		t.Fatal("子区没有复用会话")
	}
	back := send("", "回到主聊", false)
	if back.SessionID == guest.SessionID || strings.Contains(back.Prompt, "子区只讨论格式") {
		t.Fatal("主聊带入子区的原生会话或历史")
	}
	local = skill(f.scope, "check-export", "更新频道核对规则")
	replaced := send("", "核对新版规则", false)
	if replaced.SessionID == back.SessionID {
		t.Fatal("技能更新后没有轮换会话")
	}
	if next := send("", "沿用新版规则", true); next.SessionID != replaced.SessionID {
		t.Fatal("轮换后没有复用新代")
	}
}
