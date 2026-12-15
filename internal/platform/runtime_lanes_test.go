package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestMemberCanChatWithTwoIndependentTasksRunning(t *testing.T) {
	f := newCSVFixture(t)
	member := f.member(t, "A", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, CoordinatorMemberID: member.ID}, csvKey("parallel policy")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &member.ID}, csvKey("parallel default")); err != nil {
		t.Fatal(err)
	}
	type taskSource struct {
		title, requirement string
	}
	sources := make(map[domain.ID]taskSource, 2)
	for _, source := range []taskSource{{"修复导出列顺序", "必须兼容旧版 CSV"}, {"检查重复列", "必须列出重复表头"}} {
		content := "请开始" + source.title + "，" + source.requirement
		message := f.message(t, domain.MessageInput{Content: content}, csvKey(content)).Message
		sources[message.ID] = source
	}
	type active struct {
		task, session domain.ID
	}
	activeWork := make(chan active, 2)
	activeChat := make(chan active, 1)
	release := make(chan struct{})
	defer close(release)
	wait := func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var sequence atomic.Int64
	f.p.run = func(ctx context.Context, req domain.RunRequest, deliver func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		pid := 1000 + int(sequence.Add(1))
		process := domain.ProcessIdentity{PID: pid, PGID: pid, BootID: "fixture-boot", StartedAt: "fixture-start"}
		at := time.Now().UTC()
		native := fmt.Sprintf("fixture-session-%s", req.SessionID)
		receipt := domain.ExecutionReceipt{Process: process, State: domain.RunSucceeded, NativeSessionID: native, AcceptedAt: &at}
		if err := deliver(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: native}); err != nil {
			return receipt, err
		}
		identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		if identity.TaskID != "" {
			activeWork <- active{task: identity.TaskID, session: req.SessionID}
			return receipt, wait(ctx)
		}
		var prompt struct {
			Pending []domain.Message `json:"pending"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil {
			return receipt, err
		}
		for _, message := range prompt.Pending {
			if message.Content == "只讨论 CSV 展示选项" {
				activeChat <- active{session: req.SessionID}
				return receipt, wait(ctx)
			}
			source, found := sources[message.ID]
			if !found {
				continue
			}
			mutation := csvKey("admit " + source.title)
			input := domain.ToolCreateTaskInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: mutation.Key}, SourceMessageID: message.ID, Title: source.title, RequirementQuote: source.requirement,
			}
			reply, err := f.s.CallMemberTool(ctx, identity, domain.MemberCall{
				Name: domain.ToolCreateTask, Input: input, PayloadSHA256: mutation.PayloadSHA256,
			})
			if err != nil {
				return receipt, err
			}
			if reply.(domain.MessageResult).Task == nil {
				return receipt, fmt.Errorf("fixture work admission did not create %s", source.title)
			}
		}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	readActive := func(lane <-chan active) active {
		t.Helper()
		select {
		case entry := <-lane:
			return entry
		case <-time.After(7 * time.Second):
			t.Fatal("expected lane did not reach the provider")
			return active{}
		}
	}
	first, second := readActive(activeWork), readActive(activeWork)
	if first.task == "" || second.task == "" || first.task == second.task || first.session == second.session {
		t.Fatalf("task runs did not have independent lanes: %+v %+v", first, second)
	}
	f.message(t, domain.MessageInput{Content: "只讨论 CSV 展示选项"}, csvKey("chat while two tasks run"))
	chat := readActive(activeChat)
	if chat.session == first.session || chat.session == second.session {
		t.Fatalf("chat reused an active task session: %+v", chat)
	}
	queued := f.message(t, domain.MessageInput{Content: "请比较两个选项"}, csvKey("busy chat queues")).Message
	waitForCSV(t, func() bool {
		messages, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: queued.ID})
		if err != nil {
			t.Fatal(err)
		}
		return len(messages.Items) == 1 && messages.Items[0].Route != nil && messages.Items[0].Route.QueueState == "queued"
	})
	runs, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	activeRuns := map[domain.ID]int{}
	for _, run := range runs.Items {
		if run.State == domain.RunRunning {
			activeRuns[run.TaskID]++
		}
	}
	if len(activeRuns) != 3 || activeRuns[first.task] != 1 || activeRuns[second.task] != 1 || activeRuns[""] != 1 {
		t.Fatalf("unexpected active lanes: %v", activeRuns)
	}
}
