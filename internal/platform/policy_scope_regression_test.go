package platform_test

import (
	"encoding/json"

	"net/http"

	"testing"

	"agentworkspace/internal/domain"
)

func policyMCP[T any](t *testing.T, api *http.Server, token string, name domain.ToolName, input any) (T, error) {
	t.Helper()
	res := libraryRequest(t, api, http.MethodPost, domain.MemberMCPPath, "", token, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": input},
	})
	wire := libraryResponse[struct {
		Result struct {
			IsError bool                    `json:"isError"`
			Content []struct{ Text string } `json:"content"`
		}
	}](t, res, http.StatusOK)
	var out T
	if len(wire.Result.Content) != 1 {
		t.Fatalf("unexpected MCP %s response: %s", name, res.Body.String())
	}
	payload := []byte(wire.Result.Content[0].Text)
	if wire.Result.IsError {
		var problem domain.Problem
		if err := json.Unmarshal(payload, &problem); err != nil {
			t.Fatal(err)
		}
		return out, problem
	}
	err := json.Unmarshal(payload, &out)
	return out, err
}
