package platform_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDelegateFollowupWaitsForHandback(t *testing.T) {
	for _, mode := range []string{"queue", "subarea", "peer", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			d, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{
				DelegateMemberID: f.child.ID, Question: "核对报表字段",
			}, key("delegate"))
			if err != nil {
				t.Fatal(err)
			}
			child := f.next(t)
			const note = "哪些字段需要保留？"
			var sent domain.MessageResult
			switch mode {
			case "queue":
				body := fmt.Sprintf(`{"content":%q,"queue_turn_id":%q}`, note, child.identity.TurnID)
				send := func() domain.MessageResult {
					return response[domain.MessageResult](t, f.request("POST", channelAPI(f.scope)+"/messages", body, "queue", ""), 201)
				}
				sent = send()
				if send().Message.ID != sent.Message.ID {
					t.Fatal("重试创建了重复的排队消息")
				}
			case "subarea":
				sent = f.message(t, domain.MessageInput{Content: note, SubareaID: f.task.ID, RecipientMemberIDs: []domain.ID{f.child.ID}}, key("subarea"))
			case "peer":
				sent, err = budgetedDiscussionPost(f.fixture, owner.identity, "from-owner", note, f.child.ID)
				if err != nil || len(sent.Deliveries) != 1 {
					t.Fatalf("未投递任务成员消息 %+v, %v", sent, err)
				}
			case "unsupported":
				sent = f.message(t, domain.MessageInput{Content: note, SteerTurnID: child.identity.TurnID, SubareaID: f.task.ID}, key("steer"))
			}
			if mode != "peer" {
				route := routeMessage(t, f.fixture, sent.Message.ID, domain.MessageRouteResolved).Route
				if route.QueueState != "queued" || mode == "unsupported" && route.SteerState != domain.SteerStateRejected {
					t.Fatalf("排队回执不符 %+v", route)
				}
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				pending, err := r.PendingChatWakeups(f.scope, f.child.ID, 10)
				if len(pending) != 0 {
					t.Errorf("委派期间出现无任务上下文的并行聊天 %+v", pending)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"保留日期和金额"}`, f.task.ID, d.ID)
			toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
			close(child.release)
			follow := f.next(t)
			if follow.identity.TaskID != f.task.ID || follow.identity.AttemptID != "" || follow.identity.MemberID != f.child.ID ||
				!follow.request.SingleUse || !strings.Contains(follow.request.Prompt, note) ||
				!strings.Contains(follow.request.Prompt, d.Question) || !strings.Contains(follow.request.Prompt, "保留日期和金额") {
				t.Fatalf("续答未继承原始委派和交回内容，任务 %q，成员 %q", follow.identity.TaskID, follow.identity.MemberID)
			}
			tools, err := f.s.ListMemberTools(f.ctx, follow.identity)
			if err != nil || !slices.Contains(tools, domain.ToolReadHistory) || slices.Contains(tools, domain.ToolHandbackWork) || slices.Contains(tools, domain.ToolDelegateWork) {
				t.Fatalf("续答权限不符 %v, %v", tools, err)
			}
			close(follow.release)
			f.waitForSettled(t, follow.identity.TurnID)
			runs, err := f.s.AgentRuns(f.ctx, f.scope, f.child.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 2 {
				t.Fatalf("消息未恰好消费一次 %d %v", len(runs.Items), err)
			}
			close(owner.release)
		})
	}
}

func TestTaskRunTargetsIncludeDelegates(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	f.requestDelegation(t)
	child := f.next(t)
	type target struct {
		TurnID    domain.ID `json:"turn_id"`
		TaskID    domain.ID `json:"task_id"`
		MemberID  domain.ID `json:"member_id"`
		Delegated bool      `json:"delegated"`
		Steerable bool      `json:"steerable"`
	}
	path := fmt.Sprintf("/api/v1/me/run-targets?project_id=%s&channel_id=%s", f.scope.ProjectID, f.scope.ChannelID)
	page := response[domain.Page[target]](t, f.request("GET", path, "", "", ""), 200)
	if len(page.Items) != 2 || !slices.Contains(page.Items, target{TurnID: child.identity.TurnID, TaskID: f.task.ID, MemberID: f.child.ID, Delegated: true}) {
		t.Fatalf("活跃委派缺少准确运行目标 %+v", page.Items)
	}
	frames := f.s.Events().(domain.LiveActivityBus).LiveActivityFrames(f.scope, nil)
	if !slices.ContainsFunc(frames, func(frame domain.LiveActivityFrame) bool {
		return frame.TurnID == child.identity.TurnID && frame.Delegated && !frame.Closed
	}) {
		t.Fatal("活跃委派未标识为委派")
	}
	close(child.release)
	close(owner.release)
}
