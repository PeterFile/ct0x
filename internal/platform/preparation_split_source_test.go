package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

const preparationInstructions = "按批次列出待复核的样本\n父任务要求：使用随表附送的核对表"

func TestPreparationSplitUsesCurrentParentSources(t *testing.T) {
	t.Run("correction_before_split", func(t *testing.T) { checkPreparationSplitSources(t, false, false, preparationInstructions) })
	t.Run("correction_after_split", func(t *testing.T) { checkPreparationSplitSources(t, true, false, preparationInstructions) })
	t.Run("legacy_r6_after_split", func(t *testing.T) { checkPreparationSplitSources(t, true, true, preparationInstructions) })
	t.Run("legacy_r6_without_description", func(t *testing.T) { checkPreparationSplitSources(t, true, true, "") })
}

func checkPreparationSplitSources(t *testing.T, correctionAfterSplit, legacy bool, preparation string) {
	t.Helper()
	const routeProbe = "复核准备通知的可见内容"
	var hidden, visible string
	var routeCalls int
	f := newFixtureWithRouter(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		if !strings.Contains(req.Prompt(), routeProbe) {
			return fixtureDiscussion(ctx, req)
		}
		routeCalls++
		childVisible := strings.Contains(req.Prompt(), visible)
		movedVisible := strings.Contains(req.Prompt(), hidden)
		if !childVisible || movedVisible {
			t.Errorf("route prompt child title visible=%t, moved parent text visible=%t", childVisible, movedVisible)
		}
		return req.Decode(strings.NewReader(discussionRoute))
	}), "")
	api := libraryAPI(t, f)
	owner := f.member(t, "归档任务负责人", domain.Permanent)
	policy, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Tier: domain.ReadOnlyCollab, Enabled: true, AllowAutoText: true, AllowPreparation: true, MaxAdmissions: 2,
	}, key("preparation policy"))
	if err != nil {
		t.Fatal(err)
	}
	chat := func(idem string, input domain.MessageInput) domain.MessageResult {
		t.Helper()
		return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channelAPI(f.scope)+"/messages",
			idem, "", input), http.StatusCreated)
	}
	a := chat("topic-archive", domain.MessageInput{Content: "新话题：整理北区样本", ThreadID: f.fixtureTopic(t, "整理北区样本", "archive topic").ThreadID, Routing: domain.RoutePublic}).Message.Scope
	b := chat("topic-other", domain.MessageInput{Content: "新话题：整理其他样本", ThreadID: f.fixtureTopic(t, "整理其他样本", "other topic").ThreadID, Routing: domain.RoutePublic}).Message.Scope
	post := func(idem, text string) domain.Message {
		t.Helper()
		return chat(idem, domain.MessageInput{ThreadID: a.ThreadID, Content: text, Routing: domain.RoutePublic}).Message
	}
	goal := post("parent-goal", "目标：归档样本")
	acceptance := post("parent-acceptance", "验收：能回查登记页")
	kept := post("kept-constraint", "必须保留样本登记日期")
	moved := post("moved-constraint", "补充约束：标临时编号")
	f.seedThreadFact(t, goal, domain.ThreadGoal, 0)
	f.seedThreadFact(t, kept, domain.ThreadConstraint, 4)
	f.seedThreadFact(t, moved, domain.ThreadConstraint, 4)
	const start = "这就开始吧"
	routed := routeFixtureAPI(api, fixtureRouteSpec{Intent: routeproposal.BeginWork, Goal: "归档样本"})
	admitted := libraryResponse[domain.MessageResult](t, libraryRequest(t, routed, http.MethodPost, channelAPI(f.scope)+"/messages",
		"start-parent", "", domain.MessageInput{ThreadID: a.ThreadID, Content: start, RecipientMemberIDs: []domain.ID{owner.ID}}), http.StatusCreated)
	if admitted.Task != nil || admitted.Decision == nil || admitted.Decision.Kind != domain.AuthorizationDecision {
		t.Fatalf("the start proposal did not leave authorization to the user: %+v", admitted)
	}
	choice := 0
	approval, err := f.s.AnswerDecision(f.ctx, admitted.Decision.ID, domain.AnswerInput{Version: admitted.Decision.Version, OptionIndex: &choice}, key("approve parent preparation"))
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := f.s.Tasks(f.ctx, a, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("parent work was not created after approval: %+v %v", tasks, err)
	}
	parent, err := f.s.Task(f.ctx, a, tasks.Items[0].ID)
	if err != nil || parent.Mandate == nil || parent.Assignment == nil || parent.Assignment.MemberID != owner.ID ||
		parent.Mandate.PolicyRevision != policy.Revision || parent.Mandate.OriginMessageID != approval.AnswerMessageID ||
		!strings.Contains(parent.Description, moved.Content) || !strings.Contains(parent.Description, kept.Content) ||
		!strings.Contains(parent.Mandate.Description, moved.Content) || !strings.Contains(parent.Mandate.Description, kept.Content) {
		t.Fatalf("parent admission did not seal the original discussion and authority: %+v, %v", parent, err)
	}

	running := make(chan taskRun, 2)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		release := make(chan struct{})
		running <- taskRun{request: req, identity: identity, release: release}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return receipt, nil
	}
	next := func() taskRun {
		t.Helper()
		select {
		case run := <-running:
			return run
		case <-time.After(4 * time.Second):
			t.Fatal("expected a task request at the offline provider")
			return taskRun{}
		}
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	parentRun := next()
	if parentRun.identity.TaskID != parent.ID || parentRun.identity.Scope != a || parentRun.identity.MemberID != owner.ID ||
		parentRun.identity.AttemptID == "" || !strings.Contains(parentRun.request.Prompt, moved.Content) {
		t.Fatalf("parent did not run with its originally visible input and authority: %+v", parentRun.identity)
	}
	correct := func() {
		t.Helper()
		correction := libraryResponse[domain.ThreadCorrection](t, libraryRequest(t, api, http.MethodPost, channelAPI(a)+"/threads/corrections",
			"correct-parent-constraint", "", domain.ThreadCorrectionInput{MessageID: moved.ID, ThreadID: b.ThreadID}), http.StatusCreated)
		if correction.PreviousThreadID != a.ThreadID || correction.ThreadID != b.ThreadID {
			t.Fatalf("could not move the parent constraint: %+v", correction)
		}
	}
	if !correctionAfterSplit {
		correct()
	}

	const childTitle = "准备可复核的条目表"
	const criterion = "清单各项可以回查"
	input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "split-preparation"},
		Title: childTitle, Description: preparation, Acceptance: criterion}
	parentRequirements := admitted.Message.Content + "\n" + goal.Content
	var child domain.Task
	if legacy {
		child = seedLegacyPreparation(t, f, parent, input, parentRequirements, moved, kept, "r6", domain.WakeupPending)
	} else {
		child, err = policyMCP[domain.Task](t, api, parentRun.request.MCPToken, domain.ToolCreateTask, input)
		if err != nil || child.ID == "" {
			t.Fatalf("authorized member could not create a preparation task: %+v, %v", child, err)
		}
	}
	detail, err := f.s.Task(f.ctx, a, child.ID)
	if err != nil || detail.Mandate == nil || detail.Assignment == nil || detail.Assignment.MemberID != owner.ID || detail.WorkspaceWrite ||
		detail.Mandate.Scope != a || detail.Mandate.AuthorityKind != domain.PolicyAuthority || detail.Mandate.PolicyRevision != policy.Revision ||
		detail.Mandate.ParentTaskID != parent.ID || detail.Mandate.ParentMandateID != parent.Mandate.ID || len(detail.Mandate.GrantIDs) != 0 {
		t.Fatalf("preparation task did not inherit the same-topic, read-only authority: %+v, %v", detail, err)
	}
	noticeQuery := url.Values{"thread_id": {string(a.ThreadID)}, "message_id": {string(detail.Mandate.OriginMessageID)}}
	noticePath := channelAPI(a) + "/history?" + noticeQuery.Encode()
	readNotice := func() domain.Page[domain.Message] {
		t.Helper()
		return libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, http.MethodGet, noticePath, "", "", nil), http.StatusOK)
	}
	notice := readNotice()
	if len(notice.Items) != 1 || notice.Items[0].SenderID != owner.ID || notice.Items[0].SourceKind != domain.SourceMember {
		t.Fatalf("expected a stored member notice for the preparation task: %+v", notice)
	}
	var quote, memberMessage domain.Message
	if legacy {
		quote = chat("quote-legacy-notice", domain.MessageInput{ThreadID: a.ThreadID, Content: "记录这条准备通知", Routing: domain.RoutePublic,
			ReplyToMessageID: notice.Items[0].ID}).Message
		if !strings.Contains(quote.QuoteExcerpt, moved.Content) {
			t.Fatalf("fixture did not record the legacy quote: %+v", quote)
		}
		sent, err := policyMCP[domain.MessageResult](t, api, parentRun.request.MCPToken, domain.ToolSendMessage, domain.ToolSendMessageInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "ordinary-member-message"}, Content: "准备子任务：这是成员发出的普通记录\n父任务要求：按示例编号",
		})
		if err != nil || sent.Message.ID == "" {
			t.Fatalf("could not send the ordinary member message: %+v, %v", sent, err)
		}
		memberMessage = sent.Message
	}
	if correctionAfterSplit {
		correct()
	}
	confirmedNotice := readNotice()
	if len(confirmedNotice.Items) != 1 || confirmedNotice.Items[0] != notice.Items[0] {
		t.Fatalf("thread correction changed the original preparation notice: %+v", confirmedNotice)
	}
	close(parentRun.release)

	historical, err := f.s.Task(f.ctx, a, parent.ID)
	if err != nil || historical.Mandate == nil || historical.Title != parent.Title || historical.Description != parent.Description ||
		historical.Acceptance != parent.Acceptance || historical.Mandate.ID != parent.Mandate.ID ||
		historical.Mandate.Description != parent.Mandate.Description {
		t.Fatalf("preparation changed the historical parent task or mandate: %+v, %v", historical, err)
	}

	history, err := f.s.History(f.ctx, a, domain.HistoryQuery{Text: moved.Content})
	if err != nil {
		t.Fatal(err)
	}
	if legacy {
		if len(history.Items) != 1 || history.Items[0] != notice.Items[0] {
			t.Fatalf("user history lost the original r6 raw notice: %+v", history)
		}
	} else if len(history.Items) != 0 {
		t.Errorf("new split notice copied parent constraint %q", moved.Content)
	}
	movedHistory, err := f.s.History(f.ctx, b, domain.HistoryQuery{MessageID: moved.ID})
	if err != nil || len(movedHistory.Items) != 1 || movedHistory.Items[0].Content != moved.Content {
		t.Errorf("topic B lost the original constraint: %+v, %v", movedHistory, err)
	}
	if !legacy && (child.Description != preparation || detail.Mandate.Description != preparation) {
		t.Errorf("new preparation task and mandate did not store just the preparation instructions: %q, %q", child.Description, detail.Mandate.Description)
	}
	if !legacy {
		for _, source := range []domain.Message{goal, acceptance, kept} {
			if strings.Contains(notice.Items[0].Content, source.Content) {
				t.Errorf("new preparation notice copied parent source %q", source.Content)
			}
		}
	}

	childRun := next()
	defer close(childRun.release)
	if childRun.identity.TaskID != child.ID || childRun.identity.Scope != a || childRun.identity.MemberID != owner.ID ||
		childRun.identity.AssignmentID != detail.Assignment.ID || childRun.identity.AttemptID == "" || childRun.identity.TurnID == parentRun.identity.TurnID {
		t.Fatalf("child provider request lost the preparation attempt and scope: %+v", childRun.identity)
	}
	var packet struct {
		Scope       domain.Scope         `json:"scope"`
		Pending     []domain.Message     `json:"pending"`
		History     []domain.Message     `json:"history"`
		Summary     *contextpack.Summary `json:"summary"`
		ThreadState struct {
			Facts []domain.ThreadFact `json:"facts"`
		} `json:"thread_state"`
	}
	if err := json.Unmarshal([]byte(childRun.request.Prompt), &packet); err != nil || packet.Scope != a {
		t.Fatalf("child provider request did not carry a same-topic packet: %+v, %v", packet.Scope, err)
	}
	if len(packet.Pending) != 1 || packet.Pending[0].ID != detail.Mandate.OriginMessageID ||
		packet.Pending[0].Sequence != notice.Items[0].Sequence || packet.Pending[0].SenderID != owner.ID {
		t.Fatalf("child provider did not receive the original preparation trigger: %+v", packet.Pending)
	}
	if strings.Contains(childRun.request.Prompt, moved.Content) || strings.Contains(childRun.request.Prompt, string(moved.ID)) {
		t.Errorf("child provider trigger republished moved parent constraint %q", moved.Content)
	}
	if !slices.ContainsFunc(packet.ThreadState.Facts, func(f domain.ThreadFact) bool {
		return f.Scope == a && f.SourceMessageID == kept.ID && f.SourceSequence == kept.Sequence && f.Content == kept.Content
	}) {
		t.Errorf("child provider lost the same-topic constraint and its source %q", kept.Content)
	}
	for _, want := range []string{goal.Content, acceptance.Content, kept.Content, childTitle, criterion} {
		if !strings.Contains(childRun.request.Prompt, want) {
			t.Errorf("child provider request omitted the current input %q", want)
		}
	}
	for _, want := range []string{childTitle, preparation, criterion} {
		if !strings.Contains(packet.Pending[0].Content, want) {
			t.Errorf("child provider lost the child-specific preparation input %q", want)
		}
	}
	run, err := f.s.AgentRun(f.ctx, childRun.identity.TurnID)
	if err != nil || run.Trigger == nil || *run.Trigger != notice.Items[0] {
		t.Fatalf("run receipt lost its original preparation trigger: %+v, %v", run.Trigger, err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		delivery, err := r.Delivery(a, run.DeliveryID)
		if err == nil && (delivery.MessageID != notice.Items[0].ID || delivery.RecipientMemberID != owner.ID ||
			delivery.State != domain.DeliveryAccepted || delivery.AckedAt == nil) {
			t.Errorf("provider acceptance lost the original delivery: %+v", delivery)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	read, err := policyMCP[domain.Page[domain.Message]](t, api, childRun.request.MCPToken, domain.ToolReadChannel, domain.ToolPage{})
	if err != nil || !slices.ContainsFunc(read.Items, func(m domain.Message) bool { return m.ID == kept.ID && m.Content == kept.Content }) {
		t.Fatalf("child's channel read lost its visible constraint: %+v, %v", read, err)
	}
	if slices.ContainsFunc(read.Items, func(m domain.Message) bool {
		return m.ID == moved.ID || strings.Contains(m.Content, moved.Content)
	}) {
		t.Errorf("child channel read exposed moved parent constraint %q", moved.Content)
	}
	if legacy {
		if packet.Summary == nil || packet.Summary.CoverageAnchor.ID != notice.Items[0].ID || len(packet.Summary.Statements) != 1 ||
			!strings.Contains(packet.Summary.Statements[0].Text, childTitle) {
			t.Fatalf("provider lost the original r6 summary reference: %+v", packet.Summary)
		}
		for _, messages := range [][]domain.Message{packet.History, read.Items} {
			if !slices.ContainsFunc(messages, func(m domain.Message) bool { return m == memberMessage }) ||
				!slices.ContainsFunc(messages, func(m domain.Message) bool {
					return m.ID == quote.ID && m.ReplyToMessageID == notice.Items[0].ID && m.QuoteExcerpt == packet.Pending[0].Content
				}) {
				t.Errorf("model history lost the ordinary member text or safe quote from the original notice")
			}
		}
		byID, err := policyMCP[domain.Page[domain.Message]](t, api, childRun.request.MCPToken, domain.ToolReadHistory,
			domain.ToolReadHistoryInput{MessageID: notice.Items[0].ID})
		if err != nil || len(byID.Items) != 1 || byID.Items[0] != packet.Pending[0] {
			t.Fatalf("direct model history read changed the r6 trigger or restored its stale text: %+v, %v", byID, err)
		}
		matches, err := policyMCP[domain.Page[domain.Message]](t, api, childRun.request.MCPToken, domain.ToolSearchHistory,
			domain.ToolSearchHistoryInput{Query: moved.Content})
		if err != nil || len(matches.Items) != 0 {
			t.Fatalf("model history search exposed the moved r6 constraint: %+v, %v", matches, err)
		}
		hidden, visible = moved.Content, childTitle
		for _, reply := range []domain.ID{"", notice.Items[0].ID} {
			out := chat("route-preparation-notice"+string(reply), domain.MessageInput{ThreadID: a.ThreadID, ReplyToMessageID: reply, Content: routeProbe})
			if out.Message.Route == nil || out.Message.Route.Status != domain.MessageRouteResolved {
				t.Fatalf("route failed to interpret the reconstructed notice: %+v", out)
			}
		}
		if routeCalls != 2 {
			t.Fatalf("tested %d route prompts, want 2", routeCalls)
		}
		if preparation != "" {
			checkPreparationSearchPages(t, f, api, childRun, parent, input, parentRequirements, moved, kept, packet.Pending[0])
		}
		sent, err := policyMCP[domain.MessageResult](t, api, childRun.request.MCPToken, domain.ToolSendMessage, domain.ToolSendMessageInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: "member-quote-legacy"}, ReplyToMessageID: notice.Items[0].ID, Content: "已核对准备事项",
		})
		if err != nil || sent.Message.QuoteExcerpt != packet.Pending[0].Content {
			t.Fatalf("model reply receipt exposed the original r6 quote: %+v, %v", sent, err)
		}
		if !t.Failed() {
			t.Log("r6 retained the user-visible notice and limited model-facing history, quote, and summary to child-specific text")
		}
	}
	t.Logf("notice sequence %d retained its delivery and receipt", notice.Items[0].Sequence)
}

