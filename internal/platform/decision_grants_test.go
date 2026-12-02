package platform_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestConsoleWorkspaceGrantMutationInvalidatesAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, request string
		changeInPlace bool
	}{
		{"revoke and grant", "请修改文件 GRANT-101。", false},
		{"replace", "请调查 GRANT-101 的目录样本。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "执行成员", domain.Permanent)
			old := writeGrant(t, f, member.ID, "original grant")
			otherMember := f.member(t, "另一位成员", domain.Permanent)
			otherGrant := writeGrant(t, f, otherMember.ID, "unrelated grant")
			other := f.message(t, domain.MessageInput{Content: "请修改文件 GRANT-102。", RecipientMemberIDs: []domain.ID{otherMember.ID}}, key("other request"))
			grantDecisionChoice(t, other.Decision, otherGrant)
			in := domain.MessageInput{Content: tc.request, RecipientMemberIDs: []domain.ID{member.ID}}
			original := f.message(t, in, key("original request"))
			choice := grantDecisionChoice(t, original.Decision, old)
			events := consoleEvents(t, f, f.scope)

			var replacement domain.WorkspaceGrant
			if tc.changeInPlace {
				var err error
				replacement, err = f.s.SaveGrant(f.ctx, f.scope, old.ID,
					domain.GrantInput{MemberID: member.ID, Root: t.TempDir(), Scope: domain.ReadOnly}, key("edit original grant"))
				if err != nil {
					t.Fatal(err)
				}
			} else if _, err := f.s.RevokeGrant(f.ctx, f.scope, old.ID, key("revoke original grant")); err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(drainConsoleEvents(events), func(e domain.Event) bool { return e.Type == domain.EventDecision }) {
				t.Error("workspace grant mutation did not publish an inbox refresh")
			}
			assertOnlyGrantDecisionPending(t, f, other.Decision.ID)
			if !tc.changeInPlace {
				replacement = writeGrant(t, f, member.ID, "replacement grant")
				assertOnlyGrantDecisionPending(t, f, other.Decision.ID)
			}

			_, err := f.s.AnswerDecision(f.ctx, original.Decision.ID,
				domain.AnswerInput{Version: original.Decision.Version, OptionIndex: &choice}, key("stale option"))
			if !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("old option returned %v, want precondition failure", err)
			}
			tasks, err := f.s.Tasks(f.ctx, original.Message.Scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 0 {
				t.Fatalf("stale decision created a task or tasks query failed: %v, %v", tasks.Items, err)
			}

			in.ThreadID = original.Message.ThreadID
			retry := f.message(t, in, key("new user request"))
			choice = grantDecisionChoice(t, retry.Decision, replacement)
			if retry.Task != nil || retry.Decision.ID == original.Decision.ID || retry.Decision.SourceMessageID != retry.Message.ID {
				t.Fatal("retried request must ask for a new decision tied to its own message before a task can start")
			}
			answer, err := f.s.AnswerDecision(f.ctx, retry.Decision.ID,
				domain.AnswerInput{Version: retry.Decision.Version, OptionIndex: &choice}, key("authorize replacement"))
			if err != nil {
				t.Fatal(err)
			}
			tasks, err = f.s.Tasks(f.ctx, retry.Message.Scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 1 {
				t.Fatalf("approval produced %d tasks, error %v", len(tasks.Items), err)
			}
			task, err := f.s.Task(f.ctx, retry.Message.Scope, tasks.Items[0].ID)
			if err != nil || task.Mandate == nil || task.Mandate.OriginMessageID != answer.AnswerMessageID ||
				!slices.Equal(task.Mandate.GrantIDs, []domain.ID{replacement.ID}) {
				t.Fatalf("new approval did not bind only its own replacement grant: %+v, %v", task.Mandate, err)
			}
		})
	}
}

