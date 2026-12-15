package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelHistoryMCP(t *testing.T) {
	f := newFixture(t)
	origin, confirmation := experienceMessages(t, f)
	sensitive := storedSourceMessage(t, f, domain.MessageInput{Content: "保留表头，token=fixture-hidden-secret"}, key("sensitive"))
	foreign := f
	foreign.scope = f.fixtureChannel(t, "另一频道", "separate-channel")
	hidden := storedSourceMessage(t, foreign, domain.MessageInput{Content: "保留表头，另一频道"}, key("hidden"))
	run := startConsoleRun(t, f)
	api := libraryAPI(t, f)
	type row struct {
		ID       domain.ID
		Content  string
		SourceID string `json:"source_id"`
		Kind     string
	}
	read := func(input map[string]any) []row {
		t.Helper()
		result, err := policyMCP[domain.Page[row]](t, api, run.ClaimToken, domain.ToolReadHistory, input)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range result.Items {
			if hit.ID == hidden.ID || strings.Contains(hit.Content, "fixture-hidden-secret") {
				t.Fatal("private text in shared record")
			}
		}
		return result.Items
	}
	if hits := read(map[string]any{"query": "保留表头"}); len(hits) != 1 || hits[0].ID != sensitive.ID || hits[0].SourceID == "" {
		t.Fatalf("history search returned %d hits", len(hits))
	}
	if hits := read(map[string]any{"query": "fixture-hidden-secret"}); len(hits) != 0 {
		t.Fatal("credential searchable")
	}
	if hits := read(map[string]any{"message_id": confirmation.ID, "around": 1}); len(hits) != 3 || hits[0].ID != origin.ID || hits[1].ID != confirmation.ID || hits[2].ID != sensitive.ID {
		t.Fatal("missing original neighbors")
	}
	query := map[string]any{"kind": "experience", "query": "CSV"}
	if hits := read(query); len(hits) != 0 {
		t.Fatal("unsaved conclusion in experience")
	}
	item, err := f.s.SaveExperience(f.ctx, f.scope.ProjectID, experienceInput(origin, confirmation, "CSV 导出"), key("explicit"))
	if err != nil {
		t.Fatal(err)
	}
	if hits := read(query); len(hits) != 1 || hits[0].ID != item.ID || hits[0].Kind != "experience" {
		t.Fatal("confirmed experience not searchable")
	}
}
