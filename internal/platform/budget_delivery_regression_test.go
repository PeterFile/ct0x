package platform_test

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func collaborationBudgetRuns(t *testing.T, f fixture) func(domain.ID, domain.ID) budgetedDiscussionRun {
	ready := budgetedDiscussionProvider(f)
	var pending []budgetedDiscussionRun
	return func(member, task domain.ID) budgetedDiscussionRun {
		t.Helper()
		timer := time.NewTimer(12 * time.Second)
		defer timer.Stop()
		for {
			for i, r := range pending {
				if (member == "" || r.id.MemberID == member) && (task == "*" || r.id.TaskID == task) {
					pending = slices.Delete(pending, i, i+1)
					return r
				}
			}
			select {
			case r := <-ready:
				pending = append(pending, r)
			case <-timer.C:
				t.Fatalf("missing run for member=%s task=%s", member, task)
			}
		}
	}
}

func TestCoordinatorSplitDoesNotTripPeerPairBudget(t *testing.T) {
	for _, phase := range []string{"active", "queued"} {
		t.Run(phase, func(t *testing.T) {
			f := newFixture(t)
			f.serviceConfig.MaxActive = 4
			if phase == "queued" {
				f.serviceConfig.MaxActive = 1
			}
			reopenFixture(t, &f)
			admin := f.member(t, "项目统筹", domain.Permanent)
			dev := f.member(t, "研发负责人", domain.Permanent)
			designer := f.member(t, "交互设计", domain.Permanent)
			qa := f.member(t, "质量保障", domain.Permanent)
			if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
				Enabled: true, AllowPreparation: true, CoordinatorMemberID: admin.ID,
				MaxInviteHops: 2, DiscussionBudget: 4,
			}, key("r25-policy-"+phase)); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &admin.ID}, key("r25-default-"+phase)); err != nil {
				t.Fatal(err)
			}
			waitRun := collaborationBudgetRuns(t, f)
			rootMsg := f.message(t, domain.MessageInput{Content: "请完成结算页改造，需要前端研发、设计和测试协作"}, key("r25-root-"+phase)).Message
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			chat := waitRun(admin.ID, "")
			assign := func(keyText, title string, assignee domain.ID) domain.MessageResult {
				t.Helper()
				in := domain.ToolCreateTaskInput{
					ToolWrite: domain.ToolWrite{IdempotencyKey: keyText}, SourceMessageID: rootMsg.ID,
					AssigneeMemberID: assignee, Title: title,
				}
				out, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{
					Name: domain.ToolCreateTask, Input: in, PayloadSHA256: key(keyText).PayloadSHA256,
				})
				if err != nil {
					t.Fatal(err)
				}
				return out.(domain.MessageResult)
			}
			task := assign("main", "结算页主改造", dev.ID).Task
			if task == nil {
				t.Fatal("missing main task")
			}
			var devWork budgetedDiscussionRun
			if phase == "active" {
				devWork = waitRun(dev.ID, task.ID)
			}
			designSplit := assign("design", "输出结算页设计规范", designer.ID)
			if designSplit.Delegation == nil {
				t.Fatalf("missing designer split: %+v", designSplit)
			}
			qaSplit := assign("qa", "编写结算页测试清单", qa.ID)
			if qaSplit.Delegation == nil {
				t.Fatalf("missing qa split: %+v", qaSplit)
			}
			chat.finish <- "已完成分工"
			if phase == "queued" {
				devWork = waitRun(dev.ID, task.ID)
			}

			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				usage, err := r.RootBudgetUsage(f.scope, rootMsg.ID, dev.ID, designer.ID, time.Now().UTC())
				if err != nil {
					return err
				}
				if usage.DirectedWakeups != 0 || usage.PairWakeups != 0 {
					t.Fatalf("coordinator initial split misattributed to peer budget: %+v", usage)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			ds, err := f.s.Delegations(f.ctx, f.scope, task.ID, domain.PageQuery{})
			if err != nil || len(ds.Items) != 2 {
				t.Fatalf("expected 2 delegations, got %+v %v", ds, err)
			}
			byMember := make(map[domain.ID]domain.ID, 2)
			for _, item := range ds.Items {
				byMember[item.DelegateMemberID] = item.ID
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					activity, err := r.RootBudgetActivity(f.scope, item.DeliveryID)
					if err != nil {
						return err
					}
					if activity.ActorID != admin.ID || activity.RecipientID != item.DelegateMemberID ||
						activity.Directed || activity.DelegationDepth != 1 || activity.RootMessageID != rootMsg.ID {
						t.Fatalf("wrong split origin: %+v", activity)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			handback := func(r budgetedDiscussionRun) {
				t.Helper()
				k := "hb-" + string(r.id.MemberID)
				hb := domain.ToolHandbackInput{
					ToolWrite: domain.ToolWrite{IdempotencyKey: k}, TaskID: task.ID,
					DelegationID: byMember[r.id.MemberID], HandbackInput: domain.HandbackInput{Report: "已交付"},
				}
				if _, err := f.s.CallMemberTool(f.ctx, r.id, domain.MemberCall{
					Name: domain.ToolHandbackWork, Input: hb, PayloadSHA256: key(k).PayloadSHA256,
				}); err != nil {
					t.Fatal(err)
				}
				r.finish <- "已交回"
			}
			var designWork budgetedDiscussionRun
			var expectedDiscussionTask domain.ID
			expectedStatus := domain.DeliveryOutcomeDelivered
			if phase == "active" {
				designWork = waitRun(designer.ID, task.ID)
				expectedDiscussionTask = task.ID
				expectedStatus = domain.DeliveryOutcomeQueued
			}
			devToDesigner := mustBudgetedDiscussionPost(t, f, devWork, "dev-to-designer", "请确认按钮圆角和错误态间距", designer.ID)
			if len(devToDesigner.Deliveries) != 1 || devToDesigner.Deliveries[0].RecipientMemberID != designer.ID {
				t.Fatalf("owner -> designer message failed: %+v", devToDesigner)
			}
			if len(devToDesigner.DeliveryOutcomes) != 1 || devToDesigner.DeliveryOutcomes[0].Status != expectedStatus {
				t.Fatalf("owner -> designer missing delivered outcome: %+v", devToDesigner)
			}
			if phase == "queued" {
				devWork.finish <- "已发出设计确认并等待协作"
				for range 2 {
					r := waitRun("", "*")
					if r.id.TaskID != task.ID {
						t.Fatalf("expected delegation run first in queued phase, got %+v", r.id)
					}
					handback(r)
				}
			} else {
				handback(designWork)
			}
			designerDiscuss := waitRun(designer.ID, expectedDiscussionTask)
			designerToDev := mustBudgetedDiscussionPost(t, f, designerDiscuss, "designer-to-dev", "圆角统一 8px，错误态间距 12px", dev.ID)
			if len(designerToDev.Deliveries) != 1 || designerToDev.Deliveries[0].RecipientMemberID != dev.ID {
				t.Fatalf("designer -> owner reply hit premature budget/circuit stop: %+v", designerToDev)
			}
			if len(designerToDev.DeliveryOutcomes) != 1 || designerToDev.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered {
				t.Fatalf("designer -> owner reply missing delivered outcome: %+v", designerToDev)
			}
			designerDiscuss.finish <- ""
			if phase == "queued" {
				r := waitRun(dev.ID, "*")
				if r.id.TaskID == task.ID {
					r.finish <- "暂缓汇总"
					r = waitRun(dev.ID, "")
				}
				r.finish <- "已收到规范"
				return
			}
			devDiscuss := waitRun(dev.ID, "")
			devDiscuss.finish <- "已收到规范"
			devWork.finish <- "继续等待分工回交"
			handback(waitRun(qa.ID, task.ID))
			summary := waitRun(dev.ID, task.ID)
			final := domain.ToolHandbackInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "final-complete"}, TaskID: task.ID,
				HandbackInput: domain.HandbackInput{Outcome: domain.TaskCompleted, Report: "联调验证完成"},
			}
			if _, err := f.s.CallMemberTool(f.ctx, summary.id, domain.MemberCall{
				Name: domain.ToolHandbackWork, Input: final, PayloadSHA256: key("final-complete").PayloadSHA256,
			}); err != nil {
				t.Fatal(err)
			}
			summary.finish <- "已交付"
			waitRun(admin.ID, "").finish <- "核对完成"
			waitFor(t, func() bool {
				d, err := f.s.Task(f.ctx, f.scope, task.ID)
				return err == nil && d.Status == domain.TaskCompleted
			})
		})
	}
}

