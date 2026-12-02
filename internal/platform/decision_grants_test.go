package platform_test

import (
	"encoding/json"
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

func TestConsoleScopedAuthorizationFiltersRevokedDirectory(t *testing.T) {
	for _, tc := range []struct {
		name, request, method, effect string
		operation                     domain.PolicyOperation
		scope                         domain.GrantScope
	}{
		{"revoke read grant", "请调查 GRANT-301 的目录样本。", http.MethodDelete, "authorize", domain.ReadOnlyInvestigation, domain.ReadOnly},
		{"replace write grant", "请修改文件 GRANT-301。", http.MethodPatch, "authorize_permanent", domain.WorkspaceWrite, domain.ReadWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			member := f.member(t, "目录执行成员", domain.Permanent)
			base := "/api/v1/projects/" + string(f.scope.ProjectID) + "/channels/" + string(f.scope.ChannelID)
			api := libraryAPI(t, f)
			addGrant := func(key string) {
				libraryResponse[domain.WorkspaceGrant](t, libraryRequest(t, api, http.MethodPost, base+"/workspace-grants", key, "",
					domain.GrantInput{MemberID: member.ID, Root: t.TempDir(), Scope: tc.scope}), http.StatusCreated)
			}
			addGrant("directory-a")
			addGrant("directory-b")
			request := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, base+"/messages", "request", "",
				domain.MessageInput{Content: tc.request, RecipientMemberIDs: []domain.ID{member.ID}}), http.StatusCreated)
			if request.Decision == nil || request.Decision.Question.PolicyOperation != tc.operation {
				t.Fatalf("expected a scoped directory decision, got %+v", request.Decision)
			}
			d := *request.Decision
			options := d.Question.Options
			if len(options) != 5 || options[0].GrantID == "" || options[0].GrantID != options[1].GrantID ||
				options[2].GrantID == "" || options[2].GrantID != options[3].GrantID || options[2].GrantID == options[0].GrantID {
				t.Fatalf("expected both durations for each of two directories, got %+v", options)
			}
			scoped := scopedDecisionList(d.Scope)
			type listedDecision struct {
				domain.Decision
				Unavailable []int `json:"unavailable_option_indices"`
			}
			checkPending := func(wantUnavailable []int) {
				t.Helper()
				page := libraryResponse[domain.Page[listedDecision]](t, libraryRequest(t, api, http.MethodGet, scoped, "", "", nil), http.StatusOK)
				if len(page.Items) != 1 || page.Items[0].ID != d.ID || page.Items[0].Version != d.Version ||
					!slices.Equal(page.Items[0].Question.Options, options) {
					t.Fatalf("refresh changed the original question or index mapping: %+v", page.Items)
				}
				if !slices.Equal(page.Items[0].Unavailable, wantUnavailable) {
					t.Errorf("unavailable original indices = %v, want %v", page.Items[0].Unavailable, wantUnavailable)
				}
			}
			checkPending(nil)
			var body any = json.RawMessage("null")
			if tc.method == http.MethodPatch {
				body = domain.GrantInput{MemberID: member.ID, Root: t.TempDir(), Scope: domain.ReadOnly}
			}
			libraryResponse[domain.WorkspaceGrant](t, libraryRequest(t, api, tc.method, base+"/workspace-grants/"+string(options[0].GrantID),
				"change-first-directory", "", body), http.StatusOK)
			addGrant("later-directory")
			checkPending([]int{0, 1})
			api = reopenDecisionREST(t, f)
			checkPending([]int{0, 1})

			answerPath := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
			for i := range 2 {
				in := domain.AnswerInput{Version: d.Version, OptionIndex: &i}
				response := libraryRequest(t, api, http.MethodPost, answerPath, options[i].Effect, "", in)
				if response.Code != http.StatusPreconditionFailed {
					t.Errorf("answer for revoked directory returned HTTP %d, want 412", response.Code)
				}
			}
			choice := slices.IndexFunc(options, func(o domain.DecisionOption) bool {
				return o.GrantID == options[2].GrantID && o.Effect == tc.effect
			})
			in := domain.AnswerInput{Version: d.Version, OptionIndex: &choice, Text: "同意"}
			libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, answerPath, "valid-remaining-choice", "", in), http.StatusOK)
			tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet, base+"/tasks?thread_id="+string(d.ThreadID),
				"", "", nil), http.StatusOK)
			if len(tasks.Items) != 1 {
				t.Fatalf("expected only the task authorized through the remaining choice, got %d", len(tasks.Items))
			}
			task := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, base+"/tasks/"+string(tasks.Items[0].ID),
				"", "", nil), http.StatusOK)
			if task.Mandate == nil || !slices.Equal(task.Mandate.GrantIDs, []domain.ID{options[choice].GrantID}) {
				t.Fatalf("task bound the wrong directory: %+v", task.Mandate)
			}
			receipts := libraryResponse[domain.Page[listedDecision]](t, libraryRequest(t, api, http.MethodGet, scoped+"&status=answered",
				"", "", nil), http.StatusOK)
			if len(receipts.Items) != 1 || receipts.Items[0].AnswerText != "同意" || receipts.Items[0].AnswerOptionIndex == nil ||
				*receipts.Items[0].AnswerOptionIndex != choice || !slices.Equal(receipts.Items[0].Question.Options, options) || len(receipts.Items[0].Unavailable) != 0 {
				t.Fatalf("receipt lost the selected original option or user note: %+v", receipts.Items)
			}
		})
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
