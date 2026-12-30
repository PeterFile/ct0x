package platform_test

import (
	"errors"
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
			msg, err := tx.InsertDirectMessage(domain.Message{ID: id + "-user", DirectChatID: c.ID, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: content, ReplyToMessageID: reply, CreatedAt: at})
			if err != nil {
				return err
			}
			if err := tx.EnqueueDirectTurn(id, msg); err != nil {
				return err
			}
			if err := tx.RecordDirectInput(id, domain.DirectLocalInput, "legacy-same-task"); err != nil {
				return err
			}
			turn, err := tx.DirectTurn(id)
			if err != nil {
				return err
			}
			answer, err := tx.InsertDirectMessage(domain.Message{ID: id + "-reply", DirectChatID: c.ID, SenderID: c.BotID, SourceKind: domain.SourceMember, Content: "已经汇总", CreatedAt: at})
			if err != nil {
				return err
			}
			turn.State, turn.ReplyMessageID, turn.AcceptedAt = domain.RunSucceeded, answer.ID, &at
			turn.Receipt = &domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, FinishedAt: &at, WriteEvidence: domain.WriteNoneConfirmed,
				Provider: &domain.ProviderRunEvidence{Outcome: domain.ModelResponse, ObservedAt: at}}
			if err := tx.UpdateDirectTurn(turn, ""); err != nil {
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