func TestGenuinePeerLoopStillTripsBudgetAndCircuitBreaker(t *testing.T) {
	f := newFixture(t)
	f.serviceConfig.MaxActive = 4
	reopenFixture(t, &f)
	dev := f.member(t, "研发", domain.Permanent)
	designer := f.member(t, "设计", domain.Permanent)
	qa := f.member(t, "测试", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Enabled: true, AllowPreparation: true, MaxInviteHops: 2, DiscussionBudget: 8, CoordinatorMemberID: dev.ID,
	}, key("loop-policy")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &dev.ID}, key("loop-default")); err != nil {
		t.Fatal(err)
	}
	waitRun := collaborationBudgetRuns(t, f)
	root := f.message(t, domain.MessageInput{Content: "请修复登录校验并核对设计规范"}, key("loop-root")).Message
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	chat := waitRun(dev.ID, "")
	m1, err := budgetedDiscussionPost(f, chat.id, "hop1", "第一轮询问设计", designer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(m1.Deliveries) != 1 || len(m1.DeliveryOutcomes) != 1 || m1.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered {
		t.Fatalf("first pair wake failed: %+v", m1)
	}
	createOut, err := f.s.CallMemberTool(f.ctx, chat.id, domain.MemberCall{
		Name: domain.ToolCreateTask, PayloadSHA256: key("loop-task").PayloadSHA256,
		Input: domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "loop-task"}, SourceMessageID: root.ID, Title: "修复登录校验"},
	})
	if err != nil {
		t.Fatal(err)
	}
	task := createOut.(domain.MessageResult).Task
	chat.finish <- "已建任务"

	work := waitRun(dev.ID, task.ID)
	delOut, err := f.s.CallMemberTool(f.ctx, work.id, domain.MemberCall{
		Name: domain.ToolDelegateWork, PayloadSHA256: key("loop-del1").PayloadSHA256,
		Input: domain.ToolDelegateInput{
			ToolWrite:       domain.ToolWrite{IdempotencyKey: "loop-del1"},
			TaskID:          task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: designer.ID, Question: "再次委派设计核对"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if delOut.(domain.WorkDelegation).Status != "active" {
		t.Fatalf("second pair wake (delegation) should still succeed: %+v", delOut)
	}

	m3, err := budgetedDiscussionPost(f, work.id, "hop3-loop", "第三次继续互派给设计并抄送测试", designer.ID, qa.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(m3.Deliveries) != 0 {
		t.Fatalf("genuine peer loop was not stopped: %+v", m3)
	}
	if len(m3.DeliveryOutcomes) != 2 {
		t.Fatalf("expected 2 outcomes for [designer, qa], got %+v", m3.DeliveryOutcomes)
	}
	if m3.DeliveryOutcomes[0].RecipientMemberID != designer.ID ||
		m3.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeBudgetExhausted ||
		!strings.Contains(m3.DeliveryOutcomes[0].Reason, "互派次数已达上限") {
		t.Fatalf("expected pair budget_exhausted for designer, got %+v", m3.DeliveryOutcomes[0])
	}
	if m3.DeliveryOutcomes[1].RecipientMemberID != qa.ID ||
		m3.DeliveryOutcomes[1].Status != domain.DeliveryOutcomeCircuitOpen ||
		m3.DeliveryOutcomes[1].Reason == "" {
		t.Fatalf("expected circuit_open for qa after breaker tripped, got %+v", m3.DeliveryOutcomes[1])
	}
	if m3.DeliveryNotice == "" {
		t.Fatalf("missing DeliveryNotice when peer loop stopped: %+v", m3)
	}
	work.finish <- ""
}

func TestDeliveryOutcomesZeroSilentFailures(t *testing.T) {
	t.Run("duplicate_in_turn_partial_budget_hop_limit_and_repeated", func(t *testing.T) {
		f := newFixture(t)
		a := f.member(t, "成员甲", domain.Permanent)
		b := f.member(t, "成员乙", domain.Permanent)
		c := f.member(t, "成员丙", domain.Permanent)
		d := f.member(t, "成员丁", domain.Permanent)
		budgetedDiscussionChannel(t, f, 3)
		ready := budgetedDiscussionProvider(f)
		f.message(t, domain.MessageInput{Content: "核对多方协作", RecipientMemberIDs: []domain.ID{a.ID}}, key("root"))
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}

		runA := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
		first := mustBudgetedDiscussionPost(t, f, runA, "first-fanout", "请乙和丙分别评估", b.ID, c.ID)
		if len(first.Deliveries) != 2 || len(first.DeliveryOutcomes) != 2 || first.DeliveryNotice != "" {
			t.Fatalf("multi-recipient delivery outcomes wrong: %+v", first)
		}
		for i, wantID := range []domain.ID{b.ID, c.ID} {
			if first.DeliveryOutcomes[i].RecipientMemberID != wantID || first.DeliveryOutcomes[i].Status != domain.DeliveryOutcomeDelivered || first.DeliveryOutcomes[i].DeliveryID == "" {
				t.Fatalf("outcome[%d] = %+v, want delivered for %s", i, first.DeliveryOutcomes[i], wantID)
			}
		}

		dup := mustBudgetedDiscussionPost(t, f, runA, "second-in-same-turn", "再顺便问一下丁", d.ID)
		if len(dup.Deliveries) != 0 || len(dup.DeliveryOutcomes) != 1 ||
			dup.DeliveryOutcomes[0].RecipientMemberID != d.ID ||
			dup.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDuplicateInTurn ||
			dup.DeliveryOutcomes[0].Reason == "" || dup.DeliveryNotice == "" {
			t.Fatalf("duplicate_in_turn missing explicit outcome: %+v", dup)
		}
		runA.finish <- ""

		runs := takeBudgetedDiscussionRuns(t, ready, f.scope, b, c)
		repeated := mustBudgetedDiscussionPost(t, f, runs[b.ID], "repeat-body", "  请乙和丙分别评估  ", d.ID)
		if len(repeated.Deliveries) != 0 || len(repeated.DeliveryOutcomes) != 1 ||
			repeated.DeliveryOutcomes[0].RecipientMemberID != d.ID ||
			repeated.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeRepeated ||
			repeated.DeliveryOutcomes[0].Reason == "" || repeated.DeliveryNotice == "" {
			t.Fatalf("repeated fingerprint missing explicit outcome: %+v", repeated)
		}
		if _, err := budgetedDiscussionPost(f, runs[b.ID].id, "dup-in-open-discussion", "再发一次", d.ID); err == nil {
			t.Fatal("second send_message in openDiscussion should be rejected explicitly")
		}
		runs[b.ID].finish <- ""

		partial := mustBudgetedDiscussionPost(t, f, runs[c.ID], "partial-budget", "剩余额度只够唤醒一人", d.ID, a.ID)
		if len(partial.Deliveries) != 1 || partial.Deliveries[0].RecipientMemberID != d.ID {
			t.Fatalf("partial delivery count wrong: %+v", partial)
		}
		if len(partial.DeliveryOutcomes) != 2 ||
			partial.DeliveryOutcomes[0].RecipientMemberID != d.ID || partial.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered ||
			partial.DeliveryOutcomes[1].RecipientMemberID != a.ID || partial.DeliveryOutcomes[1].Status != domain.DeliveryOutcomeBudgetExhausted ||
			partial.DeliveryOutcomes[1].Reason == "" || partial.DeliveryNotice == "" {
			t.Fatalf("partial delivery outcomes wrong: %+v", partial)
		}
		runs[c.ID].finish <- ""

		runD := takeBudgetedDiscussionRuns(t, ready, f.scope, d)[d.ID]
		hopExceeded := mustBudgetedDiscussionPost(t, f, runD, "hop-limit", "继续接力到第三跳", a.ID)
		if len(hopExceeded.Deliveries) != 0 || len(hopExceeded.DeliveryOutcomes) != 1 ||
			hopExceeded.DeliveryOutcomes[0].RecipientMemberID != a.ID ||
			hopExceeded.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeHopLimit ||
			hopExceeded.DeliveryOutcomes[0].Reason == "" || hopExceeded.DeliveryNotice == "" {
			t.Fatalf("hop_limit missing explicit outcome: %+v", hopExceeded)
		}
		runD.finish <- ""
	})

	t.Run("user_routing_partial_and_unavailable_and_budget_truncation", func(t *testing.T) {
		f := newFixture(t)
		a := f.member(t, "成员甲", domain.Permanent)
		b := f.member(t, "成员乙", domain.Permanent)
		offline, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "离线成员", ProviderID: "absent"}, key("offline"))
		if err != nil {
			t.Fatal(err)
		}
		budgetedDiscussionChannel(t, f, 1)

		partialUnavailable := f.routedMessage(t, domain.MessageInput{
			Content: "核对字段映射", RecipientMemberIDs: []domain.ID{a.ID, offline.ID},
		}, key("partial-unavailable"), fixtureRouteSpec{})
		if partialUnavailable.Message.Route == nil || partialUnavailable.Message.Route.Status != domain.MessageRouteResolved ||
			partialUnavailable.Message.Route.Detail == "" {
			t.Fatalf("partial unavailable route missing detail: %+v", partialUnavailable.Message.Route)
		}
		if len(partialUnavailable.Message.Route.DeliveryOutcomes) != 2 {
			t.Fatalf("expected 2 route outcomes, got %+v", partialUnavailable.Message.Route.DeliveryOutcomes)
		}
		if !slices.ContainsFunc(partialUnavailable.Message.Route.DeliveryOutcomes, func(o domain.RecipientDeliveryOutcome) bool {
			return o.RecipientMemberID == a.ID && o.Status == domain.DeliveryOutcomeDelivered && o.DeliveryID != ""
		}) || !slices.ContainsFunc(partialUnavailable.Message.Route.DeliveryOutcomes, func(o domain.RecipientDeliveryOutcome) bool {
			return o.RecipientMemberID == offline.ID && o.Status == domain.DeliveryOutcomeRecipientUnavailable && o.Reason != ""
		}) {
			t.Fatalf("unexpected partial unavailable outcomes: %+v", partialUnavailable.Message.Route.DeliveryOutcomes)
		}

		allUnavailable := f.routedMessage(t, domain.MessageInput{
			Content: "只发给离线成员", RecipientMemberIDs: []domain.ID{offline.ID},
		}, key("all-unavailable"), fixtureRouteSpec{})
		if allUnavailable.Message.Route == nil || allUnavailable.Message.Route.Status != domain.MessageRouteUnavailable ||
			allUnavailable.Message.Route.Detail == "" || len(allUnavailable.Message.Route.DeliveryOutcomes) != 1 ||
			allUnavailable.Message.Route.DeliveryOutcomes[0].RecipientMemberID != offline.ID ||
			allUnavailable.Message.Route.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeRecipientUnavailable ||
			allUnavailable.Message.Route.DeliveryOutcomes[0].Reason == "" {
			t.Fatalf("all unavailable missing explicit outcome: %+v", allUnavailable.Message.Route)
		}

		partialBudget := f.routedMessage(t, domain.MessageInput{
			Content: "请两位一起讨论预算截断", RecipientMemberIDs: []domain.ID{a.ID, b.ID},
		}, key("partial-budget-route"), fixtureRouteSpec{})
		if partialBudget.Message.Route == nil || partialBudget.Message.Route.Status != domain.MessageRouteResolved ||
			partialBudget.Message.Route.Detail == "" || len(partialBudget.Message.Route.DeliveryOutcomes) != 2 {
			t.Fatalf("partial budget route missing detail/outcomes: %+v", partialBudget.Message.Route)
		}
		if partialBudget.Message.Route.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered ||
			partialBudget.Message.Route.DeliveryOutcomes[1].Status != domain.DeliveryOutcomeBudgetExhausted ||
			partialBudget.Message.Route.DeliveryOutcomes[1].Reason == "" {
			t.Fatalf("partial budget route outcomes mismatch: %+v", partialBudget.Message.Route.DeliveryOutcomes)
		}

		namedUnavailable := f.routedMessage(t, domain.MessageInput{
			Content: "离线成员，你怎么看？",
		}, key("named-unavailable"), fixtureRouteSpec{})
		if namedUnavailable.Message.Route == nil || namedUnavailable.Message.Route.Status != domain.MessageRouteUnavailable ||
			len(namedUnavailable.Message.Route.DeliveryOutcomes) != 1 ||
			namedUnavailable.Message.Route.DeliveryOutcomes[0].RecipientMemberID != offline.ID ||
			namedUnavailable.Message.Route.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeRecipientUnavailable {
			t.Fatalf("named unavailable route missing outcome: %+v", namedUnavailable.Message.Route)
		}
	})
}

