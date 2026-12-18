package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentworkspace/internal/agentdiscovery"
)

func TestRESTProviderDiscovered(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var route *Route
	for _, candidate := range restRoutes(nil) {
		if candidate.Pattern == "/api/v1/providers/discovered" {
			route = &candidate
		}
	}
	if route == nil || route.Method != http.MethodGet {
		t.Fatal("discovered route is not registered")
	}
	recorder := httptest.NewRecorder()
	route.Handler(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/providers/discovered", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body)
	}
	var items []agentdiscovery.Discovered
	if err := json.Unmarshal(recorder.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != len(agentdiscovery.Catalog()) {
		t.Fatalf("got %d items", len(items))
	}
}
