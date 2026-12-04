package platform_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func consoleProjectRootRoute(need routeproposal.WorkspaceNeed) fixtureRouteSpec {
	return fixtureRouteSpec{Intent: routeproposal.RequestWork, Need: need, Target: routeproposal.CurrentProjectRoot}
}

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
			otherScope := f.fixtureTopic(t, "GRANT-102", "other authorization scope")
			other := f.routedMessage(t, domain.MessageInput{ThreadID: otherScope.ThreadID, Content: "请修改文件 GRANT-102。",
				RecipientMemberIDs: []domain.ID{otherMember.ID}}, key("other request"), policyDirectoryProposal(otherGrant, routeproposal.WorkspaceWrite))
			grantDecisionChoice(t, other.Decision, otherGrant)
			need := routeproposal.WorkspaceWrite
			if tc.changeInPlace {
				need = routeproposal.WorkspaceRead
			}
			in := domain.MessageInput{Content: tc.request, RecipientMemberIDs: []domain.ID{member.ID}}
			original := f.routedMessage(t, in, key("original request"), policyDirectoryProposal(old, need))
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
			retry := f.routedMessage(t, in, key("new user request"), policyDirectoryProposal(replacement, need))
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
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	member := f.member(t, "执行成员", domain.Permanent)
	old := grantDirectoryForRoute(t, f, member.ID, root, "old grant")
	spec := consoleProjectRootRoute(routeproposal.WorkspaceWrite)
	oldRequest := f.routedMessage(t, domain.MessageInput{Content: "请修改文件 GRANT-201。",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("old request"), spec).Decision
	choice := grantDecisionChoice(t, oldRequest, old)
	backup := f.member(t, "候补执行成员", domain.Permanent)
	replacement := grantDirectoryForRoute(t, f, backup.ID, root, "new grant")
	stillValid := f.routedMessage(t, domain.MessageInput{Content: "请修改文件 GRANT-202。",
		RecipientMemberIDs: []domain.ID{member.ID, backup.ID}}, key("two grant options"), spec).Decision
	if stillValid == nil || !slices.ContainsFunc(stillValid.Question.Options, func(o domain.DecisionOption) bool {
		return o.Effect == "authorize" && o.MemberID == backup.ID && o.GrantID == replacement.ID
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

func TestConsoleDirectoryAuthorizationRejectsLeftMemberOptions(t *testing.T) {
	t.Run("sole_member_leaves", func(t *testing.T) {
		f := newFixture(t)
		member := f.member(t, "执行成员", domain.Permanent)
		grant := writeGrant(t, f, member.ID, "member grant")
		api, base := libraryAPI(t, f), channelAPI(f.scope)
		routed := routeFixtureAPI(api, policyDirectoryProposal(grant, routeproposal.WorkspaceWrite))
		req := libraryResponse[domain.MessageResult](t, libraryRequest(t, routed, http.MethodPost, base+"/messages", "request", "",
			domain.MessageInput{Content: "请修改文件 LEAVE-101。", RecipientMemberIDs: []domain.ID{member.ID}}), http.StatusCreated)
		if req.Decision == nil || req.Decision.OwnerMemberID != "" {
			t.Fatalf("expected unscoped-owner directory decision, got %+v", req.Decision)
		}
		d := *req.Decision
		authorizeIdx := grantDecisionChoice(t, &d, grant)
		permanentIdx := slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool {
			return o.GrantID == grant.ID && o.Effect == "authorize_permanent"
		})
		dismissIdx := slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool {
			return o.Effect == "dismiss"
		})
		if permanentIdx < 0 || dismissIdx < 0 {
			t.Fatalf("missing expected options: %+v", d.Question.Options)
		}

		events := consoleEvents(t, f, f.scope)
		libraryResponse[domain.Member](t, libraryRequest(t, api, http.MethodDelete, base+"/members/"+string(member.ID), "leave", "", json.RawMessage("null")), http.StatusOK)
		if !slices.ContainsFunc(drainConsoleEvents(events), func(e domain.Event) bool { return e.Type == domain.EventDecision }) {
			t.Error("leaving member did not publish a decision refresh event")
		}

		pending := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scopedDecisionList(d.Scope), "", "", nil), http.StatusOK)
		if len(pending.Items) != 0 {
			t.Fatalf("pending decisions after sole member left = %+v, want empty", pending.Items)
		}
		answerPath := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
		for _, idx := range []int{authorizeIdx, permanentIdx, dismissIdx} {
			effect := d.Question.Options[idx].Effect
			resp := libraryRequest(t, api, http.MethodPost, answerPath, "stale-"+effect, "", domain.AnswerInput{
				Version: d.Version, OptionIndex: &idx,
			})
			if resp.Code != http.StatusPreconditionFailed {
				t.Errorf("answering stale decision with %s after sole member left = HTTP %d (%s), want 412", effect, resp.Code, resp.Body.String())
			}
		}
		answered := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scopedDecisionList(d.Scope)+"&status=answered", "", "", nil), http.StatusOK)
		if len(answered.Items) != 0 {
			t.Fatalf("stale decision produced answered receipt: %+v", answered.Items)
		}
	})

	t.Run("one_of_two_members_leaves", func(t *testing.T) {
		root := t.TempDir()
		f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
		leaving := f.member(t, "退场成员", domain.Permanent)
		staying := f.member(t, "留任成员", domain.Permanent)
		leavingGrant := grantDirectoryForRoute(t, f, leaving.ID, root, "leaving grant")
		stayingGrant := grantDirectoryForRoute(t, f, staying.ID, root, "staying grant")
		api, base := libraryAPI(t, f), channelAPI(f.scope)
		routed := routeFixtureAPI(api, consoleProjectRootRoute(routeproposal.WorkspaceWrite))
		req := libraryResponse[domain.MessageResult](t, libraryRequest(t, routed, http.MethodPost, base+"/messages", "request-two", "",
			domain.MessageInput{Content: "请修改文件 LEAVE-102。"}), http.StatusCreated)
		if req.Decision == nil {
			t.Fatalf("expected directory decision, got %+v", req)
		}
		d := *req.Decision
		leavingAuthorize := slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool {
			return o.GrantID == leavingGrant.ID && o.Effect == "authorize"
		})
		leavingPermanent := slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool {
			return o.GrantID == leavingGrant.ID && o.Effect == "authorize_permanent"
		})
		stayingAuthorize := slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool {
			return o.GrantID == stayingGrant.ID && o.Effect == "authorize"
		})
		dismissIdx := slices.IndexFunc(d.Question.Options, func(o domain.DecisionOption) bool {
			return o.Effect == "dismiss"
		})
		if leavingAuthorize < 0 || leavingPermanent < 0 || stayingAuthorize < 0 || dismissIdx < 0 {
			t.Fatalf("missing options: %+v", d.Question.Options)
		}

		events := consoleEvents(t, f, f.scope)
		libraryResponse[domain.Member](t, libraryRequest(t, api, http.MethodDelete, base+"/members/"+string(leaving.ID), "leave-one", "", json.RawMessage("null")), http.StatusOK)
		if !slices.ContainsFunc(drainConsoleEvents(events), func(e domain.Event) bool { return e.Type == domain.EventDecision }) {
			t.Error("leaving member did not publish a decision refresh event")
		}

		answerPath := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
		for _, idx := range []int{leavingAuthorize, leavingPermanent} {
			effect := d.Question.Options[idx].Effect
			resp := libraryRequest(t, api, http.MethodPost, answerPath, "left-"+effect, "", domain.AnswerInput{
				Version: d.Version, OptionIndex: &idx,
			})
			if resp.Code != http.StatusPreconditionFailed {
				t.Errorf("answering with left member %s = HTTP %d (%s), want 412", effect, resp.Code, resp.Body.String())
			}
		}
		libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, answerPath, "staying-authorize", "", domain.AnswerInput{
			Version: d.Version, OptionIndex: &stayingAuthorize,
		}), http.StatusOK)
	})
}