func TestPrivateDiscussionCollectingBarrierRecovers(t *testing.T) {
	type peerRun struct {
		id     domain.ExecutionIdentity
		req    domain.RunRequest
		finish chan domain.ExecutionReceipt
	}
	setup := func(t *testing.T) (fixture, chan peerRun) {
		t.Helper()
		f := newFixture(t)
		ready := make(chan peerRun, 8)
		f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			at := time.Now().UTC()
			if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return domain.ExecutionReceipt{}, err
			}
			r := peerRun{id: id, req: req, finish: make(chan domain.ExecutionReceipt, 1)}
			select {
			case ready <- r:
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
			select {
			case receipt := <-r.finish:
				nowAt := time.Now().UTC()
				receipt.Process = process
				receipt.AcceptedAt = &at
				receipt.FinishedAt = &nowAt
				return receipt, nil
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
		}
		return f, ready
	}
	take := func(t *testing.T, ready chan peerRun, member domain.ID) peerRun {
		t.Helper()
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		var deferred []peerRun
		for {
			select {
			case r := <-ready:
				if r.id.MemberID == member {
					for _, d := range deferred {
						ready <- d
					}
					return r
				}
				deferred = append(deferred, r)
			case <-timer.C:
				t.Fatalf("timed out waiting for member %s (possible collecting deadlock)", member)
			}
		}
	}

	t.Run("peer_fails_after_sibling_collecting", func(t *testing.T) {
		f, ready := setup(t)
		lead := f.member(t, "牵头人", domain.Permanent)
		left := f.member(t, "评审甲", domain.Permanent)
		right := f.member(t, "评审乙", domain.Permanent)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		source := f.message(t, domain.MessageInput{
			Content:            "请在后台讨论一下缓存策略，只告诉我最终结论",
			RecipientMemberIDs: []domain.ID{lead.ID, left.ID, right.ID},
		}, key("priv-fail-after"))
		first := take(t, ready, lead.ID)
		invite, err := budgetedDiscussionPost(f, first.id, "invite", "我建议先本地缓存", left.ID, right.ID)
		if err != nil {
			t.Fatal(err)
		}
		first.finish <- domain.ExecutionReceipt{State: domain.RunSucceeded, Text: ""}

		runLeft := take(t, ready, left.ID)
		runRight := take(t, ready, right.ID)
		leftReply, err := budgetedDiscussionPost(f, runLeft.id, "left-opinion", "本地缓存足够覆盖读多写少场景", lead.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(leftReply.Deliveries) != 0 || len(leftReply.DeliveryOutcomes) != 1 ||
			leftReply.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeCollecting ||
			leftReply.DeliveryOutcomes[0].Reason == "" || leftReply.DeliveryNotice == "" {
			t.Fatalf("collecting outcome missing: %+v", leftReply)
		}
		runLeft.finish <- domain.ExecutionReceipt{State: domain.RunSucceeded, Text: ""}
		runRight.finish <- domain.ExecutionReceipt{State: domain.RunFailed, Reason: "模型执行异常"}

		summary := take(t, ready, lead.ID)
		if !strings.Contains(summary.req.Prompt, "本地缓存足够覆盖读多写少场景") {
			t.Fatalf("summary prompt missing sibling opinion: %s", summary.req.Prompt)
		}
		const conclusion = "结合已有评审意见，先采用本地缓存方案。"
		summary.finish <- domain.ExecutionReceipt{State: domain.RunSucceeded, Text: conclusion}
		awaitBudgetedDiscussionLedger(t, f, invite.Message, 2)
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
		if err != nil || len(page.Items) != 2 || page.Items[0].Content != conclusion || page.Items[0].ReplyToMessageID != source.Message.ID {
			t.Fatalf("unexpected history after barrier recovery: %+v %v", page, err)
		}
	})

	t.Run("peer_suppressed_before_sibling_replies", func(t *testing.T) {
		f, ready := setup(t)
		lead := f.member(t, "牵头人", domain.Permanent)
		left := f.member(t, "评审甲", domain.Permanent)
		right := f.member(t, "评审乙", domain.Permanent)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		source := f.message(t, domain.MessageInput{
			Content:            "请在后台讨论一下索引策略，只告诉我最终结论",
			RecipientMemberIDs: []domain.ID{lead.ID, left.ID, right.ID},
		}, key("priv-suppress-before"))
		first := take(t, ready, lead.ID)
		invite, err := budgetedDiscussionPost(f, first.id, "invite-suppress", "建议补建联合索引", left.ID, right.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.LeaveMember(f.ctx, f.scope, right.ID, key("right-leaves")); err != nil {
			t.Fatal(err)
		}
		first.finish <- domain.ExecutionReceipt{State: domain.RunSucceeded, Text: ""}

		runLeft := take(t, ready, left.ID)
		waitFor(t, func() bool {
			var suppressed bool
			_ = f.db.View(f.ctx, func(r domain.Reader) error {
				d, err := r.Discussion(f.scope, invite.Message.ID)
				if err == nil && d.PendingWakes == 1 {
					suppressed = true
				}
				return nil
			})
			return suppressed
		})
		leftReply, err := budgetedDiscussionPost(f, runLeft.id, "left-only", "同意补建联合索引", lead.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(leftReply.Deliveries) != 1 || leftReply.Deliveries[0].RecipientMemberID != lead.ID {
			t.Fatalf("left reply should immediately wake lead after right was suppressed: %+v", leftReply)
		}
		runLeft.finish <- domain.ExecutionReceipt{State: domain.RunSucceeded, Text: ""}

		summary := take(t, ready, lead.ID)
		const conclusion = "确定补建联合索引。"
		summary.finish <- domain.ExecutionReceipt{State: domain.RunSucceeded, Text: conclusion}
		awaitBudgetedDiscussionLedger(t, f, invite.Message, 2)
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
		if err != nil || len(page.Items) != 2 || page.Items[0].Content != conclusion || page.Items[0].ReplyToMessageID != source.Message.ID {
			t.Fatalf("unexpected history after pre-suppressed recovery: %+v %v", page, err)
		}
	})

	t.Run("sole_peer_fails_without_reply", func(t *testing.T) {
		f, ready := setup(t)
		lead := f.member(t, "牵头人", domain.Permanent)
		peer := f.member(t, "评审", domain.Permanent)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		source := f.message(t, domain.MessageInput{
			Content:            "请在后台讨论一下日志分级，只告诉我最终结论",
			RecipientMemberIDs: []domain.ID{lead.ID, peer.ID},
		}, key("priv-sole-fail"))
		first := take(t, ready, lead.ID)
		invite, err := budgetedDiscussionPost(f, first.id, "invite-sole", "建议按错误和警告分级", peer.ID)
		if err != nil {
			t.Fatal(err)
		}
		first.finish <- domain.ExecutionReceipt{State: domain.RunSucceeded, Text: ""}

		runPeer := take(t, ready, peer.ID)
		runPeer.finish <- domain.ExecutionReceipt{State: domain.RunFailed, Reason: "连接中断"}

		summary := take(t, ready, lead.ID)
		const conclusion = "评审未返回意见，先按错误和警告分级落地。"
		summary.finish <- domain.ExecutionReceipt{State: domain.RunSucceeded, Text: conclusion}
		awaitBudgetedDiscussionLedger(t, f, invite.Message, 1)
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
		if err != nil || len(page.Items) != 2 || page.Items[0].Content != conclusion || page.Items[0].ReplyToMessageID != source.Message.ID {
			t.Fatalf("unexpected history when sole peer failed: %+v %v", page, err)
		}
	})
}

func TestSuppressedWakeupVisibilityAndRetryIdempotency(t *testing.T) {
	t.Run("suppressed_wakeup_not_reported_as_settled", func(t *testing.T) {
		f := newFixture(t)
		a := f.member(t, "稍后退出", domain.Permanent)
		msg := f.routedMessage(t, domain.MessageInput{
			Content: "核对队列状态", RecipientMemberIDs: []domain.ID{a.ID},
		}, key("suppress-queue-state"), fixtureRouteSpec{})
		if _, err := f.s.LeaveMember(f.ctx, f.scope, a.ID, key("leave-before-start")); err != nil {
			t.Fatal(err)
		}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: msg.Message.ID})
			if err != nil || len(page.Items) != 1 || page.Items[0].Route == nil {
				return false
			}
			state := page.Items[0].Route.QueueState
			if state == "settled" {
				t.Fatalf("suppressed wakeup was reported as settled: %+v", page.Items[0].Route)
			}
			return state == "suppressed"
		})
	})

	t.Run("not_started_retry_does_not_double_consume_budget", func(t *testing.T) {
		f := newFixture(t)
		a := f.member(t, "发起人", domain.Permanent)
		b := f.member(t, "协作人", domain.Permanent)
		budgetedDiscussionChannel(t, f, 2)
		var peerAttempts atomic.Int32
		ready := make(chan budgetedDiscussionRun, 4)
		f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			if strings.Contains(req.Prompt, "请复核重试预算") && peerAttempts.Add(1) == 1 {
				nowAt := time.Now().UTC()
				return domain.ExecutionReceipt{
					State:      domain.RunNotStarted,
					Reason:     "临时网络波动",
					FinishedAt: &nowAt,
					Provider:   &domain.ProviderRunEvidence{Outcome: domain.ModelNetworkFailure},
				}, nil
			}
			at := time.Now().UTC()
			if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return domain.ExecutionReceipt{}, err
			}
			run := budgetedDiscussionRun{request: req, id: id, finish: make(chan string, 1)}
			select {
			case ready <- run:
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
			select {
			case text := <-run.finish:
				end := time.Now().UTC()
				return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: text, Process: process, AcceptedAt: &at, FinishedAt: &end}, nil
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
		}
		f.message(t, domain.MessageInput{Content: "核对重试预算", RecipientMemberIDs: []domain.ID{a.ID}}, key("retry-root"))
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		runA := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
		sent := mustBudgetedDiscussionPost(t, f, runA, "invite-retry", "请复核重试预算", b.ID)
		replayed := mustBudgetedDiscussionPost(t, f, runA, "invite-retry", "请复核重试预算", b.ID)
		if len(replayed.Deliveries) != 1 || replayed.Deliveries[0].ID != sent.Deliveries[0].ID ||
			len(replayed.DeliveryOutcomes) != 1 || replayed.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered {
			t.Fatalf("idempotent replay changed delivery outcomes: %+v vs %+v", replayed, sent)
		}
		runA.finish <- ""

		runB := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
		if peerAttempts.Load() < 2 {
			t.Fatalf("expected peer retry after not_started, attempts=%d", peerAttempts.Load())
		}
		runB.finish <- "重试后已正常完成"
		awaitBudgetedDiscussionLedger(t, f, sent.Message, 1)

		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			rootActivity, err := r.RootBudgetActivity(f.scope, sent.Deliveries[0].ID)
			if err != nil {
				return err
			}
			usage, err := r.RootBudgetUsage(f.scope, rootActivity.RootMessageID, a.ID, b.ID, time.Now().UTC())
			if err != nil {
				return err
			}
			if usage.DirectedWakeups != 1 || usage.PairWakeups != 1 || usage.Turns != 2 {
				t.Fatalf("not_started retry corrupted root budget usage: %+v", usage)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestRecipientReceiptTracksReroutingAndSuppression(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "在线成员", domain.Permanent)
	b := f.member(t, "替换成员", domain.Permanent)
	offline, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "已离线", ProviderID: "absent"}, key("offline"))
	if err != nil {
		t.Fatal(err)
	}
	failed := f.routedMessage(t, domain.MessageInput{
		Content: pairRequest, RecipientMemberIDs: []domain.ID{a.ID, offline.ID},
	}, key("independent-pair"), fixtureRouteSpec{})
	receipt := failed.Message.Route
	if receipt.Status != domain.MessageRouteUnavailable || len(receipt.RecipientMemberIDs) != 0 {
		t.Fatalf("incomplete pair must not be dispatched: %+v", receipt)
	}
	for member, status := range map[domain.ID]domain.DeliveryOutcomeStatus{
		a.ID: domain.DeliveryOutcomeFailed, offline.ID: domain.DeliveryOutcomeRecipientUnavailable,
	} {
		if !slices.ContainsFunc(receipt.DeliveryOutcomes, func(o domain.RecipientDeliveryOutcome) bool {
			return o.RecipientMemberID == member && o.Status == status && o.DeliveryID == "" && o.Reason != ""
		}) {
			t.Errorf("missing %s outcome for %s in %+v", status, member, receipt)
		}
	}
	retry, err := f.s.RerouteMessage(f.ctx, f.scope, failed.Message.ID, domain.RerouteMessageInput{
		RecipientMemberIDs: []domain.ID{a.ID, b.ID},
	}, key("retry-pair"))
	if err != nil {
		t.Fatal(err)
	}
	history := func() *domain.MessageRouteReceipt {
		t.Helper()
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: failed.Message.ID})
		if err != nil || len(page.Items) != 1 || page.Items[0].Route == nil {
			t.Fatalf("missing persisted receipt %v %v", page, err)
		}
		return page.Items[0].Route
	}
	if pending := history(); pending.Status != domain.MessageRoutePending || len(pending.DeliveryOutcomes) != 0 {
		t.Errorf("reroute exposed an earlier receipt: %+v", pending)
	}
	sent, err := f.completeFixtureRoute(f.ctx, retry)
	if err != nil || len(sent.Message.Route.DeliveryOutcomes) != 2 {
		t.Fatalf("missing reroute outcomes: %+v %v", sent.Message.Route, err)
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, b.ID, key("leave-before-delivery")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return history().QueueState == "suppressed" })
	out := history().DeliveryOutcomes
	if len(out) != 2 || out[0].RecipientMemberID != a.ID || out[0].Status != domain.DeliveryOutcomeDelivered ||
		out[1].RecipientMemberID != b.ID || out[1].Status != domain.DeliveryOutcomeSuppressed || out[1].Reason == "" {
		t.Fatalf("suppressed recipient still reported as delivered: %+v", out)
	}
}

