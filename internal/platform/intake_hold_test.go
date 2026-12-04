package platform_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestHoldWorkStructuredMentionDeliversWithoutAdmittingWork(t *testing.T) {
	f := newFixture(t)
	owner, other := f.member(t, "负责人", domain.Permanent), f.member(t, "旁听者", domain.Permanent)
	goal := f.message(t, domain.MessageInput{Content: "目标：校验导出表头", Routing: domain.RoutePublic}, key("hold goal")).Message
	content := "先不要执行。@旁听者 只是正文里的名字。"
	in := domain.MessageInput{ThreadID: goal.ThreadID, Content: content, Routing: domain.RouteDefault, RecipientMemberIDs: []domain.ID{owner.ID, owner.ID}}
	spec := fixtureRouteSpec{Intent: routeproposal.HoldWork, Goal: "暂停已讨论的工作"}
	held := f.routedMessage(t, in, key("held with mention"), spec)
	retry := f.routedMessage(t, in, key("held with mention"), spec)
	if len(held.Deliveries) != 1 || len(retry.Deliveries) != 1 {
		t.Fatalf("explicit and retried mention produced %d and %d deliveries, want one durable delivery", len(held.Deliveries), len(retry.Deliveries))
	}
	delivery := held.Deliveries[0]
	if held.Message.ID != retry.Message.ID || delivery.ID != retry.Deliveries[0].ID || delivery.MessageID != held.Message.ID || delivery.RecipientMemberID != owner.ID {
		t.Error("the stable recipient, message or delivery was lost on retry")
	}
	if held.Task != nil || held.Decision != nil {
		t.Error("a request to hold admitted work or opened a decision")
	}
	in.RecipientMemberIDs, in.Routing = nil, domain.RouteDefault
	unaddressed := f.routedMessage(t, in, key("held without mention"), spec)
	in.RecipientMemberIDs, in.Routing = []domain.ID{owner.ID}, domain.RoutePublic
	public := f.message(t, in, key("public with mention"))
	for _, m := range []domain.MessageResult{unaddressed, public} {
		if m.Message.ID == "" || len(m.Deliveries) != 0 || m.Task != nil || m.Decision != nil {
			t.Error("a visible hold without a directed route had delivery or work effects")
		}
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		persisted, err := r.Delivery(goal.Scope, delivery.ID)
		if err == nil && (persisted.State != domain.DeliveryQueued || persisted.AckedAt != nil || persisted.RecipientMemberID != owner.ID) {
			t.Error("the persisted delivery did not retain the selected member and queued state")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, content) {
		t.Error("the selected recipient did not receive the hold message")
	}
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, goal.Scope, owner.ID, domain.PageQuery{})
		return err == nil && len(runs.Items) == 1 && runs.Items[0].DeliveryID == delivery.ID && runs.Items[0].State == domain.RunSucceeded
	})
	runs, err := f.s.AgentRuns(f.ctx, goal.Scope, other.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Errorf("the member named in the body received %d runs, error=%v", len(runs.Items), err)
	}
	tasks, err := f.s.Tasks(f.ctx, goal.Scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Errorf("hold persisted %d tasks, error=%v", len(tasks.Items), err)
	}
	decisions, err := f.s.PendingDecisions(f.ctx, goal.Scope, domain.PageQuery{})
	if err != nil || len(decisions.Items) != 0 {
		t.Errorf("hold persisted %d decisions, error=%v", len(decisions.Items), err)
	}
}

