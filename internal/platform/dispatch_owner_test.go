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

	assigned := func(title string, worker domain.Member) domain.Task {
		t.Helper()
		task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: title}, key(title))
		if err != nil {
			t.Fatal(err)
		}
		sliceAssign(t, f, task, worker, false)
		return task
	}

	open := assigned("核对原数据", owner)
	assigned("核对对照数据", owner)
	finished := assigned("核对存档数据", owner)
	attempt, err := f.s.StartAttempt(f.ctx, f.scope, finished.ID, domain.AttemptInput{}, key("start work"))
	if err != nil {
		t.Fatal(err)
	}
	assigned("整理无关的告警", peer)
	stale := assigned("等待重新分派", owner)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertMandate(domain.Mandate{ID: stale.ID + "-newer", Scope: f.scope, TaskID: stale.ID, TaskRevision: stale.Revision,
			AuthorityGeneration: 2, AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: stale.Title, Requirement: stale.Requirement,
			AssigneeMemberID: peer.ID, Status: domain.MandateActive, CreatedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	other := f.fixtureChannel(t, "另一个频道", "another channel")
	foreign, err := f.s.CreateTask(f.ctx, other, domain.TaskInput{Title: "核对其他频道的数据"}, key("foreign task"))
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
	run := waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	current, err := f.s.Task(f.ctx, f.scope, finished.ID)
	if err != nil || current.Status != domain.TaskCompleted || current.CompletedAttemptID != attempt.ID ||
		run.Attempt == nil || run.Attempt.ID != attempt.ID {
		t.Fatalf("进展查询缺少已完成任务的真实回执 %v", err)
	}
	for _, test := range []struct {
		name       string
		task       domain.ID
		recipients []domain.ID
		want       domain.ID
	}{
		{"open task", open.ID, nil, defaultMember.ID},
		{"completed task", finished.ID, nil, defaultMember.ID},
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
