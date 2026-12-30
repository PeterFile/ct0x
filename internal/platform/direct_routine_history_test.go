package platform_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestNaturalRoutineRechecksLegacyInputs(t *testing.T) {
	f, c := teamFixture(t, "销售日报已汇总。")
	if _, err := f.s.SetPrimaryBot(f.ctx, c.BotID, key("primary")); err != nil {
		t.Fatal(err)
	}
	const work = "汇总销售日报"
	const reported = "汇总销售日报（该段选自产品手册）"
	previous := f.directChat(t, c.BotID, "", "旧建议")
	seed := routinePreview(t, f, previous, "北京时间每天九点汇总销售日报", "seed")
	first := routineInput(t, f, previous, work, "first")
	f.directState(t, previous.ID, domain.RunSucceeded)
	for _, row := range []struct {
		id, content string
		quote       domain.ID
	}{
		{"reported", reported, ""}, {"reply", work, first.ID}, {"incomplete", work, ""},
	} {
		out, err := f.s.SendDirectMessage(f.ctx, previous.ID, domain.DirectMessageInput{Content: row.content, LocalInput: true, ReplyToMessageID: row.quote, Timezone: "Asia/Shanghai"}, key(row.id))
		if err != nil {
			t.Fatal(err)
		}
		turn := f.directState(t, previous.ID, domain.RunSucceeded)
		stale := seed
		stale.Suggested = true
		stale.ReviewID, stale.SourceID, stale.SourceTurnID, stale.MessageID = domain.ID(row.id+"-review"), out.Message.ID, turn.TurnID, turn.MessageID
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.InsertDirectRoutine(stale) }); err != nil {
			t.Fatal(err)
		}
		if _, err := routineDecision(f, stale, "add", "accept-"+row.id); !errors.Is(err, domain.Forbidden) {
			t.Fatal("旧提案越过来源或三轮限制", row.id, err)
		}
		closed, err := routineDecision(f, stale, "dismiss", "dismiss-"+row.id)
		if err != nil || closed.State != "dismissed" || closed.NoticeID != "" || closed.Saved != nil {
			t.Fatal("忽略无效提案产生了实际写入", row.id, err)
		}
	}
	var reply domain.ID
	for _, id := range []string{"one", "two", "three"} {
		routineInput(t, f, c, work, id)
		reply = f.directState(t, c.ID, domain.RunSucceeded).MessageID
	}
	proposed, err := f.s.DirectRoutine(f.ctx, c.ID, reply)
	if err != nil || !proposed.Suggested {
		t.Fatal("正常的第三轮建议缺失", err)
	}
	added, err := routineDecision(f, proposed, "add", "save")
	if err != nil || added.Saved == nil || added.NoticeID == "" {
		t.Fatal("核对原建议时把自己误当作先前提案", err)
	}
	peer := f.documentBot(t, "副手")
	if _, err := f.s.SetPrimaryBot(f.ctx, peer, key("new-primary")); err != nil {
		t.Fatal(err)
	}
	f = restartDirectFixture(t, f)
	again, err := routineDecision(f, proposed, "add", "save")
	if err != nil || again.Saved == nil || again.Saved.ID != added.Saved.ID || again.NoticeID != added.NoticeID {
		t.Fatal("复查已完成的原单丢失了回执", err)
	}
	all, err := f.s.BotSchedules(f.ctx, c.BotID, domain.PageQuery{})
	if err != nil || len(all.Items) != 1 || all.Items[0].ID != added.Saved.ID {
		t.Fatal("不是一次完整写入", err)
	}
}

