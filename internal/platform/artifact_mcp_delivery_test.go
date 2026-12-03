package platform_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func TestMCPArtifactReadTimelineRequiresDelivery(t *testing.T) {
	for _, role := range []string{"member", "verifier"} {
		t.Run(role, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer close(owner.release)

			publish := func(body, key string) domain.ArtifactRef {
				t.Helper()
				payload := fmt.Sprintf(`{"name":"交付样本","task_id":%q,"content":%q}`, f.task.ID, body)
				version := response[domain.ArtifactVersion](t, f.request("POST", channelAPI(f.scope)+"/artifacts", payload, key, ""), http.StatusCreated)
				return domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
			}
			const smallBody = "可以完整交付的样本正文"
			largeBody := strings.Repeat("<", httpapi.MaxJSONBodyBytes/6+1)
			small := publish(smallBody, "small-sample")
			large := publish(largeBody, "large-sample")

			endpoint, run, identity := domain.MemberMCPPath, owner, owner.identity
			call := f.s.CallMemberTool
			var directInput any = domain.ToolReadArtifactInput{ArtifactRef: large}
			if role == "verifier" {
				submission := f.submitForVerification(t, owner, []domain.ArtifactRef{small, large})
				response[domain.Verification](t, f.requestVerifier(submission, f.child.ID), http.StatusCreated)
				run = f.next(t)
				defer close(run.release)
				var err error
				identity, err = f.s.AuthenticateVerifier(f.ctx, run.request.MCPToken)
				if err != nil {
					t.Fatal(err)
				}
				endpoint, call, directInput = verifierMCP, f.s.CallVerifierTool, large
			}
			read := func(w http.ResponseWriter, ref domain.ArtifactRef) {
				body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_artifact","arguments":{"artifact_id":%q,"version_id":%q}}}`,
					ref.ArtifactID, ref.VersionID)
				r := httptest.NewRequest(http.MethodPost, "http://"+f.server.Addr+endpoint, strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "application/json, text/event-stream")
				r.Header.Set("Authorization", "Bearer "+run.request.MCPToken)
				f.server.Handler.ServeHTTP(w, r)
			}
			timeline := func(t *testing.T) []domain.ArtifactRead {
				t.Helper()
				path := "/api/v1/me/agent-runs/" + string(identity.TurnID)
				got := response[domain.AgentRun](t, f.request("GET", path, "", "", ""), http.StatusOK)
				if got.ID != identity.TurnID || got.Scope != identity.Scope || got.MemberID != identity.MemberID {
					t.Fatalf("timeline has the wrong turn, scope or actor: %+v", got.Turn)
				}
				return got.ArtifactReads
			}
			checkRead := func(t *testing.T, value domain.ToolReadArtifactResult, ref domain.ArtifactRef, body string) {
				t.Helper()
				if value.ArtifactContent == nil || value.Version.ArtifactID != ref.ArtifactID || value.Version.ID != ref.VersionID || value.Content != body {
					t.Fatalf("read did not return the complete artifact version %v", ref)
				}
			}
			checkReceipt := func(t *testing.T, before []domain.ArtifactRead, ref domain.ArtifactRef) {
				t.Helper()
				got := timeline(t)
				if len(got) != len(before)+1 || got[0].ArtifactRef != ref || got[0].ID == "" ||
					got[0].CreatedAt.IsZero() || !slices.Equal(got[1:], before) {
					t.Fatalf("timeline does not contain exactly one new receipt for %v: %+v", ref, got)
				}
			}

			t.Run("delivered", func(t *testing.T) {
				before := timeline(t)
				w := httptest.NewRecorder()
				read(w, small)
				checkRead(t, toolResponse[domain.ToolReadArtifactResult](t, w), small, smallBody)
				checkReceipt(t, before, small)
			})
			t.Run("over_limit", func(t *testing.T) {
				before := timeline(t)
				w := httptest.NewRecorder()
				read(w, large)
				got := response[struct {
					Error  struct{ Code int }
					Result json.RawMessage
				}](t, w, http.StatusOK)
				if got.Error.Code != -32603 || len(got.Result) != 0 {
					t.Fatalf("oversized response = %d %s, want JSON-RPC error -32603 without a result", w.Code, w.Body.String())
				}
				if after := timeline(t); !slices.Equal(after, before) {
					t.Errorf("oversized response changed artifact reads from %d to %d", len(before), len(after))
				}
			})
			for _, failure := range []struct {
				name   string
				writer failingMCPResponseWriter
			}{
				{"write_error", failingMCPResponseWriter{writeErr: errors.New("broken pipe")}},
				{"short_write", failingMCPResponseWriter{shortWrite: true}},
				{"flush_error", failingMCPResponseWriter{flushErr: errors.New("connection reset")}},
			} {
				t.Run(failure.name, func(t *testing.T) {
					before := timeline(t)
					read(&failure.writer, small)
					if failure.writer.status != http.StatusOK {
						t.Fatalf("response writer received status %d, want %d", failure.writer.status, http.StatusOK)
					}
					if after := timeline(t); !slices.Equal(after, before) {
						t.Errorf("failed response changed artifact reads from %d to %d", len(before), len(after))
					}
				})
			}
			t.Run("direct_service", func(t *testing.T) {
				before := timeline(t)
				value, err := call(f.ctx, identity, domain.MemberCall{Name: domain.ToolReadArtifact, Input: directInput})
				if err != nil {
					t.Fatal(err)
				}
				checkRead(t, value.(domain.ToolReadArtifactResult), large, largeBody)
				checkReceipt(t, before, large)
			})
		})
	}
}