func TestPrivateDiscussionReportsPendingInvitees(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "牵头人", domain.Permanent)
	peer := f.member(t, "受邀人", domain.Permanent)
	result := f.routedMessage(t, domain.MessageInput{
		Content:            "请在后台讨论一下缓存策略，只告诉我最终结论",
		RecipientMemberIDs: []domain.ID{lead.ID, peer.ID},
	}, key("private"), fixtureRouteSpec{})
	out := result.Message.Route.DeliveryOutcomes
	if len(out) != 2 || out[0].RecipientMemberID != lead.ID || out[0].Status != domain.DeliveryOutcomeDelivered ||
		out[1].RecipientMemberID != peer.ID || out[1].Status != domain.DeliveryOutcomeCollecting ||
		out[1].Reason == "" || out[1].DeliveryID != "" {
		t.Fatalf("expected only the inviter to receive the initial request: %+v", out)
	}
}

func TestMemberDeliveryRejectsWholeGroupAndIdentifiesUnavailableTargets(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "发起人", domain.Permanent)
	peer := f.member(t, "协作方", domain.Permanent)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "需要评审", RecipientMemberIDs: []domain.ID{lead.ID}}, key("ask"))
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
	_, err := budgetedDiscussionPost(f, run.id, "missing", "请核对", peer.ID, "absent", "unavailable")
	if err == nil || !strings.Contains(err.Error(), "第 2、3 位收件人不可用") || !strings.Contains(err.Error(), "本次消息未投递") {
		t.Fatalf("unavailable recipients not identified: %v", err)
	}
	retry := mustBudgetedDiscussionPost(t, f, run, "corrected", "请核对", peer.ID)
	if len(retry.DeliveryOutcomes) != 1 || retry.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered {
		t.Fatalf("corrected recipients rejected: %+v", retry)
	}
	run.finish <- ""
}