func TestNaturalPreviouslyMisclassifiedTurns(t *testing.T) {
	f, c := teamFixture(t, "不会发起模型请求")
	const work = "汇总销售日报"
	const reported = "汇总销售日报（该段选自手册）"
	at := time.Now().UTC()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		record := func(id domain.ID, content string, reply domain.ID, want bool) error {
			turn, err := historicalTask(tx, c, id, content, reply, at, taskReceipt(at))
			if err != nil {
				return err
			}
			match, err := tx.RepeatedDirectTask(turn, at.Add(-time.Hour))
			if err == nil && match != want {
				t.Errorf("旧任务键与真实来源矛盾时错误匹配 %s，请求 %v，实际 %v", id, want, match)
			}
			return err
		}
		for _, tc := range []struct {
			id      domain.ID
			content string
			reply   domain.ID
			want    bool
		}{
			{"one", work, "", false}, {"reported", reported, "", false}, {"two", work, "", false},
			{"quoted", work, "one-user", false}, {"annotated", reported, "", false}, {"three", work, "", true}, {"four", work, "", false},
		} {
			if err := record(tc.id, tc.content, tc.reply, tc.want); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func taskReceipt(at time.Time) *domain.ExecutionReceipt {
	return &domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, FinishedAt: &at, WriteEvidence: domain.WriteNoneConfirmed,
		Provider: &domain.ProviderRunEvidence{Outcome: domain.ModelResponse, ObservedAt: at}}
}

func historicalTask(tx domain.Transaction, c domain.DirectChat, id domain.ID, content string, reply domain.ID, at time.Time, receipt *domain.ExecutionReceipt) (domain.DirectTurn, error) {
	msg, err := tx.InsertDirectMessage(domain.Message{ID: id + "-user", DirectChatID: c.ID, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: content, ReplyToMessageID: reply, CreatedAt: at})
	if err != nil {
		return domain.DirectTurn{}, err
	}
	if err := tx.EnqueueDirectTurn(id, msg); err != nil {
		return domain.DirectTurn{}, err
	}
	if err := tx.RecordDirectInput(id, domain.DirectLocalInput, "legacy-same-task"); err != nil {
		return domain.DirectTurn{}, err
	}
	turn, err := tx.DirectTurn(id)
	if err != nil {
		return domain.DirectTurn{}, err
	}
	answer, err := tx.InsertDirectMessage(domain.Message{ID: id + "-reply", DirectChatID: c.ID, SenderID: c.BotID, SourceKind: domain.SourceMember, Content: "已经汇总", CreatedAt: at})
	if err != nil {
		return domain.DirectTurn{}, err
	}
	turn.State, turn.ReplyMessageID, turn.AcceptedAt = domain.RunSucceeded, answer.ID, &at
	turn.Receipt = receipt
	return turn, tx.UpdateDirectTurn(turn, "")
}

func TestNaturalLegacyTeamReceipt(t *testing.T) {
	f, first := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, first.ID, "dr eggbot，帮我规划销售团队")
	seed := teamPlanFor(t, f, first.ID)
	at := time.Now().UTC()
	for _, kind := range []string{"missing", "truncated", "unsent", "other-acceptance", "valid"} {
		c := f.directChat(t, first.BotID, "", "旧建议-"+kind)
		plan := seed
		plan.ChatID, plan.Bots = c.ID, seed.Bots[:1]
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			for _, suffix := range []string{"-one", "-two", "-three"} {
				receipt := taskReceipt(at)
				if suffix == "-three" {
					switch kind {
					case "missing":
						receipt = nil
					case "truncated":
						receipt.State = domain.RunTruncated
					case "unsent":
						receipt.WriteEvidence = domain.WriteInputNotSent
					case "other-acceptance":
						prior := at.Add(-time.Second)
						receipt.AcceptedAt = &prior
					}
				}
				turn, err := historicalTask(tx, c, domain.ID(kind+suffix), "整理本周的销售数据", "", at, receipt)
				if err != nil {
					return err
				}
				plan.SourceTurnID, plan.MessageID = turn.ID, turn.ReplyMessageID
			}
			return tx.InsertDirectTeamPlan(plan)
		}); err != nil {
			t.Fatal(err)
		}
		answer, err := f.s.DecideDirectTeam(f.ctx, c.ID, plan.MessageID, domain.DirectTeamDecision{Action: "create"}, key("approve-"+kind))
		if kind == "valid" {
			if err != nil || answer.State != domain.DirectTeamCreated {
				t.Fatal("完整的同轮回执未能创建专员", err)
			}
			teamBotCount(t, f, 2)
			continue
		}
		if !errors.Is(err, domain.Forbidden) {
			t.Fatal("第三轮的真实回执未核对", kind, err)
		}
		teamBotCount(t, f, 1)
		closed, err := f.s.DecideDirectTeam(f.ctx, c.ID, plan.MessageID, domain.DirectTeamDecision{Action: "dismiss"}, key("skip-"+kind))
		if err != nil || closed.State != domain.DirectTeamDismissed {
			t.Fatal("旧卡不能忽略", kind, err)
		}
	}
}

func TestNaturalBrowserCannotAuthorizeRoutine(t *testing.T) {
	h := &controlledBrowser{reviews: make(chan domain.BrowserReview, 3)}
	f, _ := newBrowserFixture(t, h)
	c := browserChat(t, f, "甲")
	if _, err := f.s.SetPrimaryBot(f.ctx, c.BotID, key("primary")); err != nil {
		t.Fatal(err)
	}
	const task = "汇总销售日报"
	ordinary := func(id string) domain.DirectActivity {
		routineInput(t, f, c, task, id)
		nextRun(t, f.p)
		return f.directState(t, c.ID, domain.RunSucceeded)
	}
	ordinary("first")
	ordinary("second")
	for _, text := range []string{"北京时间每天九点汇总销售日报", "请在美东时间每逢礼拜二跟礼拜四上午九点汇总销售日报", task} {
		input := browserInput(t, f, c, text)
		if _, err := f.s.SendBrowserMessage(f.ctx, c.ID, input, key("browser-"+text)); err != nil {
			t.Fatal(err)
		}
		req := nextRun(t, f.p)
		activity := f.directState(t, c.ID, domain.RunSucceeded)
		if !req.SingleUse || !strings.Contains(req.Prompt, "网页夹具标记") || strings.Contains(req.SystemPrompt, "one private schedule request") {
			t.Fatal("网页读取进入定时规划")
		}
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			turn, err := r.DirectTurn(activity.TurnID)
			if err != nil {
				return err
			}
			msg, err := r.DirectMessage(c.ID, activity.MessageID)
			if err != nil {
				return err
			}
			booked, err := r.DirectRoutineInput(turn.ID)
			if err != nil {
				return err
			}
			if turn.BrowserRead == nil || turn.Origin != domain.DirectUnverifiedInput || msg.HasRoutine || msg.HasTeamPlan || booked != (domain.DirectRoutineInput{}) {
				t.Error("网页轮次带入提案或重复工作信息")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	third := ordinary("third")
	p, err := f.s.DirectRoutine(f.ctx, c.ID, third.MessageID)
	if err != nil || !p.Suggested || p.State != "pending" || len(h.reviews) != 3 {
		t.Fatal("网页读取影响了第三次普通工作的建议", err)
	}
	if plans, err := f.s.BotSchedules(f.ctx, c.BotID, domain.PageQuery{}); err != nil || len(plans.Items) != 0 {
		t.Fatal("查看网页或收到建议后自动创建了定时工作", err)
	}
}
