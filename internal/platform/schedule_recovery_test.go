package platform_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestScheduleOneShotOverlapAndRevokedBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		f := newDirectFixture(t, true, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
			select {
			case <-ctx.Done():
			case <-release:
			}
			return "完成"
		})
		bot := f.documentBot(t, "一次性检查")
		at := time.Now().UTC().Add(2 * time.Second)
		one := domain.ScheduleRule{Kind: "once", At: &at}
		chat := f.directChat(t, bot, "", "已有会话")
		existing := f.schedule(t, domain.ScheduleTarget{Kind: "direct_chat", BotID: bot, DirectChatID: chat.ID, Content: "已有会话输入"}, one)
		fresh := f.schedule(t, domain.ScheduleTarget{Kind: "new_direct_chat", BotID: bot, Content: "额度不足不可发送"}, one)
		manual := f.runSchedule(t, existing, "manual")
		nextRun(t, f.p)
		cfg := budgetConfig()
		cfg.Limits[0].LimitUSD = 0.01
		if _, err := f.s.SaveBudgets(f.ctx, cfg, key("deny")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		overlap := f.waitSchedule(t, existing.ID, 2, domain.ScheduleSkipped)
		if overlap.Trigger != "scheduled" || overlap.FinishedAt == nil {
			t.Fatal(overlap)
		}
		failed := f.waitSchedule(t, fresh.ID, 1, domain.ScheduleFailed)
		if failed.DirectChatID != "" || failed.MessageID != "" || failed.TurnID != "" {
			t.Fatal(failed)
		}
		if items, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(items.Items) != 1 {
			t.Fatal(items, err)
		}
		if page, err := f.s.ScheduleFailures(f.ctx, "", domain.PageQuery{}); err != nil || len(page.Items) != 1 || page.Items[0].Run.ID != failed.ID || page.Items[0].Schedule.State != domain.ScheduleAutoPaused {
			t.Fatal(page, err)
		}
		close(release)
		synctest.Wait()
		page, err := f.s.ScheduleRuns(f.ctx, existing.ID, domain.PageQuery{})
		if err != nil || len(page.Items) != 2 || page.Items[1].ID != manual.ID || page.Items[1].State != domain.ScheduleSucceeded {
			t.Fatal(page, err)
		}
		if current, err := f.s.Schedule(f.ctx, existing.ID); err != nil || current.State != domain.ScheduleCompleted || current.NextAt != nil || current.ConsecutiveFailures != 0 {
			t.Fatal(current, err)
		}
		f = restartDirectFixture(t, f)
		synctest.Wait()
		if len(f.p.runs) != 0 {
			t.Fatal("重启重新投递已消费单次计划")
		}
		end := time.Date(9998, 12, 31, 9, 0, 0, 0, time.UTC)
		preview, err := f.s.PreviewSchedule(f.ctx, domain.SchedulePreviewInput{ScheduleRule: domain.ScheduleRule{Kind: "interval", At: &end, IntervalMinutes: 525600}})
		if err != nil || len(preview.Times) != 2 || preview.Times[1].Year() != 9999 {
			t.Fatal(preview, err)
		}
	})
}

func TestSchedulePauseWithdrawsPendingRun(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "暂停检查")
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	base := f.writeMemoryFile(t, doc, "第一项\n\n第一项")
	p := f.schedule(t, domain.ScheduleTarget{Kind: "memory", BotID: bot, AllowDuplicateRemoval: true}, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 30})
	f.runSchedule(t, p, "pending")
	if _, err := f.s.ChangeSchedule(f.ctx, p.ID, domain.ScheduleAction{Action: "pause", Version: p.Version}, key("pause")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.waitSchedule(t, p.ID, 1, domain.ScheduleSkipped)
	if after := f.readBotMemory(t, bot); after.Revision != base.Revision || len(after.Items) != 2 {
		t.Fatal(after)
	}
}

type scheduleInterruptedStore struct{ domain.Store }

func (s scheduleInterruptedStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error { return fn(scheduleInterruptedTx{tx}) })
}

type scheduleInterruptedTx struct{ domain.Transaction }

