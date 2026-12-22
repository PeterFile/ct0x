package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestCodexLocalModelsAndEffort(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	cache := filepath.Join(home, "models_cache.json")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(cache, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"models":[
		{"slug":"fixture-a","display_name":"Fixture A","visibility":"list","default_reasoning_level":"high",
		"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"high"},{"effort":"--bad"}]},
		{"slug":"fixture-old","visibility":"hide","default_reasoning_level":"unknown"},
		{"slug":"fixture-a","visibility":"list"},{"slug":"--invalid","visibility":"list"},
		{"slug":"https://invalid.example/key","visibility":"list"},{"slug":"ignored","visibility":"none"}
	]}`)
	p := testRegistry(t, map[string]string{"codex": fixture(t, "codex", "model-choice")}, t.TempDir())
	defer p.Close()
	status, err := p.ProbeProvider(t.Context(), "codex")
	if err != nil || len(status.Models) != 2 {
		t.Fatalf("models=%+v err=%v", status.Models, err)
	}
	current, old := status.Models[0], status.Models[1]
	if current.ID != "fixture-a" || current.Name != "Fixture A" || current.IsHidden || current.DefaultThinkingLevel != "high" ||
		!slices.Equal(current.ThinkingLevels, []string{"low", "high"}) || !old.IsHidden || old.ID != "fixture-old" || old.DefaultThinkingLevel != "" {
		t.Fatalf("models=%+v", status.Models)
	}
	receipt, err := p.Run(t.Context(), domain.RunRequest{ProviderID: "codex", SessionID: "model-choice", Model: current.ID, ThinkingLevel: current.DefaultThinkingLevel,
		CWD: t.TempDir(), Prompt: "only new input", ClaimToken: "fixture-choice", MCPURL: "http://127.0.0.1:1" + domain.MemberMCPPath, MCPToken: "fixture-choice"}, nil)
	if err != nil || receipt.State != domain.RunSucceeded {
		t.Fatalf("run=%s err=%v", receipt.State, err)
	}
	write("{")
	status, err = p.ProbeProvider(t.Context(), "codex")
	if err != nil || len(status.Models) != 0 || status.Account != domain.AccountLoggedIn {
		t.Fatalf("optional cache interrupted probe: models=%+v account=%s err=%v", status.Models, status.Account, err)
	}
}

func TestACPModelLevelsBelongToCurrentModel(t *testing.T) {
	options, err := readACPConfig(json.RawMessage(`{"configOptions":[
		{"id":"model","type":"select","currentValue":"a","options":[{"group":"local","options":[{"value":"a"},{"value":"b"}]}]},
		{"id":"power","category":"thought_level","type":"select","currentValue":"max","options":[{"value":"low"},{"value":"max"}]}]}`), true)
	if err != nil {
		t.Fatal(err)
	}
	choices := acpModels(options)
	if len(choices) != 2 || !choices[0].IsDefault || !slices.Equal(choices[0].ThinkingLevels, []string{"low", "max"}) ||
		choices[0].DefaultThinkingLevel != "max" || choices[1].IsDefault || len(choices[1].ThinkingLevels) != 0 {
		t.Fatalf("models=%+v", choices)
	}
}

func TestClaudeModelMetadataIsOptional(t *testing.T) {
	for _, models := range []string{`null`, `"unknown"`, `[{"value":"a","displayName":"a","supportedEffortLevels":["high"]}]`} {
		w, _ := claudeTestPipeWire(t, []string{`{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{"claude_code_version":"fixture","models":` + models + `}}}`})
		conn := claudeConnection{w: w}
		info, err := conn.initialize()
		if err != nil || info.Version != "fixture" {
			t.Fatalf("model metadata affected handshake: %+v %v", info, err)
		}
		if strings.HasPrefix(models, "[") && (len(info.Models) != 1 || !slices.Equal(info.Models[0].ThinkingLevels, []string{"high"})) {
			t.Fatalf("models=%+v", info.Models)
		}
	}
}