func checkPreparationSearchPages(t *testing.T, f fixture, api *http.Server, childRun taskRun, parent domain.TaskDetails,
	in domain.ToolCreateTaskInput, parentRequirements string, moved, kept, currentNotice domain.Message) {
	t.Helper()
	const pageLimit = 2
	scope := childRun.identity.Scope
	searchPayload := func(t *testing.T, text, before string) json.RawMessage {
		t.Helper()
		payload, err := policyMCP[json.RawMessage](t, api, childRun.request.MCPToken, domain.ToolSearchHistory,
			domain.ToolSearchHistoryInput{ToolPage: domain.ToolPage{Limit: pageLimit, Before: before}, Query: text})
		if err != nil {
			t.Fatalf("model history search failed: %v", err)
		}
		return payload
	}
	search := func(t *testing.T, text, before string) domain.Page[domain.Message] {
		t.Helper()
		var page domain.Page[domain.Message]
		if err := json.Unmarshal(searchPayload(t, text, before), &page); err != nil {
			t.Fatalf("invalid model history page: %v", err)
		}
		return page
	}
	seedHidden := func(t *testing.T, name string) {
		t.Helper()
		previous := domain.ToolCreateTaskInput{Title: "校对旧样本", Description: "重查编号", Acceptance: "列出核对记录"}
		seedLegacyPreparation(t, f, parent, previous, parentRequirements, moved, kept, name, domain.WakeupSettled)
	}
	t.Run("only_legacy_copies", func(t *testing.T) {
		for i := range 3 {
			seedHidden(t, fmt.Sprintf("r6-hidden-%d", i))
		}
		query := url.Values{"thread_id": {string(scope.ThreadID)}, "q": {moved.Content}, "limit": {strconv.Itoa(pageLimit)}}
		raw := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, http.MethodGet,
			channelAPI(scope)+"/history?"+query.Encode(), "", "", nil), http.StatusOK)
		if len(raw.Items) != pageLimit || raw.NextCursor == "" {
			t.Fatalf("fixture should have more original r6 matches than the page limit: %+v", raw)
		}
		empty := searchPayload(t, "不存在的复核索引 000000", "")
		onlyLegacy := searchPayload(t, moved.Content, "")
		if string(empty) != `{"items":[],"next_cursor":""}` || string(onlyLegacy) != string(empty) {
			t.Errorf("model search distinguished legacy-only matches %s from no matches %s", onlyLegacy, empty)
		}
		if page := search(t, in.Description, ""); !slices.Equal(page.Items, []domain.Message{currentNotice}) || page.NextCursor != "" {
			t.Errorf("model search lost the actual preparation instructions: %+v", page)
		}
	})
	t.Run("visible_matches_between_legacy_copies", func(t *testing.T) {
		var visible []domain.Message
		for i := range 5 {
			id := fmt.Sprintf("history-result-%d", i)
			seedHidden(t, "r6-between-"+id)
			result := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channelAPI(scope)+"/messages",
				id, "", domain.MessageInput{ThreadID: scope.ThreadID, Routing: domain.RoutePublic,
					Content: fmt.Sprintf("第 %d 条复核结果引用“%s”", i+1, moved.Content)}), http.StatusCreated)
			visible = append(visible, result.Message)
		}
		slices.Reverse(visible)
		var all []domain.Message
		var cursor string
		for offset := 0; offset < len(visible); offset += pageLimit {
			end := min(offset+pageLimit, len(visible))
			want := visible[offset:end]
			var wantCursor string
			if end < len(visible) {
				wantCursor = strconv.FormatInt(want[len(want)-1].Sequence, 10)
			}
			page := search(t, moved.Content, cursor)
			if !slices.Equal(page.Items, want) || page.NextCursor != wantCursor {
				t.Fatalf("page %d got %d items and cursor %q, want %d descending visible items and cursor %q",
					offset/pageLimit+1, len(page.Items), page.NextCursor, len(want), wantCursor)
			}
			all = append(all, page.Items...)
			cursor = page.NextCursor
		}
		if !slices.Equal(all, visible) {
			t.Fatal("pagination skipped or repeated visible results")
		}
		t.Log("five visible results paged 2/2/1 with no cursor after the last result")
	})
}

