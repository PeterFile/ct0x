package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestPreparationSplitUsesCurrentParentSources(t *testing.T) {
	f := newFixture(t)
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
	a := chat("topic-archive", domain.MessageInput{Content: "新话题：整理北区样本", Routing: domain.RoutePublic}).Message.Scope
	b := chat("topic-other", domain.MessageInput{Content: "新话题：整理其他样本", Routing: domain.RoutePublic}).Message.Scope
	post := func(idem, text string) domain.Message {
		t.Helper()
		return chat(idem, domain.MessageInput{ThreadID: a.ThreadID, Content: text, Routing: domain.RoutePublic}).Message
	}
	goal := post("parent-goal", "目标：按批次整理白桦样本")
	acceptance := post("parent-acceptance", "验收：列出每份样本的登记页")
	kept := post("kept-constraint", "必须保留样本登记日期")
	moved := post("moved-constraint", "补充约束：注明南区临时归档编号")
	const start = "按刚才讨论的开始做"
	admitted := chat("start-parent", domain.MessageInput{ThreadID: a.ThreadID, Content: start, RecipientMemberIDs: []domain.ID{owner.ID}})
	if admitted.Task == nil || admitted.Decision != nil {
		t.Fatalf("ordinary chat did not admit the parent task: %+v", admitted)
	}
	parent, err := f.s.Task(f.ctx, a, admitted.Task.ID)
	if err != nil || parent.Mandate == nil || parent.Assignment == nil || parent.Assignment.MemberID != owner.ID ||
		parent.Mandate.PolicyRevision != policy.Revision || parent.Mandate.OriginMessageID != admitted.Message.ID ||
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
	correctFactSource(t, f, moved, b)

	const childTitle = "准备可复核的条目表"
	const preparation = "按批次列出待复核的样本"
	const criterion = "清单各项可以回查"
	child, err := policyMCP[domain.Task](t, api, parentRun.request.MCPToken, domain.ToolCreateTask, domain.ToolCreateTaskInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "split-preparation"}, Title: childTitle, Description: preparation, Acceptance: criterion,
	})
	if err != nil || child.ID == "" {
		t.Fatalf("authorized member could not create a preparation task: %+v, %v", child, err)
	}
	close(parentRun.release)
	detail, err := f.s.Task(f.ctx, a, child.ID)
	if err != nil || detail.Mandate == nil || detail.Assignment == nil || detail.Assignment.MemberID != owner.ID || detail.WorkspaceWrite ||
		detail.Mandate.Scope != a || detail.Mandate.AuthorityKind != domain.PolicyAuthority || detail.Mandate.PolicyRevision != policy.Revision ||
		detail.Mandate.ParentTaskID != parent.ID || detail.Mandate.ParentMandateID != parent.Mandate.ID || len(detail.Mandate.GrantIDs) != 0 {
		t.Fatalf("preparation task did not inherit the same-topic, read-only authority: %+v, %v", detail, err)
	}
	historical, err := f.s.Task(f.ctx, a, parent.ID)
	if err != nil || historical.Mandate == nil || historical.Title != parent.Title || historical.Description != parent.Description ||
		historical.Acceptance != parent.Acceptance || historical.Mandate.ID != parent.Mandate.ID ||
		historical.Mandate.Description != parent.Mandate.Description {
		t.Fatalf("preparation changed the historical parent task or mandate: %+v, %v", historical, err)
	}

	notice, err := f.s.History(f.ctx, a, domain.HistoryQuery{MessageID: detail.Mandate.OriginMessageID})
	if err != nil || len(notice.Items) != 1 || notice.Items[0].SenderID != owner.ID || notice.Items[0].SourceKind != domain.SourceMember {
		t.Fatalf("expected a stored member notice for the preparation task: %+v, %v", notice, err)
	}
	history, err := f.s.History(f.ctx, a, domain.HistoryQuery{Text: moved.Content})
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Items) != 0 {
		t.Errorf("topic A persisted moved parent constraint %q in %d message(s)", moved.Content, len(history.Items))
	}
	if strings.Contains(child.Description, moved.Content) || strings.Contains(detail.Mandate.Description, moved.Content) {
		t.Errorf("preparation task and mandate captured moved parent constraint %q", moved.Content)
	}

	childRun := next()
	defer close(childRun.release)
	if childRun.identity.TaskID != child.ID || childRun.identity.Scope != a || childRun.identity.MemberID != owner.ID ||
		childRun.identity.AssignmentID != detail.Assignment.ID || childRun.identity.AttemptID == "" || childRun.identity.TurnID == parentRun.identity.TurnID {
		t.Fatalf("child provider request lost the preparation attempt and scope: %+v", childRun.identity)
	}
	var packet struct {
		Scope   domain.Scope     `json:"scope"`
		Pending []domain.Message `json:"pending"`
	}
	if err := json.Unmarshal([]byte(childRun.request.Prompt), &packet); err != nil || packet.Scope != a {
		t.Fatalf("child provider request did not carry a same-topic packet: %+v, %v", packet.Scope, err)
	}
	if !slices.ContainsFunc(packet.Pending, func(m domain.Message) bool {
		return m.ID == detail.Mandate.OriginMessageID && m.Content == notice.Items[0].Content
	}) {
		t.Fatalf("child provider did not receive the recorded preparation trigger: %+v", packet.Pending)
	}
	if strings.Contains(childRun.request.Prompt, moved.Content) || strings.Contains(childRun.request.Prompt, string(moved.ID)) {
		t.Errorf("child provider trigger republished moved parent constraint %q", moved.Content)
	}
	for _, want := range []string{goal.Content, acceptance.Content, kept.Content, childTitle, preparation, criterion} {
		if !strings.Contains(notice.Items[0].Content, want) || !strings.Contains(childRun.request.Prompt, want) {
			t.Errorf("preparation notice or provider request omitted the current input %q", want)
		}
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
	if !t.Failed() {
		t.Log("topic A history and the child provider trigger kept current sources; the historical parent snapshot retains the corrected text")
	}
}
