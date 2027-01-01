package platform_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func routineInput(t *testing.T, f fixture, c domain.DirectChat, text, id string) domain.Message {
	t.Helper()
	result, err := f.s.SendDirectMessage(f.ctx, c.ID, domain.DirectMessageInput{Content: text, LocalInput: true, Timezone: "Asia/Shanghai"}, key(id))
	if err != nil {
		t.Fatal(err)
	}
	return result.Message
}

func routinePreview(t *testing.T, f fixture, c domain.DirectChat, text, id string) domain.DirectRoutine {
	t.Helper()
	msg := routineInput(t, f, c, text, id)
	h, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{AfterSequence: msg.Sequence})
	if err != nil || len(h.Items) != 1 || !h.Items[0].HasRoutine || h.Items[0].RoutineNotice || h.Items[0].SourceKind != domain.SourcePlatform {
		t.Fatalf("未收到待确认卡片 %+v %v", h.Items, err)
	}
	p, err := f.s.DirectRoutine(f.ctx, c.ID, h.Items[0].ID)
	if err != nil || p.State != "pending" || p.SourceID != msg.ID || p.Target.DirectChatID != c.ID || p.Target.BotID != c.BotID || p.Target.ProjectID != c.ProjectID || p.ReviewID == "" || !p.NextAt.After(time.Now()) || p.Saved != nil {
		t.Fatalf("待确认身份或时间错误 %+v %v", p, err)
	}
	return p
}

func routineDecision(f fixture, p domain.DirectRoutine, action, id string) (domain.DirectRoutine, error) {
	return f.s.DecideDirectRoutine(f.ctx, p.ChatID, p.MessageID, domain.DirectRoutineDecision{Action: action, ReviewID: p.ReviewID}, key(id))
}

