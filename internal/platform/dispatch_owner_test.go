package platform_test

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBackgroundDispatchOwnerSelection(t *testing.T) {
	f := newFixture(t)
	coordinator := f.member(t, "协调者", domain.Permanent)
	owner := f.member(t, "负责人", domain.Permanent)
	peer := f.member(t, "另一位负责人", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, CoordinatorMemberID: coordinator.ID}, key("dispatch policy")); err != nil {
		t.Fatal(err)
	}

	topic := func(title string) domain.Scope {
		return f.message(t, domain.MessageInput{Content: "新话题：" + title, Routing: domain.RoutePublic}, key(title)).Message.Scope
	}
	assigned := func(scope domain.Scope, title string, worker domain.Member, submitted bool) domain.Task {
		t.Helper()
		task, err := f.s.CreateTask(f.ctx, scope, domain.TaskInput{Title: title, Acceptance: "核对交付", AssigneeMemberID: worker.ID}, key(title))
		if err != nil {
			t.Fatal(err)
		}
		attempt := sliceAssign(t, f, task, worker, submitted)
		if submitted {
			if _, err := f.s.Submit(f.ctx, scope, task.ID, domain.SubmissionInput{AttemptID: attempt.ID, Summary: "已交付"}, key("submit "+title)); err != nil {
				t.Fatal(err)
			}
		}
		return task
	}

	same := topic("同一个负责人")
	assigned(same, "核对原数据", owner, false)
	assigned(same, "核对对照数据", owner, false)

	submitted := topic("提交待验收")
	assigned(submitted, "记录交付", owner, true)

	ambiguous := topic("两个负责人")
	assigned(ambiguous, "整理上半部分", owner, false)
	assigned(ambiguous, "整理下半部分", peer, false)

	linked := topic("引用其他话题")
	ref := assigned(topic("原任务话题"), "核对被引用的交付", owner, false)

	stale := topic("授权代次已变")
	previous := assigned(stale, "等待重新分派", owner, false)
	at := time.Now().UTC()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if err := tx.LinkTask(linked, ref.ID, at); err != nil {
			return err
		}
		return tx.InsertMandate(domain.Mandate{ID: previous.ID + "-newer", Scope: stale, TaskID: previous.ID, TaskRevision: previous.Revision,
			AuthorityGeneration: 2, AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: previous.Title, Acceptance: previous.Acceptance,
			AssigneeMemberID: peer.ID, Status: domain.MandateActive, CreatedAt: at})
	}); err != nil {
		t.Fatal(err)
	}

	main := f.message(t, domain.MessageInput{Content: "下午好", Routing: domain.RoutePublic}, key("main timeline")).Message.Scope
	assigned(main, "主时间线任务", owner, false)

	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		scope domain.Scope
		want  domain.ID
	}{
		{"same owner", same, owner.ID},
		{"submitted task", submitted, owner.ID},
		{"distinct owners", ambiguous, coordinator.ID},
		{"reference to another scope", linked, coordinator.ID},
		{"assignment bound to a prior generation", stale, coordinator.ID},
		{"main channel", main, coordinator.ID},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := f.message(t, domain.MessageInput{ThreadID: test.scope.ThreadID, Content: "这个现在进展如何？"}, key(test.name))
			if len(message.Deliveries) != 0 || message.Task != nil || message.Decision != nil {
				t.Fatalf("ordinary message did not use background dispatch: %+v", message)
			}
			var run domain.AgentRun
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, test.scope, "", domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				if len(runs.Items) == 0 || runs.Items[0].State != domain.RunSucceeded {
					return false
				}
				if len(runs.Items) != 1 {
					t.Fatalf("got %d runs for one ordinary message", len(runs.Items))
				}
				run = runs.Items[0]
				return true
			})
			if run.MemberID != test.want || run.Trigger == nil || run.Trigger.ID != message.Message.ID || run.Attempt != nil {
				t.Errorf("routed to %q, want %q and a discussion triggered by %q", run.MemberID, test.want, message.Message.ID)
			}
		})
	}
}
