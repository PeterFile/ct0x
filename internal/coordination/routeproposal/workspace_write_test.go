package routeproposal_test

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
)

func TestWorkspaceWriteLegacyCorpus(t *testing.T) {
	input, err := os.Open("testdata/workspace-write-legacy.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	scanner := bufio.NewScanner(input)
	seen := make(map[string]bool)
	categories := make(map[string]int)
	for scanner.Scan() {
		var row struct {
			ID             string `json:"case"`
			Category       string `json:"category"`
			Message        string `json:"message"`
			PriorRequest   string `json:"prior_request"`
			LegacyExpected *bool  `json:"legacy_expected"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil || row.ID == "" || seen[row.ID] || row.LegacyExpected == nil {
			t.Fatalf("invalid legacy case %q: %v", row.ID, err)
		}
		seen[row.ID] = true
		categories[row.Category]++
		t.Run(row.ID, func(t *testing.T) {
			in := routeproposal.Input{Message: row.Message, Project: routeproposal.Project{Name: "配置回归项目", DefaultRootLabel: "当前项目目录"}}
			if row.PriorRequest != "" {
				in.Quote = &routeproposal.Quote{Message: row.PriorRequest}
			}
			if _, err := routeproposal.Build(in); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	for category, count := range map[string]int{"write_prohibited": 121, "write_requested": 73, "approval_hold": 21, "additional_source": 12} {
		if categories[category] != count {
			t.Errorf("legacy category %s = %d, want %d", category, categories[category], count)
		}
	}
	if len(seen) != 227 || len(categories) != 4 {
		t.Fatalf("legacy corpus contains %d examples across %d categories", len(seen), len(categories))
	}
}