func seedLegacyPreparation(t *testing.T, f fixture, parent domain.TaskDetails, in domain.ToolCreateTaskInput, parentRequirements string, moved, kept domain.Message,
	prefix string, state domain.WakeupState) domain.Task {
	t.Helper()
	scope, owner := parent.Mandate.Scope, parent.Assignment.MemberID
	at := time.Now().UTC()
	description := "父任务目标：" + parent.Title + "\n父任务要求：" + parentRequirements + "\n父任务验收：" + parent.Acceptance +
		"\n" + moved.Content + "\n" + kept.Content + "\n准备事项：" + in.Description
	child := domain.Task{ID: domain.ID(prefix + "-child"), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, CreatedAt: at, Status: domain.TaskOpen, Revision: 1,
		TaskInput: domain.TaskInput{Title: in.Title, Description: description, Acceptance: in.Acceptance, ThreadID: scope.ThreadID,
			Kind: domain.GeneralTask, AssigneeMemberID: owner}}
	err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		notice, err := tx.InsertMessage(domain.Message{ID: domain.ID(prefix + "-notice"), Scope: scope, SenderID: owner, SourceKind: domain.SourceMember, CreatedAt: at,
			Content: "准备子任务：" + in.Title + "\n" + description + "\n验收条件：" + in.Acceptance})
		if err != nil {
			return err
		}
		if in.Description != "" {
			payload, err := json.Marshal(domain.TaskTextSources{PreparationDescription: in.Description})
			if err != nil {
				return err
			}
			if err := tx.InsertAudit(domain.AuditEvent{ID: domain.ID(prefix + "-notice-audit"), Scope: scope, ActorID: domain.Platform, Type: domain.TaskTextSourcesEvent,
				EntityType: "message", EntityID: notice.ID, Payload: payload, CreatedAt: at}); err != nil {
				return err
			}
		}
		if err := tx.SaveTask(child); err != nil {
			return err
		}
		if err := tx.LinkTask(scope, child.ID, at); err != nil {
			return err
		}
		mandate := domain.Mandate{ID: domain.ID(prefix + "-child-mandate"), Scope: scope, TaskID: child.ID, TaskRevision: child.Revision, AuthorityGeneration: 1,
			AuthorityKind: domain.PolicyAuthority, PolicyRevision: parent.Mandate.PolicyRevision, OriginMessageID: notice.ID, ParentMandateID: parent.Mandate.ID,
			Objective: in.Title, Description: description, Acceptance: in.Acceptance, AssigneeMemberID: owner, Status: domain.MandateActive, CreatedAt: at}
		if err := tx.InsertMandate(mandate); err != nil {
			return err
		}
		assignment := domain.Assignment{ID: domain.ID(prefix + "-child-assignment"), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
			TaskID: child.ID, MandateID: mandate.ID, MemberID: owner, Status: domain.AssignmentActive, CreatedAt: at}
		if err := tx.SaveAssignment(assignment); err != nil {
			return err
		}
		if err := tx.InsertThreadFact(domain.ThreadFact{Scope: scope, TaskID: child.ID, TaskRevision: child.Revision, Revision: 1, Kind: domain.ThreadGoal,
			Content: in.Title, SourceMessageID: notice.ID, SourceSequence: notice.Sequence, ConfirmedAt: at}); err != nil {
			return err
		}
		delivery := domain.Delivery{ID: domain.ID(prefix + "-notice-delivery"), Scope: scope, MessageID: notice.ID,
			RecipientMemberID: owner, State: domain.DeliveryQueued, CreatedAt: at}
		if state == domain.WakeupSettled {
			delivery.State, delivery.AckedAt = domain.DeliveryAccepted, &at
		}
		if err := tx.InsertDelivery(delivery); err != nil {
			return err
		}
		if err := tx.SaveWakeup(domain.Wakeup{ID: domain.ID(prefix + "-notice-wakeup"), Scope: scope, DeliveryID: delivery.ID, MemberID: owner, TaskID: child.ID,
			AssignmentID: assignment.ID, Reason: "authorized_work", State: state, CreatedAt: at, UpdatedAt: at}); err != nil || state != domain.WakeupPending {
			return err
		}
		source := contextpack.Source{Scope: scope, ID: notice.ID, Sequence: notice.Sequence}
		summary := contextpack.Summary{
			Scope: scope, Version: contextpack.LegacySummaryVersion, CoverageAnchor: source,
			Statements: []contextpack.Statement{
				{Kind: "observation", Text: "历史消息摘录：" + moved.Content, Sources: []contextpack.Source{source}},
			},
		}
		data, err := json.Marshal(summary)
		if err != nil {
			return err
		}
		session, err := tx.MemberSession(scope, owner)
		if err != nil {
			return err
		}
		session.CompactionSummaryJSON = string(data)
		session.DeliveredThroughSequence, session.CompactedThroughSequence, session.CompactedThroughMessageID = notice.Sequence, notice.Sequence, notice.ID
		return tx.SaveSession(session)
	})
	if err != nil {
		t.Fatal(err)
	}
	return child
}
