package platform_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestScheduledInspectionRestartKeepsPendingCharge(t *testing.T) {
	f, driver, target := inspectionFixture(t, "")
	inspectionTask(t, f, "此前未完成")
	choice := plannedInspection(t, f, target, "grant")
	p := f.schedule(t, choice, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
	run := f.runSchedule(t, p, "interrupted")
	at := time.Now().UTC()
	rate := budgetConfig().Rates[0]
	rate.Model = target.Model
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		in := domain.Inspection{ID: run.ID, GrantID: choice.GrantID, InspectionTarget: target, State: domain.InspectionRunning, StartedAt: at, ReservedUSD: .2}
		if err := tx.InsertInspection(in); err != nil {
			return err
		}
		return tx.ReserveBudget(domain.Turn{ID: in.ID, Scope: f.scope, MemberID: target.MemberID, CreatedAt: at}, rate, 200000)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		pending, err := r.PendingScheduleRuns()
		if err != nil || len(pending) != 0 {
			t.Fatal("已开始的巡检再次进入调度队列", pending, err)
		}
		running, err := r.RunningScheduledInspections()
		if err != nil || len(running) != 1 || running[0].InspectionID != run.ID {
			t.Fatal(running, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		reopenFixture(t, &f)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		got := f.waitSchedule(t, p.ID, 1, domain.ScheduleFailed)
		if got.ID != run.ID || got.InspectionID != run.ID || !strings.Contains(got.Reason, "核对费用") || driver.calls.Load() != 0 {
			t.Fatal(got, driver.calls.Load())
		}
		report, err := f.s.InspectionReport(f.ctx, got.InspectionID)
		if err != nil || report.Inspection.State != domain.InspectionFailed || !report.Inspection.PendingCharge || len(report.Suggestions) != 0 {
			t.Fatal(report, err)
		}
		budget, err := f.s.Budgets(f.ctx)
		if err != nil || len(budget.Pending) != 1 || budget.Pending[0].TurnID != run.ID || budget.Limits[0].ReservedUSD != .2 {
			t.Fatal(budget, err)
		}
		if replay := f.runSchedule(t, p, "interrupted"); replay.ID != run.ID || replay.State != domain.ScheduleFailed || replay.InspectionID != run.ID {
			t.Fatal(replay)
		}
	}
}

func TestScheduledInspectionInFlightRevokeAndOverlap(t *testing.T) {
	f, driver, target := inspectionFixture(t, "")
	inspectionTask(t, f, "核对失败记录")
	choice := plannedInspection(t, f, target, "grant")
	p := f.schedule(t, choice, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
	second, err := f.s.CreateSchedule(f.ctx, p.ScheduleInput, key("another-schedule"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := budgetConfig()
	cfg.Revision = 1
	cfg.Rates[0].Model = target.Model
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("one-at-a-time")); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	driver.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
		if err := req.Bind(domain.ProviderEvent{}); err != nil {
			return domain.InspectionModelReply{}, err
		}
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
			return domain.InspectionModelReply{}, ctx.Err()
		}
		<-ctx.Done()
		reply := inspectionReply(req)
		reply.Proposals = []domain.InspectionProposal{{Source: 1, Title: "已撤权", Reason: "不应保存"}}
		return reply, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	original := f.runSchedule(t, p, "first")
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("未启动受控巡检")
	}
	if manual := f.runSchedule(t, p, "again"); manual.ID != original.ID || manual.InspectionID != original.ID {
		t.Fatal(manual)
	}
	f.runSchedule(t, second, "other")
	overlap := f.waitSchedule(t, second.ID, 1, domain.ScheduleSkipped)
	if overlap.InspectionID != "" || driver.calls.Load() != 1 {
		t.Fatal("巡检占用了调度循环或重复调用了模型", overlap)
	}
	if _, err := f.s.RevokeInspection(f.ctx, choice.GrantID, key("stop")); err != nil {
		t.Fatal(err)
	}
	got := f.waitSchedule(t, p.ID, 1, domain.ScheduleFailed)
	if got.InspectionID != original.ID || got.Reason == "" {
		t.Fatal(got)
	}
	if state, err := f.s.Schedule(f.ctx, p.ID); err != nil || state.State != domain.SchedulePaused || state.ConsecutiveFailures != 0 || state.ActiveRunID != "" {
		t.Fatal(state, err)
	}
	report, err := f.s.InspectionReport(f.ctx, got.InspectionID)
	if err != nil || report.Inspection.ActualUSD == nil || *report.Inspection.ActualUSD != .01 || len(report.Suggestions) > 0 {
		t.Fatal(report, err)
	}
	inspectionSuggestions(t, f, "", 0)
}

func grantInspectionBot(t *testing.T, f fixture, target domain.InspectionTarget, i int) domain.ScheduleTarget {
	t.Helper()
	name := fmt.Sprintf("检查员%d", i)
	if i > 0 {
		bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: name, ProviderID: target.ProviderID, Model: &target.Model, Role: "核对任务"}, key("bot-"+name))
		if err != nil {
			t.Fatal(err)
		}
		member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("member-"+name))
		if err != nil {
			t.Fatal(err)
		}
		target.BotID, target.MemberID = bot.ID, member.ID
	}
	return plannedInspection(t, f, target, "grant-"+name)
}

func TestScheduledInspectionWaitsForCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, driver, target := inspectionFixture(t, "")
		inspectionTask(t, f, "核对本期进度")
		block := make(chan struct{})
		driver.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
			if err := req.Bind(domain.ProviderEvent{}); err != nil {
				return domain.InspectionModelReply{}, err
			}
			select {
			case <-block:
				return inspectionReply(req), nil
			case <-ctx.Done():
				return domain.InspectionModelReply{}, ctx.Err()
			}
		}
		at := time.Now().Add(time.Second).UTC()
		rule := domain.ScheduleRule{Kind: "once", At: &at}
		var plans []domain.Schedule
		for i := range 3 {
			choice := grantInspectionBot(t, f, target, i)
			plans = append(plans, f.schedule(t, choice, rule))
		}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		var waiting int
		for _, p := range plans {
			r := f.waitSchedule(t, p.ID, 1, domain.ScheduleRunning)
			if r.InspectionID == "" {
				waiting++
			}
		}
		if waiting != 1 || driver.calls.Load() != 2 {
			t.Fatalf("等候 %d，实际并发 %d", waiting, driver.calls.Load())
		}
		close(block)
		synctest.Wait()
		for _, p := range plans {
			r := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
			if r.InspectionID != r.ID || r.Trigger != "scheduled" || !r.ScheduledAt.Equal(at) {
				t.Fatal(r)
			}
		}
		if driver.calls.Load() != 3 {
			t.Fatal("未给每一份授权执行一次", driver.calls.Load())
		}
	})
}

func TestScheduledInspectionKeepsQueuePosition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, driver, target := inspectionFixture(t, "")
		inspectionTask(t, f, "核对周期计划")
		driver.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
			if err := req.Bind(domain.ProviderEvent{}); err != nil {
				return domain.InspectionModelReply{}, err
			}
			delay := time.Minute
			if driver.calls.Load() <= 2 {
				delay += 10 * time.Second
			}
			select {
			case <-time.After(delay):
				return inspectionReply(req), nil
			case <-ctx.Done():
				return domain.InspectionModelReply{}, ctx.Err()
			}
		}
		first := time.Now().UTC().Add(time.Second)
		var last domain.Schedule
		for i := range 5 {
			start := first.Add(time.Duration(i) * time.Second)
			choice := grantInspectionBot(t, f, target, i)
			last = f.schedule(t, choice, domain.ScheduleRule{Kind: "interval", At: &start, IntervalMinutes: 1})
		}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(6 * time.Second)
		synctest.Wait()
		waiting := f.waitSchedule(t, last.ID, 1, domain.ScheduleRunning)
		if waiting.InspectionID != "" || driver.calls.Load() != 2 {
			t.Fatal(waiting)
		}
		time.Sleep(127 * time.Second)
		synctest.Wait()
		got, err := f.s.ScheduleRuns(f.ctx, last.ID, domain.PageQuery{})
		if err != nil || len(got.Items) != 1 || got.Items[0].InspectionID != waiting.ID || got.Items[0].Missed != 2 ||
			!got.Items[0].StartedAt.Equal(waiting.StartedAt) || !got.Items[0].ScheduledAt.Equal(waiting.ScheduledAt.Add(2*time.Minute)) {
			t.Fatal("后续时点把等候中的巡检重排到了队尾", got, err)
		}
		report, err := f.s.InspectionReport(f.ctx, waiting.ID)
		if err != nil || report.Inspection.State != domain.InspectionRunning || report.Inspection.GrantID != last.Target.GrantID ||
			!report.Inspection.StartedAt.Equal(first.Add(130*time.Second)) || driver.calls.Load() != 6 {
			t.Fatal(report, err, driver.calls.Load())
		}
	})
}

