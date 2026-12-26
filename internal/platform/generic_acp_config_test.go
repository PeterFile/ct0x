package platform_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

const acpConfigFixtureSession = "offline-config-session"

type acpConfigFixtureCall struct {
	Method    string `json:"method"`
	SessionID string `json:"sessionId,omitempty"`
	ConfigID  string `json:"configId,omitempty"`
	Value     string `json:"value,omitempty"`
}

func TestGenericACPEnforcesMemberConfiguration(t *testing.T) {
	model := acpConfigFixtureCall{"session/set_config_option", acpConfigFixtureSession, "model-choice", "model-next"}
	canonicalModel := acpConfigFixtureCall{"session/set_config_option", acpConfigFixtureSession, "model", "model-next"}
	effort := acpConfigFixtureCall{"session/set_config_option", acpConfigFixtureSession, "next-effort", "deep"}
	baseEffort := acpConfigFixtureCall{"session/set_config_option", acpConfigFixtureSession, "base-effort", "light"}
	prompt := acpConfigFixtureCall{Method: "session/prompt", SessionID: acpConfigFixtureSession}
	for _, tc := range []struct {
		name, model, effort string
		state               domain.RunState
		reply, reason       string
		afterSetup          []acpConfigFixtureCall
	}{
		{"legacy-default", "", "", domain.RunSucceeded, "model-base/normal", "", []acpConfigFixtureCall{prompt}},
		{"default-ignores-config", "", "", domain.RunSucceeded, "model-base/normal", "", []acpConfigFixtureCall{prompt}},
		{"already-selected", "model-base", "normal", domain.RunSucceeded, "model-base/normal", "", []acpConfigFixtureCall{prompt}},
		{"both", "model-next", "deep", domain.RunSucceeded, "model-next/deep", "", []acpConfigFixtureCall{model, effort, prompt}},
		{"model-only", "model-next", "", domain.RunSucceeded, "model-next/normal", "", []acpConfigFixtureCall{model, prompt}},
		{"uncategorized-model", "model-next", "", domain.RunSucceeded, "model-next/normal", "", []acpConfigFixtureCall{canonicalModel, prompt}},
		{"reasoning-only", "", "light", domain.RunSucceeded, "model-base/light", "", []acpConfigFixtureCall{baseEffort, prompt}},
		{"unsupported-model", "Next Model", "", domain.RunNotStarted, "", "不支持指定的模型", nil},
		{"unadvertised-model", "model-next", "", domain.RunNotStarted, "", "不支持指定的模型", nil},
		{"unsupported-reasoning", "model-next", "light", domain.RunNotStarted, "", "不支持指定的推理级别", []acpConfigFixtureCall{model}},
		{"malformed-offer", "model-next", "", domain.RunNotStarted, "", "无效的模型配置", nil},
		{"refused-model", "model-next", "", domain.RunNotStarted, "", "拒绝应用模型设置", []acpConfigFixtureCall{model}},
		{"refused-reasoning", "model-next", "deep", domain.RunNotStarted, "", "拒绝应用推理级别设置", []acpConfigFixtureCall{model, effort}},
		{"malformed-ack", "model-next", "", domain.RunNotStarted, "", "无效的模型配置回执", []acpConfigFixtureCall{model}},
		{"unconfirmed-ack", "model-next", "", domain.RunNotStarted, "", "未确认模型设置", []acpConfigFixtureCall{model}},
		{"model-reset", "model-next", "deep", domain.RunNotStarted, "", "未确认模型设置", []acpConfigFixtureCall{model, effort}},
		{"invalid-rpc-reply", "model-next", "", domain.RunUnknown, "", "需对账", []acpConfigFixtureCall{model}},
		{"unclean-exit", "model-next", "", domain.RunUnknown, "", "需对账", []acpConfigFixtureCall{model}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			d := genericEvidenceDescriptor(t, root, tc.name, provider.TransportACP)
			d.NoAccount, d.Capabilities.MCPToolRoute, d.Capabilities.Workspace = true, false, true
			d.Args = []string{"-test.run=^TestGenericACPConfigFixtureProcess$"}
			s, _ := openGenericEvidenceService(t, root, newGenericEvidenceRegistry(t, d))
			f, member := genericEvidenceMember(t, s, d.ID)
			in := member.MemberInput
			in.Model, in.ThinkingLevel = tc.model, tc.effort
			if _, err := s.SaveMember(f.ctx, f.scope, member.ID, in, key("member-settings")); err != nil {
				t.Fatal(err)
			}
			f.message(t, domain.MessageInput{Content: "请回应这条消息", RecipientMemberIDs: []domain.ID{member.ID}}, key("config-run"))
			var run domain.AgentRun
			waitFor(t, func() bool {
				page, err := s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				if len(page.Items) == 0 {
					return false
				}
				run = page.Items[0]
				return run.Receipt != nil || run.State == domain.RunUnknown
			})
			raw, err := os.ReadFile(filepath.Join(root, "data", "projects", string(f.scope.ProjectID), "work", "acp-config-calls.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("offline ACP calls:\n%s", raw)
			var calls []acpConfigFixtureCall
			dec := json.NewDecoder(bytes.NewReader(raw))
			for {
				var call acpConfigFixtureCall
				if err := dec.Decode(&call); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				calls = append(calls, call)
			}
			wantCalls := append([]acpConfigFixtureCall{{Method: "initialize"}, {Method: "session/new"}}, tc.afterSetup...)
			if !slices.Equal(calls, wantCalls) {
				t.Errorf("ACP calls = %+v, want %+v", calls, wantCalls)
			}
			if run.State != tc.state || run.Process.PID <= 1 || !strings.Contains(run.Reason, tc.reason) {
				t.Errorf("run = %s, process = %d, reason = %q, want %s and %q", run.State, run.Process.PID, run.Reason, tc.state, tc.reason)
			}
			if tc.state == domain.RunSucceeded {
				if run.Receipt == nil || run.Receipt.AcceptedAt == nil || run.Receipt.FinishedAt == nil {
					t.Error("missing success, acceptance, or terminal receipt")
				} else if run.Receipt.Text != tc.reply {
					t.Errorf("reply = %q, want %q", run.Receipt.Text, tc.reply)
				}
			} else {
				if run.AcceptedAt != nil || run.Reply != nil || (run.Receipt != nil && (run.Receipt.FinishedAt != nil || run.Receipt.Provider != nil)) {
					t.Error("configuration failure accepted input, posted a reply, recorded a prompt finish time, or attached provider evidence")
				}
				if tc.state == domain.RunNotStarted && (run.Receipt == nil || !strings.Contains(run.Receipt.Reason, tc.reason)) {
					t.Errorf("configuration failure receipt did not contain %q", tc.reason)
				}
			}
		})
	}
}

func TestGenericACPConfigFixtureProcess(t *testing.T) {
	if mode := os.Getenv("AW_GENERIC_EVIDENCE_FIXTURE"); mode != "" {
		os.Exit(runACPConfigFixture(mode))
	}
}

func runACPConfigFixture(mode string) int {
	log, err := os.Create("acp-config-calls.jsonl")
	if err != nil {
		return 1
	}
	defer log.Close()
	input, output, trace := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout), json.NewEncoder(log)
	modelID, model, effort := "model-choice", "model-base", "normal"
	if mode == "uncategorized-model" {
		modelID = "model"
	}
	for phase := 0; ; phase++ {
		var req struct {
			JSONRPC, Method string
			ID              int
			Params          struct {
				ProtocolVersion int
				CWD             string
				MCPServers      []json.RawMessage
				SessionID       string
				ConfigID        string
				Value           string
			}
		}
		err := input.Decode(&req)
		if errors.Is(err, io.EOF) {
			return 0
		}
		if err != nil || req.JSONRPC != "2.0" || req.ID <= 0 {
			return 1
		}
		p := req.Params
		if trace.Encode(acpConfigFixtureCall{req.Method, p.SessionID, p.ConfigID, p.Value}) != nil {
			return 1
		}
		response := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			if phase != 0 || p.ProtocolVersion != 1 {
				return 1
			}
			response["result"] = map[string]int{"protocolVersion": 1}
		case "session/new":
			if phase != 1 || !filepath.IsAbs(p.CWD) || p.MCPServers == nil || len(p.MCPServers) != 0 {
				return 1
			}
			result := map[string]any{"sessionId": acpConfigFixtureSession}
			switch mode {
			case "legacy-default", "unadvertised-model":
			case "malformed-offer", "default-ignores-config":
				result["configOptions"] = json.RawMessage(`[{"id":"model-choice","name":"Model","type":"select","category":"model","currentValue":"model-base","options":[{"value":7,"name":"Next Model"}]}]`)
			default:
				result["configOptions"] = fixtureACPConfigOptions(modelID, model, effort)
			}
			response["result"] = result
		case "session/set_config_option":
			if phase < 2 || p.SessionID != acpConfigFixtureSession {
				return 1
			}
			switch {
			case mode == "refused-model" || mode == "unclean-exit" || (mode == "refused-reasoning" && p.ConfigID == "next-effort"):
				if !writeACPConfigFixtureText(output, "premature text") {
					return 1
				}
				response["error"] = map[string]any{"code": -32602, "message": "fixture rejected setting"}
			case mode == "malformed-ack":
				response["result"] = map[string]any{"configOptions": "invalid snapshot"}
			case mode == "unconfirmed-ack":
				response["result"] = map[string]any{"configOptions": fixtureACPConfigOptions(modelID, model, effort)}
			case mode == "invalid-rpc-reply":
				response["id"] = req.ID + 1
				response["result"] = map[string]any{"configOptions": fixtureACPConfigOptions(modelID, model, effort)}
			default:
				switch {
				case p.ConfigID == modelID && p.Value == "model-next":
					model = p.Value
				case p.ConfigID == "base-effort" && model == "model-base" && p.Value == "light":
					effort = p.Value
				case p.ConfigID == "next-effort" && model == "model-next" && p.Value == "deep":
					effort = p.Value
				default:
					return 1
				}
				options := fixtureACPConfigOptions(modelID, model, effort)
				if mode == "model-reset" && p.ConfigID == "next-effort" {
					model = "model-base"
					options[0]["currentValue"] = model
				}
				response["result"] = map[string]any{"configOptions": options}
			}
		case "session/prompt":
			if phase < 2 || p.SessionID != acpConfigFixtureSession || !writeACPConfigFixtureText(output, model+"/"+effort) {
				return 1
			}
			response["result"] = map[string]string{"stopReason": "end_turn"}
		default:
			return 1
		}
		if output.Encode(response) != nil || (mode == "unclean-exit" && req.Method == "session/set_config_option") {
			return 1
		}
	}
}

func fixtureACPConfigOptions(modelID, model, effort string) []map[string]any {
	models := map[string]any{"id": modelID, "name": "Model", "type": "select", "currentValue": model,
		"options": json.RawMessage(`[{"value":"model-base","name":"Base Model"},{"value":"model-next","name":"Next Model"}]`)}
	if modelID != "model" {
		models["category"] = "model"
	}
	efforts := map[string]any{"id": "base-effort", "name": "Reasoning", "type": "select", "category": "thought_level", "currentValue": effort,
		"options": json.RawMessage(`[{"value":"normal","name":"Normal"},{"value":"light","name":"Light"}]`)}
	if model == "model-next" {
		efforts["id"] = "next-effort"
		efforts["options"] = json.RawMessage(`[{"group":"supported","name":"Supported","options":[{"value":"normal","name":"Normal"},{"value":"deep","name":"Deep"}]}]`)
	}
	return []map[string]any{models, efforts}
}

func writeACPConfigFixtureText(output *json.Encoder, text string) bool {
	return output.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
		"sessionId": acpConfigFixtureSession, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}},
	}}) == nil
}
