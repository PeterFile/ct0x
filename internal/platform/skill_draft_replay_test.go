package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

type skillDraftFixtureReply struct {
	Endpoint, Authorization, Receipt string
}

func skillDraftReplayInput() domain.ToolCreateSkillDraftInput {
	return domain.ToolCreateSkillDraftInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "draft"},
		Name: "reviewed-draft", Content: skillMarkdown("reviewed-draft", "成员草稿")}
}

func skillDraftFixtureMCP(t *testing.T, binding skillDraftFixtureReply, name domain.ToolName, args any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, binding.Endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", binding.Authorization)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", domain.MemberMCPVersion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reply := httptest.NewRecorder()
	reply.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(reply, resp.Body); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestSkillDraftReplayAfterAcceptance(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	active := make(chan skillDraftFixtureReply, 1)
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reply skillDraftFixtureReply
		if err := json.NewDecoder(r.Body).Decode(&reply); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case active <- reply:
		case <-r.Context().Done():
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(gate.Close)
	d := genericEvidenceDescriptor(t, root, "skill-draft-replay", provider.TransportACP)
	d.NoAccount = true
	d.Args = []string{"-test.run=^TestSkillDraftReplayFixtureProcess$"}
	d.Env = append(d.Env, "AW_SKILL_DRAFT_REPLAY_GATE="+gate.URL)
	d.Timeout = 15 * time.Second
	s, _ := openGenericEvidenceService(t, root, newGenericEvidenceRegistry(t, genericEvidenceBase{}, d))
	f, owner := genericEvidenceMember(t, s, d.ID)
	server := libraryAPI(t, f)
	memberPath := channelAPI(f.scope) + "/members/" + string(owner.ID)
	member := owner.MemberInput
	member.Tools = []domain.ToolName{domain.ToolCreateSkillDraft, domain.ToolSubmitResult}
	libraryResponse[domain.Member](t, libraryRequest(t, server, http.MethodPatch, memberPath, "grant", "", member), http.StatusOK)
	f.message(t, domain.MessageInput{Content: "目标：整理核对结果", Routing: domain.RoutePublic}, key("goal"))
	work := f.message(t, domain.MessageInput{Content: "按刚才讨论的开始做"}, key("start"))
	if work.Task == nil {
		t.Fatal("chat did not admit the fixture task")
	}
	var binding skillDraftFixtureReply
	select {
	case binding = <-active:
	case <-time.After(5 * time.Second):
		runs, err := s.AgentRuns(t.Context(), f.scope, owner.ID, domain.PageQuery{Limit: 1})
		if err == nil && len(runs.Items) == 1 {
			t.Fatalf("offline adapter did not return its first draft response in state %s: %s", runs.Items[0].State, runs.Items[0].Reason)
		}
		t.Fatal("offline adapter did not return its first draft response")
	}
	var first libraryRPCResult
	if err := json.Unmarshal([]byte(binding.Receipt), &first); err != nil {
		t.Fatal(err)
	}
	draft := libraryToolPayload[domain.SkillSnapshot](t, first, false)
	if draft.ID == "" || draft.Source != domain.ProjectDraftSkill || draft.ProjectID != f.scope.ProjectID || draft.ChannelID != f.scope.ChannelID {
		t.Fatalf("draft saved outside the assigned turn's channel: %+v", draft)
	}
	dataDir := filepath.Join(root, "data")
	files := libraryFileHashes(t, dataDir)
	submission := toolResponse[domain.Submission](t, skillDraftFixtureMCP(t, binding, domain.ToolSubmitResult,
		map[string]any{"idempotency_key": "result", "task_id": work.Task.ID, "summary": "整理完成"}))
	taskPath := channelAPI(f.scope) + "/tasks/" + string(work.Task.ID)
	libraryResponse[domain.Review](t, libraryRequest(t, server, http.MethodPost, taskPath+"/reviews", "accept", "",
		domain.ReviewInput{SubmissionID: submission.ID, Outcome: domain.ReviewAccepted}), http.StatusCreated)

	args := skillDraftReplayInput()
	call := func(in domain.ToolCreateSkillDraftInput) *httptest.ResponseRecorder {
		return skillDraftFixtureMCP(t, binding, domain.ToolCreateSkillDraft, in)
	}
	if got := call(args); got.Code != http.StatusOK || got.Body.String() != binding.Receipt {
		t.Errorf("draft replay after acceptance = HTTP %d %s, want original receipt %s", got.Code, got.Body.String(), binding.Receipt)
	} else {
		t.Log("draft replay after acceptance returned the original response byte for byte")
	}
	denied := func(label string, in domain.ToolCreateSkillDraftInput, want domain.Code) {
		t.Helper()
		got := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, call(in), http.StatusOK), true)
		if got.Code != want {
			t.Errorf("%s returned %s, want %s", label, string(got.Code), string(want))
		}
	}
	changed := args
	changed.Content = skillMarkdown(args.Name, "另一份草稿")
	denied("changed payload after acceptance", changed, domain.Conflict)
	changed.IdempotencyKey = "new-draft"
	denied("new draft after acceptance", changed, domain.PreconditionFailed)

	revoked := member
	revoked.Tools = []domain.ToolName{domain.ToolSubmitResult}
	libraryResponse[domain.Member](t, libraryRequest(t, server, http.MethodPatch, memberPath, "revoke", "", revoked), http.StatusOK)
	denied("replay after removing the draft tool", args, domain.Forbidden)
	libraryResponse[domain.Member](t, libraryRequest(t, server, http.MethodPatch, memberPath, "restore", "", member), http.StatusOK)
	sliceRequest(t, server.Handler, http.MethodDelete, memberPath, nil, "leave", http.StatusOK, nil)
	denied("replay after the member left", args, domain.Forbidden)
	if got := libraryFileHashes(t, dataDir); !maps.Equal(got, files) {
		t.Errorf("persistent files after replay and rejected drafts = %v, want %v", got, files)
	}

	finish()
	run := waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	if run.Receipt == nil || run.Receipt.Process.PID <= 1 {
		t.Fatalf("offline adapter did not complete with a process receipt: %+v", run.Receipt)
	}
	if got := call(args); got.Code != http.StatusUnauthorized {
		t.Errorf("replay after the turn ended = HTTP %d %s, want HTTP 401", got.Code, got.Body.String())
	}
}