func TestNaturalRoutineTargetVersionAndReceipt(t *testing.T) {
	f, c := teamFixture(t, "不应调用")
	other := f.directChat(t, c.BotID, "", "另一个私聊")
	p := routinePreview(t, f, c, "请在美东时间每个工作日早上九点汇总销售日报", "request")
	if p.Title != "销售日报" || p.Timezone != "America/New_York" || p.Rule.Time != "09:00" || p.Suggested || p.Previous != nil {
		t.Fatal(p)
	}
	if _, err := f.s.DirectRoutine(f.ctx, other.ID, p.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("跨聊天读取", err)
	}
	server := libraryAPI(t, f)
	path := "/api/v1/direct-chats/" + string(c.ID) + "/routines/" + string(p.MessageID)
	input := domain.DirectRoutineDecision{Action: "add", ReviewID: p.ReviewID}
	if code := libraryRequest(t, server, "GET", path, "", "member", nil).Code; code != 403 {
		t.Fatal("成员能读取私人计划", code)
	}
	if code := libraryRequest(t, server, "POST", path, "remote", "", input).Code; code != 403 {
		t.Fatal("非本机请求可以确认计划", code)
	}
	if code := libraryRequest(t, server, "POST", path, "extra", "", map[string]any{"action": "add", "review_id": p.ReviewID, "rule": p.Rule}).Code; code != 400 {
		t.Fatal("决定能注入规则", code)
	}
	wrong := p
	wrong.ChatID = other.ID
	if _, err := routineDecision(f, wrong, "add", "wrong"); !errors.Is(err, domain.NotFound) {
		t.Fatal("跨聊天添加", err)
	}
	f = restartDirectFixture(t, f)
	first, err := routineDecision(f, p, "add", "confirm")
	if err != nil || first.Saved == nil || first.Saved.NextAt == nil || !first.Saved.NextAt.Equal(p.NextAt) || first.NoticeID == "" || first.State != "created" {
		t.Fatalf("添加回执不符 %+v %v", first, err)
	}
	if again, err := routineDecision(f, p, "add", "confirm"); err != nil || again.NoticeID != first.NoticeID {
		t.Fatal("同键重试没有返回原回执", err)
	}
	if _, err := routineDecision(f, p, "add", "different"); err == nil {
		t.Fatal("原卡片被重复消费")
	}
	dup := routineInput(t, f, c, "请在美东时间每个工作日早上九点汇总销售日报", "repeat")
	h, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{AfterSequence: dup.Sequence})
	if err != nil || len(h.Items) != 1 || h.Items[0].HasRoutine || !strings.Contains(h.Items[0].Content, "相同任务") {
		t.Fatal("重复提议已有计划", err)
	}
	peer := routinePreview(t, f, other, "北京时间每天早上九点汇总销售日报", "other")
	second, err := routineDecision(f, peer, "add", "other-add")
	if err != nil {
		t.Fatal(err)
	}
	const edit = "把销售日报改到北京时间每周一下午三点"
	stale := routinePreview(t, f, c, edit, "stale")
	paused, err := f.s.ChangeSchedule(f.ctx, first.Saved.ID, domain.ScheduleAction{Action: "pause", Version: first.Saved.Version}, key("pause"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := routineDecision(f, stale, "update", "stale-update"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("覆盖了其他页面的修改", err)
	}
	p = routinePreview(t, f, c, edit, "edit")
	if p.Previous == nil || p.Previous.ID != paused.ID || p.Previous.State != domain.SchedulePaused || p.Previous.Version != paused.Version || p.Rule.Time != "15:00" {
		t.Fatal("修改对象错误", p)
	}
	updated, err := routineDecision(f, p, "update", "edit-confirm")
	if err != nil || updated.State != "updated" || updated.Saved == nil || updated.Saved.ID != paused.ID || updated.Saved.Target != first.Saved.Target || updated.Saved.Version != paused.Version+1 || updated.Saved.NextAt != nil || updated.Saved.State != domain.SchedulePaused {
		t.Fatal("编辑意外恢复或改变范围", updated, err)
	}
	unchanged, err := f.s.Schedule(f.ctx, second.Saved.ID)
	if err != nil || unchanged.Version != 1 || unchanged.Target.DirectChatID != other.ID {
		t.Fatal("改变了其他聊天", err)
	}
	h, err = f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
	count := 0
	for _, m := range h.Items {
		if m.RoutineNotice {
			count++
			notice, err := f.s.DirectRoutine(f.ctx, c.ID, m.ID)
			if err != nil || notice.NoticeID != m.ID || notice.Saved == nil || notice.Saved.ID != first.Saved.ID {
				t.Fatal("通知没有定位到原私聊的同名计划", notice, err)
			}
			if _, err := f.s.DirectRoutine(f.ctx, other.ID, m.ID); !errors.Is(err, domain.NotFound) {
				t.Fatal("跨聊天读取通知", err)
			}
			notice.MessageID = m.ID
			if _, err := routineDecision(f, notice, "update", "notice-"+string(m.ID)); !errors.Is(err, domain.Forbidden) {
				t.Fatal("通知不能代替提案提交决定", err)
			}
			if m.SourceKind != domain.SourcePlatform || !strings.Contains(m.Content, "销售日报") {
				t.Fatal(m)
			}
		}
	}
	if err != nil || count != 2 || len(f.p.runs) != 0 {
		t.Fatal("应只有两张成功消息且本机解析不产生模型调用", count, err)
	}
}

func TestNaturalRoutineExpiresBeforeWrite(t *testing.T) {
	f, c := teamFixture(t, "不应调用")
	short := routineInput(t, f, c, "每四分钟核对一次", "short")
	h, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{AfterSequence: short.Sequence})
	if err != nil || len(h.Items) != 1 || h.Items[0].HasRoutine || !strings.Contains(h.Items[0].Content, "5 分钟") {
		t.Fatal("四分钟未拒绝", err)
	}
	p := routinePreview(t, f, c, "每五分钟核对库存", "five")
	if p.Rule.At == nil || !p.NextAt.Equal(*p.Rule.At) {
		t.Fatal("间隔首次时刻未固定")
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		record, err := tx.DirectRoutine(c.ID, p.MessageID)
		if err != nil {
			return err
		}
		record.ExpiresAt = time.Now().UTC().Add(-time.Minute)
		return tx.ResolveDirectRoutine(record, p.ReviewID)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := routineDecision(f, p, "add", "expired"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("已过期的提案仍可确认", err)
	}
	refreshed, err := routineDecision(f, p, "refresh", "refresh")
	if err != nil || refreshed.ReviewID == p.ReviewID || refreshed.Saved != nil || !refreshed.NextAt.After(p.NextAt) {
		t.Fatal("重新查看时刻已自动写入或未更新", err)
	}
	if _, err := routineDecision(f, p, "add", "wrong-version"); err == nil {
		t.Fatal("旧预览仍可添加")
	}
	list, err := f.s.BotSchedules(f.ctx, c.BotID, domain.PageQuery{})
	if err != nil || len(list.Items) != 0 {
		t.Fatal("确认前出现了计划", err)
	}
	actual, err := routineDecision(f, refreshed, "add", "five-confirm")
	if err != nil || actual.Saved == nil || !actual.Saved.NextAt.Equal(refreshed.NextAt) {
		t.Fatal("未按预览时间添加", err)
	}
}

const complexRequest = "请在美东时间每逢礼拜二跟礼拜四上午九点汇总花圃报告"
const complexPlan = `{"reply":"请核对","proposal":{"kind":"create_schedule","title":"花圃报告","content":"汇总花圃报告","rule":{"kind":"weekly","timezone":"America/New_York","time":"09:00","weekdays":[2,4]}}}`

func TestNaturalRoutineModelAndOrigin(t *testing.T) {
	var ordinaryWork string
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if strings.Contains(req.SystemPrompt, "schedule reviewer") || strings.Contains(req.SystemPrompt, "one private schedule request") {
			if req.CWD == ordinaryWork || req.Boundary.ProjectWorkDir != req.CWD || !req.SingleUse || req.NativeSessionID != "" || req.OpenQuestion != nil || req.MCPToken != "" || strings.Contains(req.Prompt, "先前资料") || strings.Contains(req.Prompt, "workspace_bots") {
				t.Error("复杂提案暴露了其他上下文或工具")
			}
			if strings.Contains(req.Prompt, "越权") {
				return strings.Replace(complexPlan, `"kind":"weekly"`, `"kind":"weekly","allow_duplicate_removal":true`, 1)
			}
		}
		return complexPlan
	})
	c := f.directChat(t, f.documentBot(t, "花园助手"), "", "模型提案")
	quote := f.directSend(t, c.ID, "先前资料")
	ordinaryWork = nextRun(t, f.p).CWD
	f.directState(t, c.ID, domain.RunSucceeded)
	for i, in := range []domain.DirectMessageInput{
		{Content: complexRequest}, {Content: complexRequest, ReplyToMessageID: quote.ID, LocalInput: true},
		{Content: "请解释“每天九点汇总营业额”这句话", LocalInput: true}, {Content: "周一上午九点能出结果吗", LocalInput: true},
		{Content: complexRequest + "越权", LocalInput: true},
	} {
		if _, err := f.s.SendDirectMessage(f.ctx, c.ID, in, key(fmt.Sprint("excluded", i))); err != nil {
			t.Fatal(err)
		}
		activity := f.directState(t, c.ID, domain.RunSucceeded)
		if _, err := f.s.DirectRoutine(f.ctx, c.ID, activity.MessageID); !errors.Is(err, domain.NotFound) {
			t.Fatal("错误输入触发了计划", i, err)
		}
	}
	routineInput(t, f, c, complexRequest, "complex")
	activity := f.directState(t, c.ID, domain.RunSucceeded)
	p, err := f.s.DirectRoutine(f.ctx, c.ID, activity.MessageID)
	if err != nil || p.Title != "花圃报告" || p.Rule.Timezone != "America/New_York" || p.SourceTurnID != activity.TurnID {
		t.Fatal("合法复杂提案缺失", err)
	}
	if _, err := routineDecision(f, p, "dismiss", "ignore"); err != nil {
		t.Fatal(err)
	}
	if _, err := routineDecision(f, p, "add", "after-ignore"); err == nil {
		t.Fatal("忽略后仍可添加")
	}
	f.executor.(*directTestDriver).finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error { r.ToolsCropped = true; return nil }
	routineInput(t, f, c, complexRequest, "unknown")
	f.directState(t, c.ID, domain.RunUnknown)
	list, err := f.s.BotSchedules(f.ctx, c.BotID, domain.PageQuery{})
	if err != nil || len(list.Items) != 0 {
		t.Fatal("结果未知产生计划", err)
	}
}