func TestConsolePersistedWorkspaceGrantAuthorizationRefresh(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "执行成员", domain.Permanent)
	old := writeGrant(t, f, member.ID, "old grant")
	request := func(content, mutation string) *domain.Decision {
		return f.message(t, domain.MessageInput{Content: content, RecipientMemberIDs: []domain.ID{member.ID}}, key(mutation)).Decision
	}
	oldRequest := request("请修改文件 GRANT-201。", "old request")
	choice := grantDecisionChoice(t, oldRequest, old)
	replacement := writeGrant(t, f, member.ID, "new grant")
	stillValid := request("请修改文件 GRANT-202。", "two directory options")
	if stillValid == nil || !slices.ContainsFunc(stillValid.Question.Options, func(o domain.DecisionOption) bool {
		return o.Effect == "authorize" && o.GrantID == replacement.ID
	}) {
		t.Fatal("control decision must have an already pinned alternative")
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.RevokeGrant(f.scope, old.ID, time.Now().UTC())
	}); err != nil {
		t.Fatal(err)
	}

	assertOnlyGrantDecisionPending(t, f, stillValid.ID)
	dismiss := slices.IndexFunc(oldRequest.Question.Options, func(o domain.DecisionOption) bool { return o.Effect == "dismiss" })
	api := libraryAPI(t, f)
	path := "/api/v1/me/decisions/" + string(oldRequest.ID) + "/answer"
	for _, i := range []int{choice, dismiss} {
		in := domain.AnswerInput{Version: oldRequest.Version, OptionIndex: &i}
		effect := oldRequest.Question.Options[i].Effect
		response := libraryRequest(t, api, http.MethodPost, path, effect, "", in)
		if response.Code != http.StatusPreconditionFailed {
			t.Errorf("old persisted %s option returned HTTP %d, want 412", effect, response.Code)
		}
	}
}

func TestConsoleWorkspaceGrantProposalCoalescesOnlyWhileCurrent(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	old := writeGrant(t, f, identity.MemberID, "old draft grant")
	draft, err := f.s.CreateTask(f.ctx, identity.Scope, domain.TaskInput{Title: "目录更新", Acceptance: "通过复核", WorkspaceWrite: true}, key("draft"))
	if err != nil {
		t.Fatal(err)
	}
	first := consoleQuestion(t, f, identity, draft.ID, "需要写入", "propose first authorization")
	grantDecisionChoice(t, &first, old)
	repeated := consoleQuestion(t, f, identity, draft.ID, "需要写入", "repeat valid authorization")
	if repeated.ID != first.ID || repeated.Version != first.Version {
		t.Fatal("repeat of a current authorization should coalesce")
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.RevokeGrant(f.scope, old.ID, time.Now().UTC())
	}); err != nil {
		t.Fatal(err)
	}
	replacement := writeGrant(t, f, identity.MemberID, "new draft grant")
	next := consoleQuestion(t, f, identity, draft.ID, "需要写入", "propose replacement authorization")
	grantDecisionChoice(t, &next, replacement)
	if next.ID == first.ID || next.TaskID != first.TaskID || next.SourceMessageID == first.SourceMessageID {
		t.Error("proposal after revocation must create a new decision and source for the same draft")
	}
}

func grantDecisionChoice(t *testing.T, decision *domain.Decision, grant domain.WorkspaceGrant) int {
	t.Helper()
	if decision == nil || decision.Question.Action != domain.AuthorizeWork {
		t.Fatal("expected a directory authorization decision")
	}
	choice := -1
	for i, option := range decision.Question.Options {
		if option.Effect == "authorize" || option.Effect == "authorize_permanent" {
			if option.GrantID != grant.ID || option.MemberID != grant.MemberID {
				t.Fatalf("authorization option %+v does not bind grant %s and member %s", option, grant.ID, grant.MemberID)
			}
			if option.Effect == "authorize" {
				choice = i
			}
		}
	}
	if choice < 0 {
		t.Fatal("missing one-time directory authorization option")
	}
	return choice
}

func assertOnlyGrantDecisionPending(t *testing.T, f fixture, want domain.ID) {
	t.Helper()
	var pending domain.Page[domain.Decision]
	consoleREST(t, f, "/api/v1/me/pending-decisions?limit=1", &pending)
	if len(pending.Items) != 1 || pending.Items[0].ID != want || pending.NextCursor != "" {
		var ids []domain.ID
		for _, decision := range pending.Items {
			ids = append(ids, decision.ID)
		}
		t.Errorf("pending page has %v with another page=%t, want only decision %s", ids, pending.NextCursor != "", want)
	}
}
