package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestDeadLetterRecoveryAfterRestart(t *testing.T) {
	f := newFixture(t)
	original := f.member(t, "原收件人", domain.Permanent)
	replacement := f.member(t, "接手人", domain.Permanent)
	sent := f.routedMessage(t, domain.MessageInput{Content: "请核验库存", RecipientMemberIDs: []domain.ID{original.ID}}, key("seed"), fixtureRouteSpec{})
	if _, err := f.s.LeaveMember(f.ctx, f.scope, original.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		receipt := routeMessage(t, f, sent.Message.ID, domain.MessageRouteResolved)
		return receipt.Route.QueueState == "suppressed"
	})
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	api := sliceRoutes(t, f)
	path := channelAPI(f.scope) + "/dead-letters"
	var page domain.Page[domain.DeadLetter]
	sliceRequest(t, api, http.MethodGet, path+"?stage=delivery&recipient_member_id="+string(original.ID), nil, "", http.StatusOK, &page)
	if len(page.Items) != 1 || !page.Items[0].CanReassign || page.Items[0].Message.ID != sent.Message.ID {
		t.Fatalf("未找到被抑制的原消息 %+v", page)
	}
	body := map[string]any{"action": "replay", "items": []any{map[string]any{"id": page.Items[0].ID, "recipient_member_ids": []domain.ID{replacement.ID}}}}
	for _, request := range []string{"first", "second"} {
		sliceRequest(t, api, http.MethodPost, path+"/actions", body, request, http.StatusOK, nil)
	}
	waitProviderRun(t, f, replacement.ID, domain.RunSucceeded)
	reopenFixture(t, &f)
	current := routeMessage(t, f, sent.Message.ID, domain.MessageRouteResolved)
	if current.Route.Detail != "" || current.Route.QueueState != "settled" || !slices.Equal(current.Route.RecipientMemberIDs, []domain.ID{replacement.ID}) {
		t.Fatalf("改派后仍显示原收件人未送达 %+v", current.Route)
	}
	replayed := readDeadLetters(t, f, domain.DeadLetterQuery{State: domain.DeadLetterReplayed, RecipientMemberID: original.ID})
	if len(replayed.Items) != 1 || replayed.Items[0].Reason == "" || replayed.Items[0].DeliveryID != sent.Deliveries[0].ID ||
		!slices.Equal(replayed.Items[0].Message.RecipientMemberIDs, []domain.ID{original.ID}) {
		t.Fatalf("改派后找不到原投递证据 %+v", replayed)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, replacement.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 || runs.Items[0].Trigger == nil || runs.Items[0].Trigger.ID != sent.Message.ID {
		t.Fatalf("改派后预期原消息只交付一次 %+v %v", runs, err)
	}
}

