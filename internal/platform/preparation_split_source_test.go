package platform_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestPreparationSplitUsesCurrentParentSources(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "归档任务负责人", domain.Permanent)
	policy, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Tier: domain.ReadOnlyCollab, Enabled: true, AllowAutoText: true, AllowPreparation: true, MaxAdmissions: 2,
	}, key("preparation policy"))
	if err != nil {
		t.Fatal(err)
	}
	goal := f.message(t, domain.MessageInput{Content: "目标：归档北区样本，保留登记日期", RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("parent objective")).Message
	admitted := f.routedMessage(t, domain.MessageInput{Content: "开始整理归档样本", ReplyToMessageID: goal.ID}, key("start parent"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal.Content, ObjectiveText: goal.Content, SpeakerNames: []string{owner.Name}})
	parent := approveFixtureTask(t, f, admitted, "approve parent")
	add := func(text string, mode domain.WorkConstraintMode) domain.TaskWorkInput {
		t.Helper()
		input, err := f.s.AddWorkInput(f.ctx, f.scope, parent.ID, domain.WorkInput{Content: text, Constraint: text,
			ConstraintMode: mode, DirectoryLimit: domain.WorkNoDirectory}, key(text))
		if err != nil {
			t.Fatal(err)
		}
		return input
	}
	old := add("给北区样本标临时编号", domain.AppendWorkConstraint)
	recent := add("停用临时编号，保留登记日期", domain.ReplaceWorkConstraint)
	const noise = "南区样本的闲聊消息"
	f.message(t, domain.MessageInput{Content: noise, RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("unrelated message"))
	run := startOfflineTask(t, f, parent.ID)
	if strings.Contains(run.request.Prompt, noise) || !strings.Contains(run.request.Prompt, recent.Content) {
		t.Fatalf("parent prompt does not reflect current constraints: %s", run.request.Prompt)
	}
	api := libraryAPI(t, f)
	in := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "split-preparation"},
		Title: "准备可复核的条目表", Description: "从北区样本整理登记页", Requirement: "清单各项可以回查"}
	forged := in
	forged.IdempotencyKey = "forged-requirement"
	forged.RequirementMessageID, forged.RequirementQuote = goal.ID, "保留登记日期"
	rejected := libraryRequest(t, api, http.MethodPost, domain.MemberMCPPath, "", run.request.MCPToken, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": domain.ToolCreateTask, "arguments": forged},
	})
	if got := libraryResponse[libraryRPCResult](t, rejected, http.StatusOK); got.Error.Code != -32602 {
		t.Fatalf("拆分准备工作不能伪装成用户要求，错误码 %d", got.Error.Code)
	}
	child, err := policyMCP[domain.Task](t, api, run.request.MCPToken, domain.ToolCreateTask, in)
	if err != nil || child.ID == "" || child.WorkspaceWrite || child.Requirement != in.Requirement {
		t.Fatalf("authorized preparation = %+v, %v", child, err)
	}
	childDetail, err := f.s.Task(f.ctx, f.scope, child.ID)
	if err != nil || childDetail.Assignment == nil || childDetail.Assignment.MemberID != owner.ID ||
		childDetail.Mandate == nil || childDetail.Mandate.ParentTaskID != parent.ID || childDetail.Mandate.Requirement != in.Requirement ||
		childDetail.Mandate.PolicyRevision != policy.Revision || len(childDetail.Mandate.GrantIDs) != 0 {
		t.Fatalf("child did not inherit scoped preparation authority: %+v, %v", childDetail, err)
	}
	facts := taskContextFacts(t, f, f.scope, child.ID)
	if !slices.ContainsFunc(facts, func(fact domain.ContextFact) bool {
		return fact.TaskID == child.ID && fact.SourceMessageID == recent.SourceMessageID && fact.Content == recent.Content
	}) || slices.ContainsFunc(facts, func(fact domain.ContextFact) bool {
		return fact.SourceMessageID == old.SourceMessageID || strings.Contains(fact.Content, noise)
	}) {
		t.Fatalf("child received stale or unlinked context: %+v", facts)
	}
	replayed, err := policyMCP[domain.Task](t, api, run.request.MCPToken, domain.ToolCreateTask, in)
	if err != nil || replayed.ID != child.ID {
		t.Fatalf("replay changed the preparation task: %+v, %v", replayed, err)
	}
}
