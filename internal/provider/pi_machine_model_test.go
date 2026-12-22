package provider

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestPiMachinePlanDynamicOAuthCatalog(t *testing.T) {
	setup := func(t *testing.T, modelsJSON string, api, baseURL string) *executableBinding {
		t.Helper()
		dir := t.TempDir()
		if modelsJSON != "" {
			if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(modelsJSON), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"oauth-vendor":{"access":"tok"}}`), 0600); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(t.TempDir(), "pi")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0700); err != nil {
			t.Fatal(err)
		}
		file, err := executableStat(bin)
		if err != nil {
			t.Fatal(err)
		}
		return &executableBinding{
			selection: domain.ProviderSelection{ID: "pi", Path: bin, Version: "1.5.2", Transport: "rpc", ExecutableIdentity: "id-1"},
			files:     []executableFile{file},
			driver: &piBinding{account: piAccountBinding{
				model:   domain.ConnectionModel{Provider: "oauth-vendor", Model: "model-x"},
				source:  dir,
				api:     api,
				baseURL: baseURL,
			}},
			accountReady: true,
		}
	}

	t.Run("no-models-json-uses-dynamic-catalog", func(t *testing.T) {
		b := setup(t, "", "vendor-responses", "https://api.vendor.example/backend/v1")
		plan, err := bindPiMachinePlan(b)
		if err != nil || !plan.builtinCatalog || plan.settings.API != "vendor-responses" ||
			plan.settings.BaseURL != "https://api.vendor.example/backend/v1" || plan.destination != "api.vendor.example:443" {
			t.Fatalf("bindPiMachinePlan = %+v, err = %v", plan, err)
		}
		if !plan.current() {
			t.Fatal("builtinCatalog plan.current() returned false")
		}
		req := MachineModelRequest{
			Purpose:      MachineModelRoute,
			Instructions: "sys",
			Developer:    "dev",
			Schema:       []byte(`{"type":"object"}`),
		}
		joined := strings.Join(piMachineRPCArgs(plan, req), " ")
		requireEnglishMachineInstructions(t, joined, "Return only", "JSON Schema")
		if strings.Count(joined, string(req.Schema)) != 1 {
			t.Fatalf("内置目录缺少唯一的结构化输出要求 %s", joined)
		}
		plan.builtinCatalog = false
		joined = strings.Join(piMachineRPCArgs(plan, req), " ")
		if strings.Contains(joined, string(req.Schema)) || !strings.Contains(joined, "sys\ndev") {
			t.Fatalf("已配置模型应保留两层指令，另行传递 Schema %s", joined)
		}
	})

	t.Run("models-json-missing-selected-vendor-falls-back", func(t *testing.T) {
		b := setup(t, `{"providers":{"other":{"baseUrl":"https://other.example/v1","api":"openai-completions","models":[{"id":"m1"}]}}}`, "vendor-responses", "https://api.vendor.example/v1")
		plan, err := bindPiMachinePlan(b)
		if err != nil || !plan.builtinCatalog {
			t.Fatalf("fallback bindPiMachinePlan = %+v, err = %v", plan, err)
		}
	})

	t.Run("rejects-insecure-or-private-endpoints", func(t *testing.T) {
		for _, badURL := range []string{
			"http://api.vendor.example/v1",
			"https://127.0.0.1/v1",
			"https://api.vendor.example:8443/v1",
			"https://api.vendor.example/v1?x=1",
			"",
		} {
			b := setup(t, "", "vendor-responses", badURL)
			if _, err := bindPiMachinePlan(b); !errors.Is(err, domain.Unavailable) {
				t.Errorf("endpoint %q unexpectedly accepted: err=%v", badURL, err)
			}
		}
	})
}

func TestVerifyPiMachineAccountAcceptsOAuthAndAPIKey(t *testing.T) {
	model := domain.ConnectionModel{Provider: "oauth-vendor", Model: "model-x"}
	for _, tc := range []struct {
		payload string
		wantErr bool
	}{
		{`{"provider":"oauth-vendor","status":"ready","authType":"oauth"}`, false},
		{`{"provider":"oauth-vendor","status":"ready","authType":"api_key"}`, false},
		{`{"provider":"oauth-vendor","status":"not_ready","authType":"oauth"}`, true},
		{`{"provider":"other","status":"ready","authType":"oauth"}`, true},
	} {
		cmd := exec.Command("printf", "%s", tc.payload)
		err := verifyPiMachineAccount(cmd, model)
		if (err != nil) != tc.wantErr {
			t.Fatalf("payload=%s err=%v wantErr=%t", tc.payload, err, tc.wantErr)
		}
	}
}

func TestExchangePiMachineModelContentBlocks(t *testing.T) {
	makePlan := func() (piMachinePlan, *executableBinding) {
		b := &executableBinding{
			selection: domain.ProviderSelection{ID: "pi", Path: "/tmp/pi", Version: "1.5.2", Transport: "rpc", ExecutableIdentity: "id-1"},
			driver:    &piBinding{account: piAccountBinding{model: domain.ConnectionModel{Provider: "oauth-vendor", Model: "model-x"}}},
		}
		plan := piMachinePlan{
			binding:  b,
			model:    b.pi().account.model,
			settings: piMachineSettings{API: "vendor-responses", BaseURL: "https://api.vendor.example/v1"},
		}
		return plan, b
	}

	runWithAssistantContent := func(t *testing.T, contentJSON string) (MachineModelReply, error) {
		t.Helper()
		plan, _ := makePlan()
		inR, inW, _ := os.Pipe()
		outR, outW, _ := os.Pipe()
		t.Cleanup(func() {
			_ = inR.Close()
			_ = inW.Close()
			_ = outR.Close()
			_ = outW.Close()
		})
		go func() {
			dec := json.NewDecoder(inR)
			enc := json.NewEncoder(outW)
			for {
				var cmd map[string]any
				if dec.Decode(&cmd) != nil {
					return
				}
				switch cmd["type"] {
				case "get_state":
					_ = enc.Encode(map[string]any{
						"id": cmd["id"], "type": "response", "command": "get_state", "success": true,
						"data": map[string]any{
							"sessionId": "pi-sess-1", "isStreaming": false, "isCompacting": false, "messageCount": 0,
							"model": map[string]any{
								"provider": plan.model.Provider, "id": plan.model.Model,
								"api": plan.settings.API, "baseUrl": plan.settings.BaseURL,
							},
						},
					})
				case "set_auto_retry", "set_auto_compaction":
					_ = enc.Encode(map[string]any{"id": cmd["id"], "type": "response", "command": cmd["type"], "success": true, "data": map[string]any{}})
				case "prompt":
					_ = enc.Encode(map[string]any{"id": cmd["id"], "type": "response", "command": "prompt", "success": true, "data": map[string]any{"disposition": "started"}})
					_ = enc.Encode(map[string]any{
						"type": "agent_end",
						"messages": []map[string]any{{
							"role": "assistant", "provider": plan.model.Provider, "model": plan.model.Model, "stopReason": "stop",
							"content": json.RawMessage(contentJSON),
						}},
					})
					_ = enc.Encode(map[string]any{"type": "agent_settled", "aborted": false})
				}
			}
		}()
		incoming := make(chan json.RawMessage, 16)
		done := make(chan struct{})
		w := &wire{ctx: t.Context(), input: inW, output: outR, incoming: incoming, done: done}
		go func() {
			defer close(incoming)
			dec := json.NewDecoder(outR)
			for {
				var raw json.RawMessage
				if dec.Decode(&raw) != nil {
					return
				}
				select {
				case incoming <- raw:
				case <-done:
					return
				}
			}
		}()
		return exchangePiMachineModel(w, plan, func() bool { return true }, MachineModelRequest{Purpose: MachineModelRoute, Prompt: "hi", MaxOutput: 4096})
	}

	reply, err := runWithAssistantContent(t, `[{"type":"thinking","text":"..."},{"type":"text","text":"{\"intent\":\"chat\"}"}]`)
	if err != nil || reply.Text != `{"intent":"chat"}` || reply.State != domain.CompactionCompleted {
		t.Fatalf("thinking + single text failed: reply=%+v err=%v", reply, err)
	}
	if _, err := runWithAssistantContent(t, `[{"type":"toolCall","text":"x"}]`); !errors.Is(err, errProtectedModelOutput) {
		t.Fatalf("toolCall block was not rejected: err=%v", err)
	}
	if _, err := runWithAssistantContent(t, `[{"type":"text","text":"a"},{"type":"text","text":"b"}]`); !errors.Is(err, errProtectedModelOutput) {
		t.Fatalf("multiple text blocks were not rejected: err=%v", err)
	}
}

func TestPiMachinePlanBindsConfiguredLocalIdentity(t *testing.T) {
	account := configuredPiFixture(t, "http://127.0.0.1:11434/v1")
	if err := os.WriteFile(filepath.Join(account.source, "auth.json"), []byte(`{"local":{"type":"api_key","key":"fixture"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := executableStat(bin)
	if err != nil {
		t.Fatal(err)
	}
	binding := &executableBinding{selection: domain.ProviderSelection{ID: "pi", Version: "1.5.2", Path: bin, Transport: "rpc", ExecutableIdentity: "test"}, files: []executableFile{file}, driver: &piBinding{account: account}, accountReady: true}
	plan, err := bindPiMachinePlan(binding)
	if err != nil || plan.local == nil || plan.destination != "" || !plan.current() {
		t.Fatalf("local plan not confined: %v", err)
	}
	for _, address := range []string{"127.0.0.1:11434", "api.openai.com:443", "127.0.0.1:443"} {
		req := httptest.NewRequest("CONNECT", address, nil)
		if plan.egressDestination(req) != "" {
			t.Fatalf("raw tunnel authorized for %s", address)
		}
	}
	if err := os.WriteFile(account.config.path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if plan.current() {
		t.Fatal("warm plan survived model replacement")
	}
	if _, err := bindPiMachinePlan(binding); err == nil {
		t.Fatal("stale local model accepted after configuration changed")
	}
}

func TestPiMachineModelDoesNotReplaceExplicitUnavailableSelection(t *testing.T) {
	r := testRegistry(t, nil, t.TempDir())
	entry, _ := r.lookup("pi")
	pi := entry.driver.(*piDriver)
	models := r.MachineModels()
	pi.ConfigureConnection(domain.ConnectionModel{Provider: "configured", Model: "group/model"})
	for _, purpose := range []MachineModelPurpose{MachineModelRoute, MachineModelSummary} {
		var issue domain.Problem
		_, providerID, err := models.run(t.Context(), MachineModelRequest{Purpose: purpose, Prompt: "synthetic"})
		if !errors.As(err, &issue) || issue.Message != piAccountUnavailable.Message || providerID != "" {
			t.Fatalf("unexpected provider fallback: %s %v", providerID, err)
		}
	}
}

func TestPiMachineModelPicksObservedLocalModelWithoutExplicitSelection(t *testing.T) {
	r := testRegistry(t, nil, t.TempDir())
	entry, _ := r.lookup("pi")
	pi := entry.driver.(*piDriver)
	models := r.MachineModels()
	account := configuredPiFixture(t, "http://127.0.0.1:11434/v1")
	status := domain.ProviderStatus{DriverSpec: entry.spec}
	status.Connection.ResolvedModel = account.model
	status.Connection.ConfigRevision = account.revision()
	pi.rememberExecutable(&executableBinding{selection: status.Selection(), driver: &piBinding{account: account}})
	if _, _, err := models.run(t.Context(), MachineModelRequest{Purpose: MachineModelSummary, Prompt: "synthetic"}); !errors.Is(err, piAccountUnavailable) {
		t.Fatalf("local model did not handle summary: %v", err)
	}
	if pi.ConnectionObservation(status) != nil {
		t.Fatal("summary recorded a route observation")
	}
	_, err := NewMessageRouter(models).ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
	observation := pi.ConnectionObservation(status)
	if !errors.Is(err, domain.Unavailable) || observation == nil || observation.Reason != piAccountUnavailable.Message || observation.ObservedAt.IsZero() {
		t.Fatalf("local model did not record its route failure: %+v, %v", observation, err)
	}
	status.Connection.ConfigRevision = "stale"
	if pi.ConnectionObservation(status) != nil {
		t.Fatal("route observation survived a configuration mismatch")
	}
}