func TestNaturalRoutineThreeSuccessfulTurns(t *testing.T) {
	f, c := teamFixture(t, "日报已整理。")
	if _, err := f.s.SetPrimaryBot(f.ctx, c.BotID, key("primary")); err != nil {
		t.Fatal(err)
	}
	other := f.directChat(t, c.BotID, "", "其他任务")
	const task = "汇总销售日报"
	routineInput(t, f, other, task, "other")
	f.directState(t, other.ID, domain.RunSucceeded)
	var p domain.DirectRoutine
	for i := 1; i <= 4; i++ {
		id := fmt.Sprint("work-", i)
		original := routineInput(t, f, c, task, id)
		if again := routineInput(t, f, c, task, id); again.ID != original.ID {
			t.Fatal("同一消息未去重")
		}
		a := f.directState(t, c.ID, domain.RunSucceeded)
		if _, err := f.s.DirectTeamPlan(f.ctx, c.ID, a.MessageID); !errors.Is(err, domain.NotFound) {
			t.Fatal("同时建议了专员")
		}
		var err error
		p, err = f.s.DirectRoutine(f.ctx, c.ID, a.MessageID)
		if i != 3 {
			if !errors.Is(err, domain.NotFound) {
				t.Fatal("不足三次或忽略后仍有卡", i, err)
			}
			continue
		}
		if err != nil || !p.Suggested || p.Target.Content != task || p.Timezone != "Asia/Shanghai" || p.Rule.Kind != "daily" {
			t.Fatal("第三次未提议定时接手", err)
		}
		if _, err := routineDecision(f, p, "dismiss", "ignore"); err != nil {
			t.Fatal(err)
		}
		f = restartDirectFixture(t, f)
	}
	next := f.documentBot(t, "新总管")
	if _, err := f.s.SetPrimaryBot(f.ctx, next, key("replace")); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		routineInput(t, f, other, task, fmt.Sprint("non-primary", i))
		state := f.directState(t, other.ID, domain.RunSucceeded)
		if _, err := f.s.DirectRoutine(f.ctx, other.ID, state.MessageID); !errors.Is(err, domain.NotFound) {
			t.Fatal("非主 Bot 建议接管", err)
		}
	}
}