func TestConsoleScopedAuthorizationFiltersRevokedDirectory(t *testing.T) {
	for _, tc := range []struct {
		name, request, method, effect string
		operation                     domain.PolicyOperation
		scope                         domain.GrantScope
		need                          routeproposal.WorkspaceNeed
	}{
		{"revoke read grant", "请调查 GRANT-301 的目录样本。", http.MethodDelete, "authorize", domain.ReadOnlyInvestigation, domain.ReadOnly, routeproposal.WorkspaceRead},
		{"replace write grant", "请修改文件 GRANT-301。", http.MethodPatch, "authorize_permanent", domain.WorkspaceWrite, domain.ReadWrite, routeproposal.WorkspaceWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := newFixture(t)
			root := t.TempDir()
			project, err := storage.s.CreateProject(storage.ctx, domain.ProjectInput{Name: "目录授权项目", RootPath: root}, key("scoped directories"))
			if err != nil {
				t.Fatal(err)
			}
			channel, err := storage.s.CreateChannel(storage.ctx, project.ID, domain.ChannelInput{Name: "目录授权群"}, key("scoped authorization channel"))
			if err != nil {
				t.Fatal(err)
			}
			f := storage
			f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
			first := f.member(t, "第一位目录执行成员", domain.Permanent)
			second := f.member(t, "第二位目录执行成员", domain.Permanent)
			unmentioned := f.member(t, "未被指定的成员", domain.Permanent)
			base := channelAPI(f.scope)
			api := libraryAPI(t, f)
			addGrant := func(member domain.ID, directory, mutation string) {
				libraryResponse[domain.WorkspaceGrant](t, libraryRequest(t, api, http.MethodPost, base+"/workspace-grants", mutation, "",
					domain.GrantInput{MemberID: member, Root: directory, Scope: tc.scope}), http.StatusCreated)
			}
			addGrant(first.ID, root, "grant-first-member")
			addGrant(second.ID, root, "grant-second-member")
			addGrant(unmentioned.ID, root, "grant-unmentioned-member")
			addGrant(first.ID, t.TempDir(), "grant-outside-exact-directory")
			routed := routeFixtureAPI(api, consoleProjectRootRoute(tc.need))
			request := libraryResponse[domain.MessageResult](t, libraryRequest(t, routed, http.MethodPost, base+"/messages", "request", "",
				domain.MessageInput{Content: tc.request, RecipientMemberIDs: []domain.ID{first.ID, second.ID}}), http.StatusCreated)
			if request.Decision == nil || request.Decision.Question.PolicyOperation != tc.operation {
				t.Fatalf("expected a scoped directory decision, got %+v", request.Decision)
			}
			d := *request.Decision
			options := d.Question.Options
			if len(options) != 5 || options[0].GrantID == "" || options[0].GrantID != options[1].GrantID ||
				options[2].GrantID == "" || options[2].GrantID != options[3].GrantID || options[2].GrantID == options[0].GrantID ||
				options[0].MemberID == options[2].MemberID || options[0].MemberID == unmentioned.ID || options[2].MemberID == unmentioned.ID {
				t.Fatalf("expected both durations for the two designated members in the exact directory, got %+v", options)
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
				body = domain.GrantInput{MemberID: options[0].MemberID, Root: t.TempDir(), Scope: domain.ReadOnly}
			}
			libraryResponse[domain.WorkspaceGrant](t, libraryRequest(t, api, tc.method, base+"/workspace-grants/"+string(options[0].GrantID),
				"change-first-directory", "", body), http.StatusOK)
			addGrant(options[0].MemberID, root, "new-grant-for-first-option-member")
			checkPending([]int{0, 1})
			api = reopenDecisionREST(t, storage)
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
			if task.Mandate == nil || task.AssigneeMemberID != options[choice].MemberID || !slices.Equal(task.Mandate.GrantIDs, []domain.ID{options[choice].GrantID}) {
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

func TestConsoleDirectoryAuthorizationLimitsGrantedMembers(t *testing.T) {
	for _, tc := range []struct {
		name           string
		granted, shown []int
	}{
		{"seventh-only", []int{6}, []int{6}},
		{"first-six-with-grants", []int{1, 2, 3, 4, 5, 6, 7}, []int{1, 2, 3, 4, 5, 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			api, base := libraryAPI(t, f), channelAPI(f.scope)
			for i := range 8 {
				f.member(t, fmt.Sprintf("调查成员 %d", i+1), domain.Permanent)
			}
			members := libraryResponse[domain.Page[domain.Member]](t, libraryRequest(t, api, http.MethodGet, base+"/members", "", "", nil), http.StatusOK).Items
			if len(members) != 8 {
				t.Fatalf("member count = %d, want 8", len(members))
			}
			grants := make(map[int]domain.WorkspaceGrant, len(tc.granted))
			for _, position := range tc.granted {
				member := members[position].ID
				grants[position] = libraryResponse[domain.WorkspaceGrant](t, libraryRequest(t, api, http.MethodPost, base+"/workspace-grants", "grant-"+string(member), "",
					domain.GrantInput{MemberID: member, Root: root, Scope: domain.ReadOnly}), http.StatusCreated)
			}
			routed := routeFixtureAPI(api, consoleProjectRootRoute(routeproposal.WorkspaceRead))
			request := libraryResponse[domain.MessageResult](t, libraryRequest(t, routed, http.MethodPost, base+"/messages", "directory-investigation", "",
				domain.MessageInput{Content: "请调查目录中的样本。"}), http.StatusCreated)
			if request.Task != nil || request.Decision == nil || request.Decision.Question.PolicyOperation != domain.ReadOnlyInvestigation {
				t.Fatalf("expected a read-only authorization card: %+v", request)
			}
			decision := *request.Decision
			options := decision.Question.Options
			if len(options) != 2*len(tc.shown)+1 {
				t.Fatalf("read-only card options = %+v, want two per member at positions %v and dismiss", options, tc.shown)
			}
			for i, position := range tc.shown {
				grant := grants[position]
				for j, effect := range []string{"authorize", "authorize_permanent"} {
					option := options[2*i+j]
					if option.Effect != effect || option.MemberID != grant.MemberID || option.GrantID != grant.ID {
						t.Errorf("option %d = %+v, want %s for member position %d and grant %s", 2*i+j, option, effect, position, grant.ID)
					}
				}
			}
			if options[len(options)-1].Effect != "dismiss" {
				t.Fatal("read-only card did not end with the dismiss option")
			}
			pending := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, "/api/v1/me/pending-decisions", "", "", nil), http.StatusOK)
			if len(pending.Items) != 1 || pending.Items[0].ID != decision.ID || !slices.Equal(pending.Items[0].Question.Options, options) ||
				len(pending.Items[0].UnavailableOptionIndices) != 0 {
				t.Fatalf("pending decisions did not expose the available card options: %+v", pending.Items)
			}
			choice := 2 * (len(tc.shown) - 1)
			answer := domain.AnswerInput{Version: decision.Version, OptionIndex: &choice}
			answerPath := "/api/v1/me/decisions/" + string(decision.ID) + "/answer"
			libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, answerPath, "approve-read-only", "", answer), http.StatusOK)
			tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet, base+"/tasks?thread_id="+string(decision.ThreadID), "", "", nil), http.StatusOK)
			if len(tasks.Items) != 1 {
				t.Fatalf("read-only approval created %d tasks, want one", len(tasks.Items))
			}
			work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, base+"/tasks/"+string(tasks.Items[0].ID), "", "", nil), http.StatusOK)
			grant := grants[tc.shown[len(tc.shown)-1]]
			if work.WorkspaceWrite || work.AssigneeMemberID != grant.MemberID || work.Mandate == nil || !slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatalf("approval did not admit read-only work bound to the selected member and directory: %+v", work)
			}
			t.Logf("read-only card offered %d granted members and approved the directory for member %d", len(tc.shown), tc.shown[len(tc.shown)-1]+1)
		})
	}
}