func TestHeldDiscussionRepliesDoNotAdmitInvestigation(t *testing.T) {
	for _, tc := range []struct {
		mode, hold   string
		intent       routeproposal.Intent
		modelSpeaker bool
	}{
		{"member tool", "先不要执行。我们先讨论只有表头的现象。", routeproposal.HoldWork, false},
		{"provider receipt", "先不要执行。我们先讨论只有表头的现象。", routeproposal.HoldWork, false},
		{"discussion relay", "先不要执行。我们先讨论只有表头的现象。", routeproposal.HoldWork, false},
		{"member tool", "只讨论导出只有表头，先不要执行。", routeproposal.DiscussOnly, false},
		{"provider receipt", "只讨论导出只有表头。", routeproposal.DiscussOnly, false},
		{"discussion relay", "只讨论导出只有表头，先不要执行。", routeproposal.DiscussOnly, false},
		{"provider receipt", "请核对只有表头的描述，只引用群消息。", routeproposal.DiscussOnly, false},
		{"provider receipt", "大家讨论下为什么只有表头，先别执行。", routeproposal.HoldWork, true},
	} {
		t.Run(tc.mode+"/"+tc.hold, func(t *testing.T) {
			mode, hold := tc.mode, tc.hold
			f := newFixture(t)
			reporter, worker := f.member(t, "讨论成员", domain.Permanent), f.member(t, "调查负责人", domain.Permanent)
			responder := reporter
			if mode == "discussion relay" {
				responder = f.member(t, "受邀讨论成员", domain.Permanent)
			}
			grant := writeGrant(t, f, worker.ID, "investigation directory")
			topic := f.publicTopicMessage(t, "新话题：导出表头", "导出表头", "hold topic").Message
			if _, err := f.s.SavePolicy(f.ctx, topic.Scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, MaxInviteHops: 1, DiscussionBudget: 1,
				Investigation: &domain.InvestigationRule{Keywords: []string{"只有表头"}, MemberID: worker.ID, ReadGrantIDs: []domain.ID{grant.ID}}}, key("investigation rule")); err != nil {
				t.Fatal(err)
			}
			const reply = "收到，先不调查‘只有表头’。"
			result := make(chan error, 1)
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return receipt, err
				}
				if id.Scope != topic.Scope || id.TaskID != "" {
					return receipt, errors.New("unexpected actor on held discussion")
				}
				if mode == "discussion relay" && id.MemberID == reporter.ID {
					_, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("invite peer").PayloadSHA256,
						Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "invite peer"}, Content: "可以先交换已知情况吗？",
							RecipientMemberIDs: []domain.ID{responder.ID}}})
					if err != nil {
						result <- err
					}
					return receipt, err
				}
				if id.MemberID != responder.ID {
					return receipt, errors.New("unexpected respondent on held discussion")
				}
				if mode == "member tool" {
					_, err = f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("hold reply").PayloadSHA256,
						Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "hold reply"}, Content: reply}})
				} else {
					receipt.Text = reply
				}
				result <- err
				return receipt, err
			}
			in := domain.MessageInput{ThreadID: topic.ThreadID, Content: hold, Routing: domain.RouteDefault, RecipientMemberIDs: []domain.ID{reporter.ID}}
			spec := fixtureRouteSpec{Intent: tc.intent}
			if tc.modelSpeaker {
				if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
					t.Fatal(err)
				}
				in.RecipientMemberIDs = nil
				spec.SpeakerNames = []string{reporter.Name}
			}
			held := f.routedMessage(t, in, key("hold with discussion"), spec)
			if held.Task != nil || held.Decision != nil || len(held.Deliveries) != 1 || held.Deliveries[0].RecipientMemberID != reporter.ID {
				t.Fatalf("hold did not deliver a discussion to the selected member: route=%+v, result=%+v", held.Message.Route, held)
			}
			if tc.modelSpeaker {
				reopenFixture(t, &f)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				blocked, err := r.InvestigationSourceBlocked(topic.Scope, topic.ID, topic)
				if err == nil && blocked != (tc.intent == routeproposal.HoldWork) {
					t.Errorf("intent %s persisted investigation hold = %t", tc.intent, blocked)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			if got := runInput(t, nextRun(t, f.p)); got != hold {
				t.Fatalf("selected reporter received %q, want the hold message", got)
			}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("reporter did not reply from its bound turn")
			}
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, topic.Scope, reporter.ID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 1 && runs.Items[0].DeliveryID == held.Deliveries[0].ID && runs.Items[0].State == domain.RunSucceeded
			})
			if mode == "discussion relay" {
				waitFor(t, func() bool {
					runs, err := f.s.AgentRuns(f.ctx, topic.Scope, responder.ID, domain.PageQuery{})
					return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
				})
			}
			history, err := f.s.History(f.ctx, topic.Scope, domain.HistoryQuery{Text: reply})
			if err != nil || len(history.Items) != 1 || history.Items[0].SenderID != responder.ID {
				t.Errorf("held discussion lost the reporter's reply: %v", err)
			}
			tasks, err := f.s.Tasks(f.ctx, topic.Scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 0 {
				t.Errorf("reply to a hold admitted %d investigations: %v", len(tasks.Items), err)
			}
			runs, err := f.s.AgentRuns(f.ctx, topic.Scope, worker.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 0 {
				t.Errorf("reply to a hold launched %d investigation runs: %v", len(runs.Items), err)
			}
		})
	}
}
