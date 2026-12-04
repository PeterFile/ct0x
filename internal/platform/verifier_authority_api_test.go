package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestMemberSubmissionArtifactAuthorityRESTAndMCP(t *testing.T) {
	for _, scenario := range []string{"revoked before submission", "revoked before verifier read", "regrant after clock rollback",
		"other original grant survives restart", "legacy submission without grant proof", "recorded evidence", "human submission"} {
		t.Run(scenario, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer func() {
				if owner.release != nil {
					close(owner.release)
				}
			}()
			h := f.server.Handler
			var topic domain.MessageResult
			sliceRequest(t, h, "POST", channelAPI(f.scope)+"/messages", domain.MessageInput{Content: "话题：来源样本", Routing: domain.RoutePublic},
				"source topic", 201, &topic)
			var source domain.Task
			sliceRequest(t, h, "POST", channelAPI(f.scope)+"/tasks", domain.TaskInput{Title: "来源任务", Acceptance: "核对样本", ThreadID: topic.Message.ThreadID},
				"source task", 201, &source)
			if source.ThreadID == "" || source.ThreadID == owner.identity.ThreadID {
				t.Fatalf("source and receiving tasks must use different threads: %q and %q", source.ThreadID, owner.identity.ThreadID)
			}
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
			grant := func(thread domain.Task, member domain.Member, v domain.ArtifactVersion, replay string) domain.ArtifactReadGrant {
				t.Helper()
				var out domain.ArtifactReadGrant
				sliceRequest(t, h, "POST", grantPath, sliceGrant(domain.Scope{}, thread, member, v), replay, 201, &out)
				return out
			}
			wrongVersion := grant(f.task, f.owner, other, "different version")
			wrongThread := grant(source, f.owner, version, "different thread")
			wrongMember := grant(f.task, f.coordinator, version, "different recipient")
			denied("ordinary member read without an exact grant", read(owner, domain.MemberMCPPath, ref, ""), "forbidden")
			denied("ordinary member read under another version's grant", read(owner, domain.MemberMCPPath, ref, wrongVersion.ID), "not_found")
			denied("ordinary member read under another thread's grant", read(owner, domain.MemberMCPPath, ref, wrongThread.ID), "not_found")
			denied("ordinary member read under another member's grant", read(owner, domain.MemberMCPPath, ref, wrongMember.ID), "forbidden")
			active := grant(f.task, f.owner, version, "exact grant")
			if scenario == "other original grant survives restart" {
				otherOriginal := grant(f.task, f.owner, version, "equivalent exact grant")
				if otherOriginal.ID < active.ID {
					active = otherOriginal
				}
			}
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
				args := fmt.Sprintf(`{"idempotency_key":"submit","task_id":%q,"summary":"已核对样本","artifacts":[{"artifact_id":%q,"version_id":%q}]}`,
					f.task.ID, ref.ArtifactID, ref.VersionID)
				denied("member submission after revocation", f.tool(owner, domain.MemberMCPPath, "submit_result", args), "forbidden")
				page := response[domain.Page[domain.Submission]](t, f.request("GET", f.path()+"/submissions", "", "", ""), 200)
				if len(page.Items) != 0 {
					t.Errorf("denied member submission persisted %d records", len(page.Items))
				}
				return
			case "legacy submission without grant proof":
				sub = domain.Submission{ID: "legacy-submission", TaskID: f.task.ID, TaskRevision: f.task.Revision,
					SubmittedBy: f.owner.ID, CreatedAt: time.Now().UTC(), SubmissionInput: domain.SubmissionInput{
						AttemptID: owner.identity.AttemptID, Summary: "保存原有交付", Artifacts: []domain.ArtifactRef{ref},
					}}
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					task, err := tx.Task(f.scope, f.task.ID)
					if err != nil {
						return err
					}
					if err := tx.InsertSubmission(f.scope, sub); err != nil {
						return err
					}
					task.Status, task.CurrentSubmissionID = domain.TaskSubmitted, sub.ID
					return tx.SaveTask(task.Task)
				}); err != nil {
					t.Fatal(err)
				}
				problem := response[struct{ Error domain.Problem }](t, f.requestVerifier(sub, f.child.ID), http.StatusForbidden).Error
				if !strings.Contains(problem.Message, "重新提交") {
					t.Fatalf("legacy submission has no recovery guidance: %+v", problem)
				}
				page := response[domain.Page[domain.Submission]](t, f.request("GET", f.path()+"/submissions", "", "", ""), http.StatusOK)
				if len(page.Items) != 1 || page.Items[0].ID != sub.ID || !slices.Equal(page.Items[0].Artifacts, []domain.ArtifactRef{ref}) {
					t.Fatalf("historical submission = %+v", page.Items)
				}
				return
			case "human submission":
				sliceRequest(t, h, "POST", f.path()+"/submissions", domain.SubmissionInput{AttemptID: owner.identity.AttemptID,
					Summary: "本地用户选择样本", Artifacts: []domain.ArtifactRef{ref}}, "human submit", 201, &sub)
			default:
				sub = f.submitForVerification(t, owner, []domain.ArtifactRef{ref})
			}
			if scenario == "other original grant survives restart" {
				close(owner.release)
				owner.release = nil
				f.waitForSettled(t, owner.identity.TurnID)
				reopenFixture(t, &f.fixture)
				h = sliceRoutes(t, f.fixture)
				f.server.Handler = h
				revoke()
				if err := f.s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
			}
			response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), 201)
			verifier := f.next(t)
			defer close(verifier.release)
			if scenario == "revoked before verifier read" || scenario == "regrant after clock rollback" {
				revoke()
				w := f.requestVerifier(sub, f.coordinator.ID)
				if w.Code != 403 {
					t.Errorf("new verification request after revocation = %d %s, want 403", w.Code, w.Body.String())
				}
				denied("verifier read after revocation", read(verifier, verifierMCP, ref, ""), "forbidden")
				denied("new verifier evidence after revocation", f.tool(verifier, verifierMCP, "record_verification",
					`{"idempotency_key":"unavailable","outcome":"passed","evidence":"样本已核对"}`), "forbidden")
				var replacement domain.ArtifactReadGrant
				if scenario == "regrant after clock rollback" {
					replacement = active
					replacement.ID = "new-grant-after-clock-rollback"
					replacement.CreatedAt = sub.CreatedAt.Add(-time.Hour)
					if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.InsertArtifactGrant(replacement) }); err != nil {
						t.Fatal(err)
					}
				} else {
					replacement = grant(f.task, f.owner, version, "grant after submission")
				}
				got = toolResponse[domain.ToolReadArtifactResult](t, read(owner, domain.MemberMCPPath, ref, replacement.ID))
				if got.ArtifactContent == nil || got.Content != content {
					t.Fatalf("ordinary member read under replacement grant = %+v", got)
				}
				denied("verifier read under grant created after submission", read(verifier, verifierMCP, ref, ""), "forbidden")
				if scenario == "regrant after clock rollback" {
					denied("new verdict after the clock rollback grant", f.tool(verifier, verifierMCP, "record_verification",
						`{"idempotency_key":"after-clock-rollback","outcome":"passed","evidence":"记入后发授权"}`), "forbidden")
					if w := f.requestVerifier(sub, f.coordinator.ID); w.Code != http.StatusForbidden {
						t.Errorf("fresh request with only the rollback grant = %d %s, want 403", w.Code, w.Body.String())
					}
				}
				page := response[domain.Page[domain.Submission]](t, f.request("GET", f.path()+"/submissions", "", "", ""), 200)
				if len(page.Items) != 1 || page.Items[0].ID != sub.ID || !slices.Equal(page.Items[0].Artifacts, []domain.ArtifactRef{ref}) {
					t.Fatalf("historical submission = %+v", page.Items)
				}
				return
			}
			got = toolResponse[domain.ToolReadArtifactResult](t, read(verifier, verifierMCP, ref, ""))
			if got.ArtifactContent == nil || got.Content != content || got.Version.ID != ref.VersionID {
				t.Fatalf("verifier read of selected version = %+v", got)
			}
			denied("verifier read of selectable but unselected version", read(verifier, verifierMCP, otherRef, ""), "forbidden")
			if scenario == "recorded evidence" {
				args := `{"idempotency_key":"record","outcome":"passed","evidence":"已核对固定版本"}`
				check := toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification", args))
				revoke()
				replay := toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification", args))
				if replay.ID != check.ID || replay.Evidence != check.Evidence {
					t.Fatalf("historical evidence replay = %+v", replay)
				}
				sliceRequest(t, h, "POST", f.path()+"/reviews", domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted},
					"accept preserved evidence", 201, nil)
			}
		})
	}
}