type inspectionWriteFault struct {
	domain.Store
	stage  string
	writes atomic.Int32
}

type inspectionFaultTx struct {
	domain.Transaction
	fault *inspectionWriteFault
}

func (w *inspectionWriteFault) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return w.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(inspectionFaultTx{tx, w})
	})
}

func (tx inspectionFaultTx) ReserveBudget(turn domain.Turn, rate domain.BudgetRate, amount int64) error {
	if err := tx.Transaction.ReserveBudget(turn, rate, amount); err != nil {
		return err
	}
	if tx.fault.stage == "reserve" && tx.fault.writes.Add(1) == 1 {
		return domain.Unavailable
	}
	return nil
}

func (tx inspectionFaultTx) FinishInspection(in domain.Inspection, turn domain.Turn) error {
	if err := tx.Transaction.FinishInspection(in, turn); err != nil {
		return err
	}
	if tx.fault.stage == "finish" && tx.fault.writes.Add(1) <= 2 {
		return domain.Unavailable
	}
	return nil
}

func TestManualInspectionReleasesCapacityAfterWriteErrors(t *testing.T) {
	f, driver, target := inspectionFixture(t, "")
	inspectionTask(t, f, "手动与计划巡检共用授权")
	choice := plannedInspection(t, f, target, "grant")
	p := f.schedule(t, choice, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	db := &inspectionWriteFault{Store: f.db, stage: "finish"}
	service, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { service.Close() })
	f.s = service
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	manual, err := f.s.InspectProject(f.ctx, choice.GrantID, key("manual"))
	if err != nil || manual.State != domain.InspectionSucceeded || db.writes.Load() != 3 || driver.calls.Load() != 1 {
		t.Fatal(manual, err)
	}
	f.runSchedule(t, p, "plan")
	after := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
	if item := inspectionSuggestions(t, f, "", 1)[0]; item.FirstInspectionID != manual.ID || item.InspectionID != after.ID ||
		item.SeenCount != 2 || driver.calls.Load() != 2 {
		t.Fatal(item)
	}
}

func TestScheduledInspectionWriteRollback(t *testing.T) {
	for _, stage := range []string{"reserve", "finish"} {
		t.Run(stage, func(t *testing.T) {
			f, driver, target := inspectionFixture(t, "")
			inspectionTask(t, f, "核对流程")
			choice := plannedInspection(t, f, target, "grant")
			p := f.schedule(t, choice, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			db := &inspectionWriteFault{Store: f.db, stage: stage}
			service, err := platform.New(f.serviceConfig, db, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { service.Close() })
			f.s = service
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			first := f.runSchedule(t, p, "failed")
			want := domain.ScheduleFailed
			if stage == "finish" {
				want = domain.ScheduleSucceeded
			}
			end := f.waitSchedule(t, p.ID, 1, want)
			if db.writes.Load() == 0 || first.ID != end.ID || (want == domain.ScheduleFailed && end.Reason == "") {
				t.Fatal(end)
			}
			f = restartDirectFixture(t, f)
			if replay := f.runSchedule(t, p, "failed"); replay.ID != end.ID || replay.State != want {
				t.Fatal(replay)
			}
			list, err := f.s.Inspections(f.ctx, target.ProjectID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			paid := 0.0
			if stage == "reserve" {
				if len(list.Items) != 0 || end.InspectionID != "" || driver.calls.Load() != 0 {
					t.Fatal("预留失败仍发送资料或登记巡检", list, end)
				}
				inspectionSuggestions(t, f, "", 0)
			} else {
				paid = .01
				if len(list.Items) != 1 || end.InspectionID != first.ID || list.Items[0].State != domain.InspectionSucceeded || driver.calls.Load() != 1 || db.writes.Load() != 3 {
					t.Fatal("保存失败后重复调用或丢失原巡检", list, end)
				}
				if item := inspectionSuggestions(t, f, "", 1)[0]; item.SeenCount != 1 || item.InspectionID != first.ID {
					t.Fatal(item)
				}
			}
			budget, err := f.s.Budgets(f.ctx)
			if err != nil || budget.Limits[0].ReservedUSD != 0 || budget.Limits[0].ActualUSD != paid {
				t.Fatal(budget, err)
			}
		})
	}
}
