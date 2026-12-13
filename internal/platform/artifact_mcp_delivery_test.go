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
)

func TestMCPArtifactReadTimelineRequiresDelivery(t *testing.T) {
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
	small := publish(smallBody, "small-sample")

	identity := owner.identity
	directBody := strings.Repeat("<", domain.MaxMCPToolPayloadBytes/6+1)
	directRef := publish(directBody, "large-sample")
	directInput := domain.ToolReadArtifactInput{ArtifactRef: directRef}
	read := func(w http.ResponseWriter, ref domain.ArtifactRef) {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_artifact","arguments":{"artifact_id":%q,"version_id":%q}}}`,
			ref.ArtifactID, ref.VersionID)
		r := httptest.NewRequest(http.MethodPost, "http://"+f.server.Addr+domain.MemberMCPPath, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Authorization", "Bearer "+owner.request.MCPToken)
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
		read(w, directRef)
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
		value, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{Name: domain.ToolReadArtifact, Input: directInput})
		if err != nil {
			t.Fatal(err)
		}
		checkRead(t, value.(domain.ToolReadArtifactResult), directRef, directBody)
		checkReceipt(t, before, directRef)
	})
}