func TestNaturalRoutineAmbiguityAndLastSlot(t *testing.T) {
	f, c := teamFixture(t, "不应调用")
	in := domain.ScheduleInput{Target: domain.ScheduleTarget{Kind: "direct_chat", DirectChatID: c.ID, BotID: c.BotID, Content: "汇报"},
		Rule: domain.ScheduleRule{Kind: "weekly", Weekdays: []int{1, 3}, Time: "09:00", Timezone: "Asia/Shanghai"}}
	for _, title := range []string{"计划进度汇报", "进度汇报", "会议时间", "会议", "周汇总", "周汇总"} {
		in.Title = title
		if _, err := f.s.CreateSchedule(f.ctx, in, key(fmt.Sprint("name-", title, in.Target.Content))); err != nil {
			t.Fatal(err)
		}
		in.Target.Content += "进度"
	}
	for _, name := range []string{"计划进度汇报", "会议时间", "周汇总"} {
		msg := routineInput(t, f, c, "把"+name+"改为每天九点", "rename-"+name)
		h, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{AfterSequence: msg.Sequence})
		if err != nil || len(h.Items) != 1 || h.Items[0].HasRoutine || !strings.Contains(h.Items[0].Content, "同名") {
			t.Fatal("歧义目标未澄清", name, err)
		}
	}
	msg := routineInput(t, f, c, "每周三和一早上九点汇报", "duplicate-order")
	h, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{AfterSequence: msg.Sequence})
	if err != nil || len(h.Items) != 1 || h.Items[0].HasRoutine || !strings.Contains(h.Items[0].Content, "相同任务") {
		t.Fatal("重复的星期顺序改变了计划", err)
	}
	a := routinePreview(t, f, c, "每天九点整理本周订单", "remaining")
	in.Target = domain.ScheduleTarget{Kind: "memory", AllowDuplicateRemoval: true, BotID: c.BotID}
	for i := 6; i < 50; i++ {
		in.Title = fmt.Sprint("整理记忆", i)
		if _, err := f.s.CreateSchedule(f.ctx, in, key(fmt.Sprint("limit-", i))); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := routineDecision(f, a, "add", "out-of-slots"); !errors.Is(err, domain.Conflict) {
		t.Fatal("最后一个名额已被手工占用，添加仍然成功", err)
	}
	current, err := f.s.DirectRoutine(f.ctx, c.ID, a.MessageID)
	if err != nil || current.State != "pending" || current.NoticeID != "" || current.Saved != nil {
		t.Fatal("失败却留下了成功回执", err)
	}
}

func TestNaturalRoutinePrimaryChange(t *testing.T) {
	f, c := teamFixture(t, "已核对")
	peer := f.documentBot(t, "副手")
	if _, err := f.s.SetPrimaryBot(f.ctx, c.BotID, key("start-primary")); err != nil {
		t.Fatal(err)
	}
	var reply domain.ID
	for i := range 3 {
		routineInput(t, f, c, "汇总采购周报", fmt.Sprint("report-", i))
		reply = f.directState(t, c.ID, domain.RunSucceeded).MessageID
	}
	p, err := f.s.DirectRoutine(f.ctx, c.ID, reply)
	if err != nil || !p.Suggested || p.Rule.Kind != "weekly" {
		t.Fatal("缺少周报建议", err)
	}
	if _, err := f.s.SetPrimaryBot(f.ctx, peer, key("new-primary")); err != nil {
		t.Fatal(err)
	}
	if _, err := routineDecision(f, p, "add", "stale-primary"); !errors.Is(err, domain.Conflict) {
		t.Fatal("原主 Bot 下的过期建议仍可添加", err)
	}
	dismissed, err := routineDecision(f, p, "dismiss", "dismiss")
	if err != nil || dismissed.State != "dismissed" || dismissed.NoticeID != "" {
		t.Fatal("应当允许忽略且不产生成交通知", err)
	}
}
