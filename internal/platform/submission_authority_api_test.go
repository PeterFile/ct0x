package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMemberSubmissionArtifactAuthorityRESTAndMCP(t *testing.T) {
	for _, scenario := range []string{"revoked before submission", "exact original grant survives restart", "human submission"} {
		t.Run(scenario, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer func() {
				if owner.release != nil {
					close(owner.release)
				}
			}()
			h := f.server.Handler
			var source domain.Task
			sliceRequest(t, h, "POST", channelAPI(f.scope)+"/tasks", domain.TaskInput{Title: "来源任务", Acceptance: "核对样本"},
				"source task", 201, &source)
			const content = "来源任务的样本初版"
			version := slicePublish(t, h, f.fixture, source, content, domain.ArtifactVersion{})
			other := slicePublish(t, h, f.fixture, source, "来源任务未入选的新版", version)
			ref := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
			otherRef := domain.ArtifactRef{ArtifactID: other.ArtifactID, VersionID: other.ID}
			read := func(run taskRun, endpoint string, ref domain.ArtifactRef, grant domain.ID) *httptest.ResponseRecorder {
				t.Helper()
				args, err := json.Marshal(domain.ToolReadArtifactInput{ArtifactRef: ref, ReadGrantID: grant})
				if err != nil {
					t.Fatal(err)
				}
				return f.tool(run, endpoint, "read_artifact", string(args))
			}
			denied := func(action string, w *httptest.ResponseRecorder, code string) {
				t.Helper()
				if w.Code != 200 || !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), code) {
					t.Errorf("%s = %d %s, want MCP %s", action, w.Code, w.Body.String(), code)
				}
			}
			grantPath := channelAPI(f.scope) + "/artifact-read-grants"
			grant := func(task domain.Task, member domain.Member, v domain.ArtifactVersion, replay string) domain.ArtifactReadGrant {
				t.Helper()
				var out domain.ArtifactReadGrant
				sliceRequest(t, h, "POST", grantPath, sliceGrant(domain.Scope{}, task, member, v), replay, 201, &out)
				return out
			}
			wrongVersion := grant(f.task, f.owner, other, "different version")
			otherChannel := f.fixture
			otherChannel.scope = f.fixtureChannel(t, "不同频道的成果授权", "foreign channel")
			foreign := otherChannel.member(t, f.owner.Name, domain.Permanent)
			var wrongChannel domain.ArtifactReadGrant
			sliceRequest(t, h, "POST", channelAPI(otherChannel.scope)+"/artifact-read-grants",
				sliceGrant(f.scope, source, foreign, version), "different channel", 201, &wrongChannel)
			wrongMember := grant(f.task, f.coordinator, version, "different recipient")
			denied("ordinary member read without an exact grant", read(owner, domain.MemberMCPPath, ref, ""), "forbidden")
			denied("ordinary member read under another version's grant", read(owner, domain.MemberMCPPath, ref, wrongVersion.ID), "not_found")
			denied("ordinary member read under another channel's grant", read(owner, domain.MemberMCPPath, ref, wrongChannel.ID), "not_found")
			denied("ordinary member read under another member's grant", read(owner, domain.MemberMCPPath, ref, wrongMember.ID), "forbidden")
			active := grant(f.task, f.owner, version, "exact grant")
			denied("another version under exact grant", read(owner, domain.MemberMCPPath, otherRef, active.ID), "not_found")
			got := toolResponse[domain.ToolReadArtifactResult](t, read(owner, domain.MemberMCPPath, ref, active.ID))
			if got.ArtifactContent == nil || got.Content != content {
				t.Fatalf("exact ordinary read = %+v", got)
			}
			revoke := func() {
				t.Helper()
				var revoked domain.ArtifactReadGrant
				sliceRequest(t, h, "DELETE", grantPath+"/"+string(active.ID), nil, "revoke", 200, &revoked)
				if revoked.Status != domain.GrantRevoked || revoked.RevokedAt == nil {
					t.Fatalf("revoked grant = %+v", revoked)
				}
				if owner.release != nil {
					denied("ordinary member read after revocation", read(owner, domain.MemberMCPPath, ref, active.ID), "not_found")
				}
			}
			if scenario == "revoked before submission" || scenario == "human submission" {
				revoke()
			}
			var sub domain.Submission
			switch scenario {
			case "revoked before submission":
				args := fmt.Sprintf(`{"idempotency_key":"submit","summary":"已核对样本","artifacts":[{"artifact_id":%q,"version_id":%q}]}`,
					ref.ArtifactID, ref.VersionID)
				denied("member submission after revocation", f.tool(owner, domain.MemberMCPPath, "submit_result", args), "forbidden")
				page := response[domain.Page[domain.Submission]](t, f.request("GET", f.path()+"/submissions", "", "", ""), 200)
				if len(page.Items) != 0 {
					t.Errorf("denied member submission persisted %d records", len(page.Items))
				}
				return
			case "human submission":
				sliceRequest(t, h, "POST", f.path()+"/submissions", domain.SubmissionInput{AttemptID: owner.identity.AttemptID,
					Summary: "本地用户选择样本", Artifacts: []domain.ArtifactRef{ref}}, "human submit", 201, &sub)
			default:
				sub = f.submitOwnerReport(t, owner, []domain.ArtifactRef{ref})
			}
			if scenario == "exact original grant survives restart" {
				close(owner.release)
				owner.release = nil
				f.waitForSettled(t, owner.identity.TurnID)
				reopenFixture(t, &f.fixture)
				h = sliceRoutes(t, f.fixture)
				f.server.Handler = h
				if err := f.s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
			}
			page := response[domain.Page[domain.Submission]](t, f.request("GET", f.path()+"/submissions", "", "", ""), http.StatusOK)
			if len(page.Items) != 1 || page.Items[0].ID != sub.ID || !slices.Equal(page.Items[0].Artifacts, []domain.ArtifactRef{ref}) {
				t.Fatalf("unexpected selected grant: %+v", page.Items)
			}
			if scenario == "exact original grant survives restart" {
				granted, err := f.s.GrantedArtifactContent(f.ctx, f.scope, ref, active.ID)
				if err != nil || granted.Content != content {
					t.Fatalf("original grant after restart: %+v %v", granted, err)
				}
				revoke()
				if _, err := f.s.GrantedArtifactContent(f.ctx, f.scope, ref, active.ID); err == nil {
					t.Fatal("revoked grant still disclosed content")
				}
			}
		})
	}
}