func TestConsoleDirectoryAuthorizationFiltersDepartedMember(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	api := libraryAPI(t, f)
	base := channelAPI(f.scope)
	leaving := f.member(t, "即将退场的成员", domain.Permanent)
	remaining := f.member(t, "继续调查的成员", domain.Permanent)
	addGrant := func(member domain.ID) domain.WorkspaceGrant {
		return libraryResponse[domain.WorkspaceGrant](t, libraryRequest(t, api, http.MethodPost, base+"/workspace-grants", "grant-"+string(member), "",
			domain.GrantInput{MemberID: member, Root: root, Scope: domain.ReadOnly}), http.StatusCreated)
	}
	oldGrant, remainingGrant := addGrant(leaving.ID), addGrant(remaining.ID)
	routed := routeFixtureAPI(api, consoleProjectRootRoute(routeproposal.WorkspaceRead))
	request := func(content, mutation string, recipients ...domain.ID) domain.Decision {
		scope := f.fixtureTopic(t, mutation, mutation)
		result := libraryResponse[domain.MessageResult](t, libraryRequest(t, routed, http.MethodPost, base+"/messages", mutation, "",
			domain.MessageInput{ThreadID: scope.ThreadID, Content: content, RecipientMemberIDs: recipients}), http.StatusCreated)
		if result.Task != nil || result.Decision == nil || result.Decision.OwnerMemberID != "" ||
			result.Decision.Question.PolicyOperation != domain.ReadOnlyInvestigation {
			t.Fatalf("expected an ownerless read-only authorization, got %+v", result.Decision)
		}
		return *result.Decision
	}
	single := request("请调查 GRANT-401 的目录样本。", "single-member-request", leaving.ID)
	staleChoice := grantDecisionChoice(t, &single, oldGrant)
	mixed := request("请调查 GRANT-402 的目录样本。", "two-member-request", leaving.ID, remaining.ID)
	var unavailable []int
	for i, option := range mixed.Question.Options {
		if option.MemberID == leaving.ID && option.GrantID == oldGrant.ID {
			unavailable = append(unavailable, i)
		}
	}
	choice := slices.IndexFunc(mixed.Question.Options, func(o domain.DecisionOption) bool {
		return o.Effect == "authorize" && o.MemberID == remaining.ID && o.GrantID == remainingGrant.ID
	})
	if len(unavailable) != 2 || choice < 0 {
		t.Fatalf("expected one-time and permanent choices for the departing member and a valid alternative, got %+v", mixed.Question.Options)
	}
	const inboxPath = "/api/v1/me/pending-decisions"
	pending := func() []domain.Decision {
		return libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, inboxPath, "", "", nil), http.StatusOK).Items
	}
	if before := pending(); len(before) != 2 {
		t.Fatalf("expected both authorizations before departure, got %d", len(before))
	}
	leave := func(member domain.ID) {
		left := libraryResponse[domain.Member](t, libraryRequest(t, api, http.MethodDelete, base+"/members/"+string(member),
			"leave-"+string(member), "", json.RawMessage("null")), http.StatusOK)
		if left.Status != domain.MemberLeft {
			t.Fatalf("member remained %s", left.Status)
		}
	}
	leave(leaving.ID)
	grants := libraryResponse[domain.Page[domain.WorkspaceGrant]](t, libraryRequest(t, api, http.MethodGet, base+"/workspace-grants", "", "", nil), http.StatusOK)
	if !slices.ContainsFunc(grants.Items, func(g domain.WorkspaceGrant) bool { return g.ID == oldGrant.ID && g.Status == domain.GrantActive }) {
		t.Fatal("expected the departing member's directory grant to remain recorded as active")
	}
	after := pending()
	if slices.ContainsFunc(after, func(d domain.Decision) bool { return d.ID == single.ID }) {
		t.Error("authorization with no active directory member remains pending")
	}
	i := slices.IndexFunc(after, func(d domain.Decision) bool { return d.ID == mixed.ID })
	if i < 0 || after[i].Version != mixed.Version || !slices.Equal(after[i].Question.Options, mixed.Question.Options) {
		t.Fatal("departure removed the decision with a valid alternative or changed its original options")
	}
	if got := after[i].UnavailableOptionIndices; !slices.Equal(got, unavailable) {
		t.Errorf("unavailable option indices = %v, want %v", got, unavailable)
	}
	stalePath := "/api/v1/me/decisions/" + string(single.ID) + "/answer"
	stale := domain.AnswerInput{Version: single.Version, OptionIndex: &staleChoice}
	libraryResponse[map[string]any](t, libraryRequest(t, api, http.MethodPost, stalePath, "stale-choice", "", stale), http.StatusPreconditionFailed)

	mixedPath := "/api/v1/me/decisions/" + string(mixed.ID) + "/answer"
	in := domain.AnswerInput{Version: mixed.Version, OptionIndex: &choice, Text: "同意只读调查"}
	answer := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, mixedPath, "remaining-choice", "", in), http.StatusOK)
	tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet, base+"/tasks", "", "", nil), http.StatusOK)
	if len(tasks.Items) != 1 || tasks.Items[0].ThreadID != mixed.ThreadID || tasks.Items[0].AssigneeMemberID != remaining.ID {
		t.Fatalf("expected only the task assigned to the remaining member, got %+v", tasks.Items)
	}
	task := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, base+"/tasks/"+string(tasks.Items[0].ID), "", "", nil), http.StatusOK)
	if task.Mandate == nil || !slices.Equal(task.Mandate.GrantIDs, []domain.ID{remainingGrant.ID}) {
		t.Fatalf("task bound the wrong directory grant: %+v", task.Mandate)
	}
	leave(remaining.ID)
	receipts := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, inboxPath+"?status=answered", "", "", nil), http.StatusOK).Items
	if len(receipts) != 1 || receipts[0].ID != mixed.ID || receipts[0].AnswerID != answer.AnswerID || receipts[0].AnswerText != in.Text ||
		receipts[0].AnswerOptionIndex == nil || *receipts[0].AnswerOptionIndex != choice ||
		!slices.Equal(receipts[0].Question.Options, mixed.Question.Options) || len(receipts[0].UnavailableOptionIndices) != 0 {
		t.Fatalf("departure changed the historical answer: %+v", receipts)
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
