package platform_test

import (
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTaskProgressUsesChannelChatWithoutDispatchingWork(t *testing.T) {
	f := newFixture(t)
	defaultMember := f.member(t, "默认接话成员", domain.Permanent)
	owner := f.member(t, "任务负责人", domain.Permanent)
	peer := f.member(t, "另一位负责人", domain.Permanent)
	setChatDefault(t, f, defaultMember.ID, "chat default")

	assigned := func(title string, worker domain.Member, submitted bool) domain.Task {
		t.Helper()
		task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: title, Acceptance: "核对交付"}, key(title))
		if err != nil {
			t.Fatal(err)
		}
		attempt := sliceAssign(t, f, task, worker, submitted)
		if submitted {
			if _, err := f.s.Submit(f.ctx, f.scope, task.ID, domain.SubmissionInput{AttemptID: attempt.ID, Summary: "已交付"}, key("submit "+title)); err != nil {
				t.Fatal(err)
			}
		}
		return task
	}

	open := assigned("核对原数据", owner, false)
	assigned("核对对照数据", owner, false)
	submitted := assigned("记录待验收的交付", owner, true)
	assigned("整理无关的告警", peer, false)
	stale := assigned("等待重新分派", owner, false)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertMandate(domain.Mandate{ID: stale.ID + "-newer", Scope: f.scope, TaskID: stale.ID, TaskRevision: stale.Revision,
			AuthorityGeneration: 2, AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: stale.Title, Acceptance: stale.Acceptance,
			AssigneeMemberID: peer.ID, Status: domain.MandateActive, CreatedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	other := f.fixtureChannel(t, "另一个频道", "another channel")
	foreign, err := f.s.CreateTask(f.ctx, other, domain.TaskInput{Title: "核对不可跨群查看的交付", Acceptance: "核对交付"}, key("foreign task"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{TaskID: foreign.ID, Content: "这个进展如何？"},
		key("foreign task reference")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("foreign task reference returned %v, want not found", err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name       string
		task       domain.ID
		recipients []domain.ID
		want       domain.ID
	}{
		{"open task", open.ID, nil, defaultMember.ID},
		{"submitted task", submitted.ID, nil, defaultMember.ID},
		{"distinct owners", "", nil, defaultMember.ID},
		{"assignment bound to a prior generation", stale.ID, nil, defaultMember.ID},
		{"explicit recipient", open.ID, []domain.ID{owner.ID}, owner.ID},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := f.message(t, domain.MessageInput{TaskID: test.task, RecipientMemberIDs: test.recipients, Content: "这个现在进展如何？"}, key(test.name))
			if message.Message.Route == nil || message.Message.Route.Status != domain.MessageRoutePending ||
				len(message.Deliveries) != 0 || message.Task != nil || message.Decision != nil {
				t.Fatalf("progress message did not persist before dispatch: %+v", message)
			}
			var run domain.AgentRun
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, f.scope, "", domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				for _, item := range runs.Items {
					if item.Trigger != nil && item.Trigger.ID == message.Message.ID {
						if run.ID != "" && item.ID != run.ID {
							t.Fatalf("progress message triggered two runs: %+v and %+v", run, item)
						}
						run = item
					}
				}
				return run.State == domain.RunSucceeded
			})
			if run.MemberID != test.want || run.TaskID != "" || run.Attempt != nil || run.Trigger.TaskID != test.task {
				t.Errorf("progress message should have triggered a chat run with %q: %+v", test.want, run)
			}
		})
	}
}
