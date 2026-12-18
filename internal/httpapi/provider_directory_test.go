package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentworkspace/internal/providerdir"
)

func TestRESTProviderDirectory(t *testing.T) {
	var route *Route
	for _, candidate := range restRoutes(nil) {
		if candidate.Pattern == "/api/v1/providers/directory" {
			route = &candidate
		}
	}
	if route == nil || route.Method != http.MethodGet {
		t.Fatal("directory route is not registered")
	}
	get := func(target string) []providerdir.Entry {
		t.Helper()
		recorder := httptest.NewRecorder()
		route.Handler(recorder, httptest.NewRequest(http.MethodGet, target, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", target, recorder.Code, recorder.Body)
		}
		var entries []providerdir.Entry
		if err := json.Unmarshal(recorder.Body.Bytes(), &entries); err != nil {
			t.Fatal(err)
		}
		return entries
	}
	if len(get("/api/v1/providers/directory")) != len(providerdir.Presets()) {
		t.Fatal("unfiltered list is incomplete")
	}
	if got := get("/api/v1/providers/directory?q=deepseek"); len(got) == 0 || got[0].ID != "deepseek" {
		t.Fatalf("got %+v", got)
	}
}