func readDeadLetters(t *testing.T, f fixture, q domain.DeadLetterQuery) domain.Page[domain.DeadLetter] {
	t.Helper()
	rows, err := f.s.DeadLetters(f.ctx, f.scope, q)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func openDeadLetter(t *testing.T, f fixture, id domain.ID) domain.DeadLetter {
	t.Helper()
	page := readDeadLetters(t, f, domain.DeadLetterQuery{MessageID: id})
	if len(page.Items) != 1 {
		t.Fatalf("原消息应有一条待处理的失败记录，得到 %+v", page)
	}
	return page.Items[0]
}

func actOnLetters(t *testing.T, f fixture, k string, action domain.DeadLetterAction, items ...domain.DeadLetterItem) []domain.DeadLetterReceipt {
	t.Helper()
	result, err := f.s.ResolveDeadLetters(f.ctx, f.scope, domain.DeadLetterInput{Action: action, Items: items}, key(k))
	if err != nil || len(result.Items) != len(items) {
		t.Fatalf("处置回执 %+v %v", result, err)
	}
	return result.Items
}

func failedRoute(t *testing.T, f fixture, content string, ids ...domain.ID) domain.MessageResult {
	t.Helper()
	sent := f.routedMessage(t, domain.MessageInput{Content: content, RecipientMemberIDs: ids}, key(content), fixtureRouteSpec{})
	if sent.Message.Route == nil || sent.Message.Route.Status != domain.MessageRouteUnavailable {
		t.Fatalf("预期路由失败 %+v", sent.Message.Route)
	}
	return sent
}

func TestDeadLetterGenerationArchiveAndLegacyReroute(t *testing.T) {
	f := newFixture(t)
	initial := failedRoute(t, f, "检查路线 A", "absent")
	first := openDeadLetter(t, f, initial.Message.ID)
	if initial.Message.Route.FailureID != first.ID || !first.CanReplay || first.Stage != domain.DeadLetterRoute || !strings.Contains(first.Reason, "不可用") {
		t.Fatalf("路由失败记录 %+v", first)
	}
	item := domain.DeadLetterItem{ID: first.ID}
	if got := actOnLetters(t, f, "request", domain.DeadLetterReplay, item, item); got[0].Status != domain.DeadLetterReplayed || got[1].Status != domain.DeadLetterUnchanged {
		t.Fatalf("同一次请求重复选择 %+v", got)
	}
	if _, err := f.completeFixtureRoute(f.ctx, initial); err != nil {
		t.Fatal(err)
	}
	next := openDeadLetter(t, f, initial.Message.ID)
	if next.ID == first.ID || len(next.History) < 3 || !slices.ContainsFunc(next.History, func(event domain.DeadLetterEvent) bool { return strings.Contains(event.Detail, "重放") }) {
		t.Fatalf("再次失败应保留前次处置记录 %+v", next)
	}
	if got := actOnLetters(t, f, "late", domain.DeadLetterReplay, item)[0]; got.Status != domain.DeadLetterUnchanged {
		t.Fatalf("旧请求重放了新的失败 %+v", got)
	}
	if _, err := f.s.RerouteMessage(f.ctx, f.scope, initial.Message.ID, domain.RerouteMessageInput{FailureID: first.ID}, key("stale-old")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("旧页重新安排不应覆盖新失败 %v", err)
	}
	current := domain.DeadLetterItem{ID: next.ID}
	if got := actOnLetters(t, f, "archive", domain.DeadLetterArchive, current)[0]; got.Status != domain.DeadLetterArchived {
		t.Fatalf("归档失败 %+v", got)
	}
	if !routeMessage(t, f, initial.Message.ID, domain.MessageRouteUnavailable).Route.Archived {
		t.Fatal("原消息仍显示待重新安排")
	}
	if got := actOnLetters(t, f, "post-archive", domain.DeadLetterReplay, current)[0]; got.Status != domain.DeadLetterSkipped {
		t.Fatalf("归档后仍可重放 %+v", got)
	}
	if _, err := f.s.RerouteMessage(f.ctx, f.scope, initial.Message.ID, domain.RerouteMessageInput{}, key("old")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("旧入口绕过归档 %v", err)
	}
	if len(readDeadLetters(t, f, domain.DeadLetterQuery{}).Items) != 0 {
		t.Fatal("归档后仍可见待处理项")
	}
	query := domain.DeadLetterQuery{State: "all", Text: "路线 a", RecipientMemberID: "absent", PageQuery: domain.PageQuery{Limit: 1}}
	page := readDeadLetters(t, f, query)
	if len(page.Items) != 1 || page.Items[0].State != domain.DeadLetterArchived || page.NextCursor == "" {
		t.Fatalf("归档分页 %+v", page)
	}
	query.Before = page.NextCursor
	page = readDeadLetters(t, f, query)
	if len(page.Items) != 1 || page.Items[0].State != domain.DeadLetterReplayed || page.Items[0].ID != first.ID || page.NextCursor != "" {
		t.Fatalf("原失败记录丢失 %+v", page)
	}
	other := failedRoute(t, f, "检查旧入口", "other")
	prior := openDeadLetter(t, f, other.Message.ID)
	if _, err := f.s.RerouteMessage(f.ctx, f.scope, other.Message.ID, domain.RerouteMessageInput{}, key("old-entry")); err != nil {
		t.Fatal(err)
	}
	if got := actOnLetters(t, f, "new-entry", domain.DeadLetterReplay, domain.DeadLetterItem{ID: prior.ID})[0]; got.Status != domain.DeadLetterUnchanged {
		t.Fatalf("新旧入口重复请求 %+v", got)
	}
}

func TestDeadLetterPartialRecoveryKeepsSuccessfulTargetsAndBudget(t *testing.T) {
	f := newFixture(t)
	ready := f.member(t, "核验人", domain.Permanent)
	replacement := f.member(t, "复核人", domain.Permanent)
	other := sliceChannel(t, f, true)
	outsider := other.member(t, "外部成员", domain.Permanent)
	sent := f.routedMessage(t, domain.MessageInput{Content: "核实这份清单", RecipientMemberIDs: []domain.ID{ready.ID, "absent"}}, key("partial"), fixtureRouteSpec{})
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitProviderRun(t, f, ready.ID, domain.RunSucceeded)
	row := openDeadLetter(t, f, sent.Message.ID)
	if row.Stage != domain.DeadLetterDelivery || !slices.Equal(row.RecipientMemberIDs, []domain.ID{"absent"}) || !row.CanReassign {
		t.Fatalf("局部投递失败 %+v", row)
	}
	item := domain.DeadLetterItem{ID: row.ID, RecipientMemberIDs: []domain.ID{outsider.ID}}
	if got := actOnLetters(t, other, "cross", domain.DeadLetterReplay, item)[0]; got.Status != domain.DeadLetterSkipped {
		t.Fatalf("跨频道处置 %+v", got)
	}
	if got := actOnLetters(t, f, "outsider", domain.DeadLetterReplay, item)[0]; got.Status != domain.DeadLetterSkipped {
		t.Fatalf("跨频道改派 %+v", got)
	}
	item.RecipientMemberIDs = []domain.ID{ready.ID}
	if got := actOnLetters(t, f, "duplicate", domain.DeadLetterReplay, item)[0]; got.Status != domain.DeadLetterSkipped {
		t.Fatalf("重复交付给成功成员 %+v", got)
	}
	item.RecipientMemberIDs = []domain.ID{replacement.ID}
	if got := actOnLetters(t, f, "replace", domain.DeadLetterReplay, item)[0]; got.Status != domain.DeadLetterReplayed {
		t.Fatalf("改派失败 %+v", got)
	}
	run := waitProviderRun(t, f, replacement.ID, domain.RunSucceeded)
	if run.Trigger == nil || run.Trigger.ID != sent.Message.ID || run.Trigger.Content != sent.Message.Content {
		t.Fatal("改派未使用原消息")
	}
	if got := actOnLetters(t, f, "replace-again", domain.DeadLetterReplay, item)[0]; got.Status != domain.DeadLetterUnchanged {
		t.Fatalf("重复改派 %+v", got)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, ready.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 {
		t.Fatalf("原收件人被重复唤醒 %d %v", len(runs.Items), err)
	}
	m := routeMessage(t, f, sent.Message.ID, domain.MessageRouteResolved)
	want := []domain.ID{ready.ID, replacement.ID}
	slices.Sort(want)
	if m.Route.Detail != "" || !slices.Equal(m.Route.RecipientMemberIDs, want) || !strings.Contains(row.Message.Route.Detail, "不可用") {
		t.Fatalf("最新改派名单或说明错误，原投递 %+v，当前 %+v", row.Message.Route, m.Route)
	}
	if len(m.Route.DeliveryOutcomes) != 2 || m.Route.DeliveryOutcomes[0].RecipientMemberID != ready.ID || m.Route.DeliveryOutcomes[1].RecipientMemberID != replacement.ID ||
		m.Route.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeDelivered || m.Route.DeliveryOutcomes[1].Status != domain.DeliveryOutcomeDelivered {
		t.Fatalf("成功目标回执错误 %+v", m.Route)
	}
	verifyDeadLetterBudget(t, f, sent.Message.ID, run.DeliveryID, 2)
}

func verifyDeadLetterBudget(t *testing.T, f fixture, root, delivery domain.ID, turns int) {
	t.Helper()
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		activity, err := r.RootBudgetActivity(f.scope, delivery)
		if err != nil {
			return err
		}
		usage, err := r.RootBudgetUsage(f.scope, root, "", "", time.Now().UTC())
		if err == nil && (activity.RootMessageID != root || activity.Directed || usage.Turns != turns || usage.DirectedWakeups != 0) {
			t.Fatalf("重放改变了原消息预算 %+v %+v", activity, usage)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeadLetterConcurrentReplayUnstartedDelivery(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "收件人", domain.Permanent)
	var starts, accepted atomic.Int32
	f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if starts.Add(1) == 1 {
			return domain.ExecutionReceipt{State: domain.RunNotStarted, Reason: "private-provider-reason", FinishedAt: &at}, nil
		}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "replayed"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		accepted.Add(1)
		return domain.ExecutionReceipt{Process: process, State: domain.RunSucceeded, Text: "只输出一次", NativeSessionID: "replayed", AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: "请准备报表", RecipientMemberIDs: []domain.ID{owner.ID}}, key("source")).Message
	failed := waitProviderRun(t, f, owner.ID, domain.RunNotStarted)
	terminal := routeMessage(t, f, source.ID, domain.MessageRouteResolved)
	if len(terminal.Route.DeliveryOutcomes) != 1 || terminal.Route.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeFailed || terminal.Route.DeliveryOutcomes[0].Reason == "" {
		t.Fatalf("提供方未启动却显示已投递 %+v", terminal.Route)
	}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	row := openDeadLetter(t, f, source.ID)
	if !row.CanReplay || row.DeliveryID != failed.DeliveryID || row.TurnID != failed.ID {
		t.Fatalf("未启动的投递没有可用重放 %+v", row)
	}
	if payload, _ := json.Marshal(row); strings.Contains(string(payload), "private-provider-reason") {
		t.Fatal("暴露了内部提供方错误")
	}
	input := domain.DeadLetterInput{Action: domain.DeadLetterReplay, Items: []domain.DeadLetterItem{{ID: row.ID}}}
	receipts := make(chan domain.DeadLetterResult, 2)
	start := make(chan struct{})
	for _, k := range []string{"page-one", "page-two"} {
		go func() {
			<-start
			out, err := f.s.ResolveDeadLetters(f.ctx, f.scope, input, key(k))
			if err != nil {
				t.Errorf("并发重放 %v", err)
			}
			receipts <- out
		}()
	}
	close(start)
	statuses := map[domain.DeadLetterState]int{}
	for range 2 {
		for _, receipt := range (<-receipts).Items {
			statuses[receipt.Status]++
		}
	}
	if statuses[domain.DeadLetterReplayed] != 1 || statuses[domain.DeadLetterUnchanged] != 1 {
		t.Fatalf("重复重放回执 %+v", statuses)
	}
	run := waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if run.DeliveryID != failed.DeliveryID || run.Trigger == nil || run.Trigger.ID != source.ID || run.Reply == nil || run.Reply.Content != "只输出一次" {
		t.Fatal("重放没有沿用原投递或未收到答复")
	}
	reopenFixture(t, &f)
	if got := actOnLetters(t, f, "stale", domain.DeadLetterReplay, input.Items...)[0]; got.Status != domain.DeadLetterUnchanged {
		t.Fatalf("重启后旧请求重复生效 %+v", got)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 2 || starts.Load() != 2 || accepted.Load() != 1 {
		t.Fatalf("运行记录 %d，启动 %d，接收 %d，错误 %v", len(runs.Items), starts.Load(), accepted.Load(), err)
	}
	verifyDeadLetterBudget(t, f, source.ID, run.DeliveryID, 1)
}

func TestDeadLetterUnknownWaitsForReconciliation(t *testing.T) {
	f, member := startChatRecovery(t)
	source := f.message(t, domain.MessageInput{Content: "核对接收状态"}, key("uncertain")).Message
	run := waitProviderRun(t, f, member.ID, domain.RunUnknown)
	row := openDeadLetter(t, f, source.ID)
	if row.Stage != domain.DeadLetterRecovery || row.CanReplay || row.CanReassign || row.TurnID != run.ID || row.Advice == "" {
		t.Fatalf("未知接收应等待核对 %+v", row)
	}
	if got := actOnLetters(t, f, "unsafe", domain.DeadLetterReplay, domain.DeadLetterItem{ID: row.ID})[0]; got.Status != domain.DeadLetterSkipped {
		t.Fatalf("未知运行被重放 %+v", got)
	}
	if payload, _ := json.Marshal(row); strings.Contains(string(payload), "private-reason") {
		t.Fatal("暴露了原运行的私有错误")
	}
}

func TestDeadLetterBatchAndArchiveRace(t *testing.T) {
	f := newFixture(t)
	receiver := f.member(t, "接手", domain.Permanent)
	makeItem := func(text string) domain.DeadLetterItem {
		sent := failedRoute(t, f, text, "offline")
		row := openDeadLetter(t, f, sent.Message.ID)
		return domain.DeadLetterItem{ID: row.ID, RecipientMemberIDs: []domain.ID{receiver.ID}}
	}
	first, second, third := makeItem("核对一月"), makeItem("核对二月"), makeItem("核对三月")
	unknown := domain.DeadLetterItem{ID: "missing"}
	receipts := actOnLetters(t, f, "batch", domain.DeadLetterReplay, first, unknown, second)
	if receipts[0].Status != domain.DeadLetterReplayed || receipts[1].Status != domain.DeadLetterSkipped || receipts[2].Status != domain.DeadLetterReplayed {
		t.Fatalf("批量结果未区分失败项 %+v", receipts)
	}
	results := make(chan domain.DeadLetterResult, 2)
	start := make(chan struct{})
	for _, action := range []domain.DeadLetterAction{domain.DeadLetterReplay, domain.DeadLetterArchive} {
		go func() {
			<-start
			item := third
			if action == domain.DeadLetterArchive {
				item.RecipientMemberIDs = nil
			}
			got, err := f.s.ResolveDeadLetters(f.ctx, f.scope, domain.DeadLetterInput{Action: action, Items: []domain.DeadLetterItem{item}}, key(string(action)))
			if err != nil {
				t.Errorf("并发处置 %v", err)
			}
			results <- got
		}()
	}
	close(start)
	statuses := map[domain.DeadLetterState]int{}
	for range 2 {
		for _, receipt := range (<-results).Items {
			statuses[receipt.Status]++
		}
	}
	if statuses[domain.DeadLetterSkipped] != 1 || statuses[domain.DeadLetterReplayed]+statuses[domain.DeadLetterArchived] != 1 {
		t.Fatalf("同一失败同时归档和重放 %+v", statuses)
	}
	reopenFixture(t, &f)
	after := readDeadLetters(t, f, domain.DeadLetterQuery{State: "all"})
	if len(after.Items) != 3 {
		t.Fatalf("重启后记录数异常 %+v", after)
	}
	for _, row := range after.Items {
		if row.ID == third.ID && statuses[domain.DeadLetterArchived] == 1 {
			if row.State != domain.DeadLetterArchived || !row.Message.Route.Archived {
				t.Fatal("归档结果未保留")
			}
			continue
		}
		if row.State != domain.DeadLetterReplayed || row.Message.Route.Status != domain.MessageRoutePending {
			t.Fatalf("重启后未能恢复排队状态 %+v", row)
		}
		result, err := f.completeFixtureRoute(f.ctx, domain.MessageResult{Message: row.Message})
		if err != nil || len(result.Deliveries) != 1 || result.Deliveries[0].RecipientMemberID != receiver.ID {
			t.Fatalf("批量恢复未交给指定成员 %+v %v", result, err)
		}
	}
}

func TestDeadLetterSkipsConsumedTaskInputs(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	input, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "核对版本号"}, key("note"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.ConsumeWorkInput(f.scope, input.ID, owner.identity.TurnID, owner.identity.AttemptID, time.Now().UTC())
	}); err != nil {
		t.Fatal(err)
	}
	message := routeMessage(t, f.fixture, input.SourceMessageID, domain.MessageRouteResolved)
	if message.Route.WorkInputState != "processed" {
		t.Fatalf("输入尚未消费 %+v", message.Route)
	}
	if len(readDeadLetters(t, f.fixture, domain.DeadLetterQuery{MessageID: input.SourceMessageID}).Items) != 0 {
		t.Fatal("已处理的任务输入被误判为未送达")
	}
}

func TestDeadLetterArchiveRespectsScopeDeletion(t *testing.T) {
	f := newFixture(t)
	sent := failedRoute(t, f, "库存明细", "offline")
	row := openDeadLetter(t, f, sent.Message.ID)
	item := domain.DeadLetterItem{ID: row.ID}
	actOnLetters(t, f, "archive-item", domain.DeadLetterArchive, item)
	archived := true
	channel, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive-channel"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ResolveDeadLetters(f.ctx, f.scope, domain.DeadLetterInput{Action: domain.DeadLetterReplay, Items: []domain.DeadLetterItem{item}}, key("archive-denied")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("频道归档后仍可处置 %v", err)
	}
	if _, err := f.s.DeleteScope(f.ctx, f.scope, domain.ScopeDeleteInput{ConfirmName: channel.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DeadLetters(f.ctx, f.scope, domain.DeadLetterQuery{State: "all"}); !errors.Is(err, domain.NotFound) {
		t.Fatalf("删除后仍能读取消息 %v", err)
	}
}

func TestDeadLetterFiltersImplicitRecipientsByOriginalReceipt(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "原负责人", domain.Permanent)
	task := openSubarea(t, f, "核对库存", owner.ID)
	const quote domain.ID = "base-question"
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(domain.Message{ID: quote, Scope: f.scope, SenderID: owner.ID, SourceKind: domain.SourceMember, Content: "上周的原始回复", CreatedAt: time.Now().UTC()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	owner.ProviderID = "offline"
	if _, err := f.s.SaveMember(f.ctx, f.scope, owner.ID, owner.MemberInput, key("offline")); err != nil {
		t.Fatal(err)
	}
	for _, input := range []domain.MessageInput{
		{Content: "子区核对进度", SubareaID: task.ID},
		{Content: "继续回答原问题", ReplyToMessageID: quote},
	} {
		sent := f.routedMessage(t, input, key(input.Content), fixtureRouteSpec{})
		query := domain.DeadLetterQuery{Stage: domain.DeadLetterRoute, MessageID: sent.Message.ID, RecipientMemberID: owner.ID}
		rows := readDeadLetters(t, f, query)
		if len(rows.Items) != 1 || !slices.Equal(rows.Items[0].RecipientMemberIDs, []domain.ID{owner.ID}) ||
			len(rows.Items[0].History) != 1 || !slices.Equal(rows.Items[0].History[0].RecipientMemberIDs, []domain.ID{owner.ID}) {
			t.Fatalf("隐式收件人未从路由回执恢复 %+v %+v", sent.Message.Route, rows)
		}
	}
}

func TestDeadLetterCannotBypassDirectedBudget(t *testing.T) {
	f := newFixture(t)
	first := f.member(t, "甲", domain.Permanent)
	second := f.member(t, "乙", domain.Permanent)
	extra := f.member(t, "丙", domain.Permanent)
	budgetedDiscussionChannel(t, f, 1)
	group := f.routedMessage(t, domain.MessageInput{Content: "核实报告的来源", RecipientMemberIDs: []domain.ID{first.ID, second.ID}}, key("budgeted"), fixtureRouteSpec{})
	row := openDeadLetter(t, f, group.Message.ID)
	if row.CanReplay || row.CanReassign || row.Advice == "" || !slices.Equal(row.RecipientMemberIDs, []domain.ID{second.ID}) {
		t.Fatalf("受限投递被视作普通聊天 %+v", row)
	}
	got := actOnLetters(t, f, "budget-bypass", domain.DeadLetterReplay, domain.DeadLetterItem{ID: row.ID, RecipientMemberIDs: []domain.ID{extra.ID}})
	if got[0].Status != domain.DeadLetterSkipped {
		t.Fatalf("重放绕过协作额度 %+v", got)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		usage, err := r.RootBudgetUsage(f.scope, group.Message.ID, "", "", time.Now().UTC())
		if err == nil && (usage.DirectedWakeups != 1 || usage.Turns != 0) {
			t.Fatalf("协作预算发生变化 %+v", usage)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