func (tx scheduleInterruptedTx) CompleteIdempotency(record domain.IdempotencyRecord) error {
	if record.Operation == "organize_scheduled_memory" {
		return domain.Unavailable
	}
	return tx.Transaction.CompleteIdempotency(record)
}

func TestScheduleDocumentCommitInterruption(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		bot := f.documentBot(t, "重启恢复")
		base := f.writeMemoryFile(t, f.readDocument(t, bot, domain.MemoryDocument), "重复\n\n重复")
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := platform.New(f.serviceConfig, scheduleInterruptedStore{f.db}, f.executor)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		f.s = s
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		p := f.schedule(t, domain.ScheduleTarget{Kind: "memory", BotID: bot, AllowDuplicateRemoval: true}, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 10})
		first := f.runSchedule(t, p, "write")
		synctest.Wait()
		busy := f.waitSchedule(t, p.ID, 1, domain.ScheduleUnknown)
		if next := f.runSchedule(t, p, "again"); next.ID != first.ID || next.ID != busy.ID {
			t.Fatal(next, busy)
		}
		f = restartDirectFixture(t, f)
		synctest.Wait()
		got := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
		if got.ID != first.ID || got.RemovedCount != 1 {
			t.Fatal(got)
		}
		current := f.readBotMemory(t, bot)
		if !current.CanUndo || len(current.Items) != 1 || current.Revision == base.Revision {
			t.Fatal(current)
		}
		restored := f.applyBotMemory(t, current, domain.MemoryAction{Action: "undo"}, "restore")
		if len(restored.Items) != 2 {
			t.Fatal(restored)
		}
		if _, err := f.s.CreateSchedule(f.ctx, domain.ScheduleInput{Title: "模拟用户输入", Target: domain.ScheduleTarget{Kind: "memory", BotID: bot, AllowDuplicateRemoval: true, Content: "已授权"}, Rule: p.Rule}, key("mixed")); !errors.Is(err, domain.Invalid) {
			t.Fatal(err)
		}
	})
}

func TestScheduleRestartSupersedesOnlyUndispatchedSlot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset time.Duration
	}{
		{"另一计划先到期", 150 * time.Second},
		{"原计划先到期", 450 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t)
				bot := f.documentBot(t, "补跑")
				f.writeMemoryFile(t, f.readDocument(t, bot, domain.MemoryDocument), "一条\n\n一条")
				first := time.Now().UTC().Add(time.Second)
				otherAt := first.Add(tc.offset)
				target := domain.ScheduleTarget{Kind: "memory", BotID: bot, AllowDuplicateRemoval: true}
				p := f.schedule(t, target, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5, At: &first})
				target.BotID = f.documentBot(t, "另一计划")
				other := f.schedule(t, target, domain.ScheduleRule{Kind: "once", At: &otherAt})
				time.Sleep(time.Second)
				old := domain.ScheduleRun{ID: "interrupted", ScheduleID: p.ID, Version: p.Version, Trigger: "scheduled",
					State: domain.ScheduleRunning, StartedAt: first, ScheduledAt: first}
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					next := first.Add(5 * time.Minute)
					p.LastSlot, p.NextAt = &first, &next
					if err := tx.UpdateSchedule(p); err != nil {
						return err
					}
					return tx.InsertScheduleRun(old, "scheduled:"+first.Format(time.RFC3339Nano))
				}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(25 * time.Minute)
				f = restartDirectFixture(t, f)
				synctest.Wait()
				runs, err := f.s.ScheduleRuns(f.ctx, p.ID, domain.PageQuery{})
				if err != nil || len(runs.Items) != 2 {
					t.Fatal(runs, err)
				}
				latest, skipped := runs.Items[0], runs.Items[1]
				if latest.State != domain.ScheduleSucceeded || !latest.ScheduledAt.Equal(first.Add(25*time.Minute)) || latest.RemovedCount != 1 || latest.Missed != 4 ||
					skipped.ID != old.ID || skipped.State != domain.ScheduleSkipped || skipped.FinishedAt == nil || skipped.RemovedCount != 0 {
					t.Fatalf("补跑未只执行最近一次 %+v", runs)
				}
				f.waitSchedule(t, other.ID, 1, domain.ScheduleSucceeded)
			})
		})
	}
}
