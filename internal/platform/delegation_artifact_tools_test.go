package platform_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func pinnedDelegationVersions(t *testing.T, f collaborationFixture) (domain.ArtifactRef, domain.ArtifactRef) {
	t.Helper()
	content := "固定样本正文"
	first, err := f.s.PublishArtifact(f.ctx, f.scope, domain.PublishInput{Name: "样本", Content: &content, SourceTaskID: f.task.ID}, key("pinned sample"))
	if err != nil {
		t.Fatal(err)
	}
	content = "后续样本正文"
	next, err := f.s.PublishArtifact(f.ctx, f.scope, domain.PublishInput{ArtifactID: first.ArtifactID, ExpectedVersionID: first.ID,
		Content: &content, SourceTaskID: f.task.ID}, key("later sample"))
	if err != nil {
		t.Fatal(err)
	}
	return domain.ArtifactRef{ArtifactID: first.ArtifactID, VersionID: first.ID}, domain.ArtifactRef{ArtifactID: next.ArtifactID, VersionID: next.ID}
}

func delegationBody(t *testing.T, input any) string {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func holdDelegationDispatch(t *testing.T, f collaborationFixture, owner taskRun) taskRun {
	t.Helper()
	f.message(t, domain.MessageInput{ThreadID: owner.identity.ThreadID, Routing: domain.RouteDirect,
		RecipientMemberIDs: []domain.ID{f.coordinator.ID}, Content: "请说明今天的安排"}, key("hold other execution slot"))
	busy := f.next(t)
	if busy.identity.MemberID != f.coordinator.ID || busy.identity.TaskID != "" {
		t.Fatalf("expected the coordinator's discussion to occupy the other execution slot: %+v", busy.identity)
	}
	return busy
}

func setDelegateTools(t *testing.T, f collaborationFixture, mutation string, tools ...domain.ToolName) {
	t.Helper()
	member := f.child.MemberInput
	member.Tools = tools
	if _, err := f.s.SaveMember(f.ctx, f.scope, f.child.ID, member, key(mutation)); err != nil {
		t.Fatal(err)
	}
}

func TestAttachedDelegationRequiresReadToolAtAdmission(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	busy := holdDelegationDispatch(t, f, owner)
	defer close(busy.release)
	pinned, _ := pinnedDelegationVersions(t, f)
	setDelegateTools(t, f, "only handback", domain.ToolHandbackWork)
	const question = "请核查指定的样本版本"
	in := domain.DelegationInput{DelegateMemberID: f.child.ID, Question: question, Artifacts: []domain.ArtifactRef{pinned}}
	path := f.path() + "/delegations"
	t.Run("REST", func(t *testing.T) {
		w := f.request(http.MethodPost, path, delegationBody(t, in), "attached-rest", "")
		if w.Code != http.StatusForbidden {
			t.Fatalf("attached delegation returned HTTP %d, want 403 forbidden", w.Code)
		}
		wire := response[struct {
			Error domain.Problem `json:"error"`
		}](t, w, http.StatusForbidden)
		if wire.Error.Code != domain.Forbidden {
			t.Fatalf("attached delegation returned %s, want forbidden", wire.Error.Code)
		}
	})
	t.Run("MCP", func(t *testing.T) {
		body := delegationBody(t, domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "attached-mcp"}, TaskID: f.task.ID, DelegationInput: in})
		rpc := response[libraryRPCResult](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", body), http.StatusOK)
		if problem := libraryToolPayload[domain.Problem](t, rpc, true); problem.Code != domain.Forbidden {
			t.Fatalf("attached delegation returned %s, want forbidden", problem.Code)
		}
	})
	delegations := response[domain.Page[domain.WorkDelegation]](t, f.request(http.MethodGet, path, "", "", ""), http.StatusOK)
	if len(delegations.Items) != 0 {
		t.Errorf("refused requests took %d delegation slots", len(delegations.Items))
	}
	history, err := f.s.History(f.ctx, owner.identity.Scope, domain.HistoryQuery{Text: question})
	if err != nil || len(history.Items) != 0 {
		t.Errorf("refused requests created %d notices: %v", len(history.Items), err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		queue, err := r.WakeupQueue(100, domain.Wakeup{})
		if slices.ContainsFunc(queue, func(w domain.Wakeup) bool { return w.TaskID == f.task.ID && w.MemberID == f.child.ID }) {
			t.Error("refused requests queued execution for the delegate")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAttachedDelegationRevalidatesReadToolBeforeLaunch(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	busy := holdDelegationDispatch(t, f, owner)
	pinned, _ := pinnedDelegationVersions(t, f)
	in := domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "请读取固定版本", Artifacts: []domain.ArtifactRef{pinned}}
	created := response[domain.WorkDelegation](t, f.request(http.MethodPost, f.path()+"/delegations", delegationBody(t, in), "queued-delegation", ""), http.StatusCreated)
	var wakeID domain.ID
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		queue, err := r.WakeupQueue(100, domain.Wakeup{})
		for _, wake := range queue {
			if wake.DeliveryID == created.DeliveryID {
				wakeID = wake.ID
				break
			}
		}
		return err
	}); err != nil || wakeID == "" {
		t.Fatalf("queued delegation wakeup = %q, error = %v", wakeID, err)
	}
	setDelegateTools(t, f, "take away read while queued", domain.ToolHandbackWork)
	close(busy.release)
	var wake domain.Wakeup
	waitFor(t, func() bool {
		if err := f.db.View(f.ctx, func(r domain.Reader) (err error) { wake, err = r.Wakeup(wakeID); return err }); err != nil {
			t.Fatal(err)
		}
		return wake.State != domain.WakeupPending
	})
	if wake.State != domain.WakeupSuppressed {
		t.Errorf("delegation wakeup after revoking read permission = %s, want suppressed", wake.State)
	}
	runs, err := f.s.AgentRuns(f.ctx, owner.identity.Scope, f.child.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Errorf("stale delegation produced %d execution rounds: %v", len(runs.Items), err)
	}
}

func TestDelegationWithApplicableToolsReadsOnlyPinnedVersionAndHandsBack(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tools  []domain.ToolName
		attach bool
	}{
		{name: "explicit tools", tools: []domain.ToolName{domain.ToolHandbackWork, domain.ToolReadArtifact}, attach: true},
		{name: "default tools", attach: true},
		{name: "no attachment", tools: []domain.ToolName{domain.ToolHandbackWork}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer close(owner.release)
			pinned, newer := pinnedDelegationVersions(t, f)
			setDelegateTools(t, f, "configure delegate's tools", tc.tools...)
			in := domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "核查样本"}
			if tc.attach {
				in.Artifacts = []domain.ArtifactRef{pinned}
			}
			body := delegationBody(t, domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "delegate"}, TaskID: f.task.ID, DelegationInput: in})
			created := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", body))
			if !slices.Equal(created.Artifacts, in.Artifacts) {
				t.Fatalf("delegation pinned %+v, want %+v", created.Artifacts, in.Artifacts)
			}
			child := f.next(t)
			defer close(child.release)
			if child.identity.MemberID != f.child.ID || child.identity.Scope != owner.identity.Scope {
				t.Fatalf("unexpected delegate identity: %+v", child.identity)
			}
			read := func(ref domain.ArtifactRef) *httptest.ResponseRecorder {
				return f.tool(child, domain.MemberMCPPath, "read_artifact", delegationBody(t, ref))
			}
			if tc.attach {
				content := toolResponse[domain.ToolReadArtifactResult](t, read(pinned)).ArtifactContent
				if content == nil || content.Version.ID != pinned.VersionID || content.Content != "固定样本正文" {
					t.Fatalf("read the wrong version: %+v", content)
				}
			}
			rpc := response[libraryRPCResult](t, read(newer), http.StatusOK)
			if problem := libraryToolPayload[domain.Problem](t, rpc, true); problem.Code != domain.Forbidden {
				t.Fatalf("reading the unattached version returned %s, want forbidden", problem.Code)
			}
			if tc.attach && len(tc.tools) > 0 {
				setDelegateTools(t, f, "take away read during execution", domain.ToolHandbackWork)
				rpc := response[libraryRPCResult](t, read(pinned), http.StatusOK)
				if problem := libraryToolPayload[domain.Problem](t, rpc, true); problem.Code != domain.Forbidden {
					t.Fatalf("reading after revocation returned %s, want forbidden", problem.Code)
				}
			}
			report := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "report"}, TaskID: f.task.ID, DelegationID: created.ID,
				HandbackInput: domain.HandbackInput{Report: "已完成样本核对", Artifacts: in.Artifacts}}
			got := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", delegationBody(t, report)))
			if got.DelegationID != created.ID || got.MemberID != f.child.ID || !slices.Equal(got.Artifacts, in.Artifacts) {
				t.Fatalf("delegation did not produce the scoped handback: %+v", got)
			}
		})
	}
}
