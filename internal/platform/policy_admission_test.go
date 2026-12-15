package platform_test

import (
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func policyRequest(t *testing.T, f fixture, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "/api/v1/projects/" + string(f.scope.ProjectID) + "/channels/" + string(f.scope.ChannelID)
	r := httptest.NewRequest(method, "http://"+server.Addr+prefix+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if method == http.MethodPut {
		r.Header.Set("Idempotency-Key", key(method+" "+path+" "+body).PayloadSHA256)
	}
	w := httptest.NewRecorder()
	server.Handler.ServeHTTP(w, r)
	return w
}
func TestPolicyCannotScheduleAutomaticVerification(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "协作成员", domain.Permanent)
	body := `{"enabled":true,"allow_preparation":true}`
	policy := response[domain.Policy](t, policyRequest(t, f, http.MethodPut, "/policy", body), http.StatusOK)
	withVerifier := strings.TrimSuffix(body, "}") + `,"auto_verifier_member_id":"` + string(member.ID) + `"}`
	if w := policyRequest(t, f, http.MethodPut, "/policy", withVerifier); w.Code != http.StatusBadRequest {
		t.Fatalf("policy with automatic verification returned HTTP %d", w.Code)
	}
	current := response[domain.Policy](t, policyRequest(t, f, http.MethodGet, "/policy", ""), http.StatusOK)
	if current.ID != policy.ID || current.Revision != policy.Revision || !current.AllowPreparation {
		t.Fatal("rejected automatic verification changed the active policy")
	}
}