func TestPrivateInvitationTerminalReceiptsSurviveRestart(t *testing.T) {
	const privateText = "这里是仅限受邀人阅读的意见"
	receipt := func(t *testing.T, f fixture, source domain.ID) *domain.MessageRouteReceipt {
		t.Helper()
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: source})
		if err != nil || len(page.Items) != 1 || page.Items[0].Route == nil {
			t.Fatalf("missing private invitation receipt: %v %v", page, err)
		}
		route := page.Items[0].Route
		if strings.Contains(route.Detail, privateText) || strings.Contains(route.Detail, "等待发起人") {
			t.Errorf("stale or private route detail: %q", route.Detail)
		}
		for _, o := range route.DeliveryOutcomes {
			if strings.Contains(o.Reason, privateText) {
				t.Fatalf("private content leaked to recipient %s", o.RecipientMemberID)
			}
		}
		return route
	}
	t.Run("delivered_and_budget_denied", func(t *testing.T) {
		f := newFixture(t)
		lead := f.member(t, "发起人", domain.Permanent)
		first := f.member(t, "评审甲", domain.Permanent)
		second := f.member(t, "评审乙", domain.Permanent)
		budgetedDiscussionChannel(t, f, 1)
		ready := budgetedDiscussionProvider(f)
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		source := f.message(t, domain.MessageInput{
			Content:            "请在后台讨论一下存储预算，只告诉我最终结论",
			RecipientMemberIDs: []domain.ID{lead.ID, first.ID, second.ID},
		}, key("partial-invitation")).Message
		inviter := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
		invite := mustBudgetedDiscussionPost(t, f, inviter, "private-invite", privateText, second.ID, first.ID)
		if len(invite.Deliveries) != 1 || invite.Deliveries[0].RecipientMemberID != second.ID {
			t.Fatalf("unexpected partial invitation: %+v", invite.Deliveries)
		}
		inviter.finish <- ""
		takeBudgetedDiscussionRuns(t, ready, f.scope, second)[second.ID].finish <- "同意"
		takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID].finish <- "维持当前预算"
		awaitDiscussionLedger(t, f, invite.Message, 1)
		reopenFixture(t, &f)
		out := receipt(t, f, source.ID).DeliveryOutcomes
		if len(out) != 3 || out[0].RecipientMemberID != lead.ID || out[0].Status != domain.DeliveryOutcomeDelivered ||
			out[1].RecipientMemberID != first.ID || out[1].Status != domain.DeliveryOutcomeBudgetExhausted || out[1].Reason == "" ||
			out[2].RecipientMemberID != second.ID || out[2].Status != domain.DeliveryOutcomeDelivered || out[2].DeliveryID != invite.Deliveries[0].ID {
			t.Fatalf("original user message lost the forwarding results: %+v", out)
		}
	})
	t.Run("inviter_failed_before_forwarding", func(t *testing.T) {
		f := newFixture(t)
		lead := f.member(t, "发起人", domain.Permanent)
		peer := f.member(t, "评审", domain.Permanent)
		f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			at := time.Now().UTC()
			if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			return domain.ExecutionReceipt{Process: process, AcceptedAt: &at, State: domain.RunFailed, Reason: privateText, FinishedAt: &at}, nil
		}
		if err := f.s.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		source := f.message(t, domain.MessageInput{
			Content:            "请私下讨论一下登录设计，只告诉我最终结论",
			RecipientMemberIDs: []domain.ID{lead.ID, peer.ID},
		}, key("unforwarded")).Message
		waitFor(t, func() bool { return receipt(t, f, source.ID).QueueState == "settled" })
		reopenFixture(t, &f)
		out := receipt(t, f, source.ID).DeliveryOutcomes
		if len(out) != 2 || out[1].RecipientMemberID != peer.ID || out[1].Status != domain.DeliveryOutcomeFailed ||
			out[1].DeliveryID != "" || !strings.Contains(out[1].Reason, "未转交") {
			t.Fatalf("unforwarded invitation left pending: %+v", out)
		}
	})
}