func TestSkillDraftDelegatedTurnCannotCreateDraft(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	member := f.child.MemberInput
	member.Tools = []domain.ToolName{domain.ToolHandbackWork, domain.ToolCreateSkillDraft}
	memberPath := channelAPI(f.scope) + "/members/" + string(f.child.ID)
	libraryResponse[domain.Member](t, libraryRequest(t, f.server, http.MethodPatch, memberPath, "grant", "", member), http.StatusOK)
	libraryResponse[domain.WorkDelegation](t, libraryRequest(t, f.server, http.MethodPost, f.path()+"/delegations", "delegate", "",
		domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "核对结果"}), http.StatusCreated)
	child := f.next(t)
	defer close(child.release)
	reply := libraryResponse[libraryRPCResult](t, libraryRequest(t, f.server, http.MethodPost, domain.MemberMCPPath, "", child.request.MCPToken,
		map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": domain.ToolCreateSkillDraft, "arguments": skillDraftReplayInput()}}), http.StatusOK)
	if got := libraryToolPayload[domain.Problem](t, reply, true); got.Code != domain.Forbidden {
		t.Fatalf("draft from a delegated turn returned %s, want forbidden", string(got.Code))
	}
}

func TestSkillDraftReplayFixtureProcess(t *testing.T) {
	gate := os.Getenv("AW_SKILL_DRAFT_REPLAY_GATE")
	if gate == "" {
		return
	}
	input, output := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	var setup struct {
		MCPServers []struct {
			Name, URL string
			Headers   []struct{ Name, Value string }
		}
	}
	for _, method := range []string{"initialize", "session/new", "session/prompt"} {
		var req struct {
			ID     int
			Method string
			Params json.RawMessage
		}
		if input.Decode(&req) != nil || req.Method != method || req.ID == 0 {
			os.Exit(1)
		}
		var result any
		switch method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"mcpCapabilities": map[string]bool{"http": true}}}
		case "session/new":
			if json.Unmarshal(req.Params, &setup) != nil || len(setup.MCPServers) != 1 || setup.MCPServers[0].Name != domain.MemberMCPName ||
				len(setup.MCPServers[0].Headers) != 1 || setup.MCPServers[0].Headers[0].Name != "Authorization" {
				os.Exit(1)
			}
			result = map[string]string{"sessionId": "offline-draft-replay"}
		case "session/prompt":
			server := setup.MCPServers[0]
			binding := skillDraftFixtureReply{Endpoint: server.URL, Authorization: server.Headers[0].Value}
			binding.Receipt = skillDraftFixtureMCP(t, binding, domain.ToolCreateSkillDraft, skillDraftReplayInput()).Body.String()
			body, err := json.Marshal(binding)
			if err != nil {
				os.Exit(1)
			}
			resp, err := http.Post(gate, "application/json", bytes.NewReader(body))
			if err != nil {
				os.Exit(1)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				os.Exit(1)
			}
			result = map[string]string{"stopReason": "end_turn"}
		}
		if output.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
			os.Exit(1)
		}
	}
	os.Exit(0)
}
