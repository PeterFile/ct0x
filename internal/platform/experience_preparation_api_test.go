package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestProjectExperienceRequiresHumanEvidence(t *testing.T) {
	f, owner, fixtureListener := newExperiencePreparationFixture(t, domain.ToolReadHistory)
	api := libraryAPI(t, f)
	origin, approval, task := approvePreparationParent(t, f, api)
	if approval.Question.RequestedTask == nil || approval.Question.RequestedTask.Title != "目标：核对旧版 CSV 导出" {
		t.Fatalf("expected work approval for the CSV investigation, got %+v", approval.Question.RequestedTask)
	}
	turn := fixtureListener.next(t)
	if err := turn.out.Encode(experienceFixtureCall{StopReason: "refusal"}); err != nil {
		t.Fatal(err)
	}
	waitProviderRun(t, f, owner.ID, domain.RunFailed)

	channel := channelAPI(f.scope)
	taskPath := channel + "/tasks/" + string(task.ID)
	postSource := func(key, text string, reply domain.ID) domain.Message {
		t.Helper()
		return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channel+"/messages", key, "",
			domain.MessageInput{Content: text, ReplyToMessageID: reply, RecipientMemberIDs: []domain.ID{"unavailable-fixture-recipient"}}), http.StatusCreated).Message
	}
	confirmation := postSource("confirm", "确认保留旧版导出器。", origin.ID)
	libraryResponse[domain.Attempt](t, libraryRequest(t, api, http.MethodPost, taskPath+"/attempts", "retry-attempt", "",
		domain.AttemptInput{}), http.StatusCreated)
	turn = fixtureListener.next(t)
	history := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, http.MethodGet,
		channel+"/history?subarea_id="+string(task.ID), "", "", nil), http.StatusOK)
	idx := slices.IndexFunc(history.Items, func(m domain.Message) bool { return strings.HasPrefix(m.Content, "开始执行任务：") })
	if idx < 0 || history.Items[idx].SenderID != domain.LocalUser || history.Items[idx].SourceKind != domain.SourcePolicy {
		t.Fatal("starting the attempt did not produce the platform's user-labeled start notice")
	}
	notice := history.Items[idx]
	history = libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, http.MethodGet,
		channel+"/history?message_id="+string(approval.AnswerMessageID), "", "", nil), http.StatusOK)
	if idx := slices.IndexFunc(history.Items, func(m domain.Message) bool {
		return m.ID == approval.AnswerMessageID && m.SourceKind == domain.SourcePolicy
	}); idx < 0 {
		t.Fatal("the user's approval did not produce its canonical policy message")
	}

	path := experiencePath(f)
	if got := libraryRequest(t, api, http.MethodPost, path, "notice", "", experienceInput(origin, notice, "启动通知")); got.Code != http.StatusForbidden {
		t.Errorf("REST start notice returned HTTP %d, want HTTP 403", got.Code)
	}
	manual := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, api, http.MethodPost, path, "manual", "",
		experienceInput(origin, confirmation, "用户收录")), http.StatusCreated)
	if manual.ConfirmationMessageID != confirmation.ID || manual.ConfirmedAt.IsZero() || manual.Decision != "保留旧版导出方式" {
		t.Fatalf("local-user save lost its manually selected conclusion or source: %+v", manual)
	}

	rows := toolResponse[domain.Page[domain.HistoryRecord]](t, turn.call(t, domain.ToolReadHistory, domain.ToolReadHistoryInput{Kind: "experience"}, false))
	if len(rows.Items) != 1 || rows.Items[0].ID != manual.ID {
		t.Fatal("work history missing user-confirmed record")
	}
	turn.finish(t)
	waitProviderRun(t, f, owner.ID, domain.RunSucceeded)
	finished, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || finished.Status != domain.TaskCompleted {
		t.Fatalf("reading project experience blocked completion: %v", err)
	}
}

func TestPreparationSplitReplaysAfterParentRevision(t *testing.T) {
	f, owner, fixtureListener := newExperiencePreparationFixture(t, domain.ToolCreateTask, domain.ToolSendMessage)
	api := libraryAPI(t, f)
	_, _, parent := approvePreparationParent(t, f, api)
	turn := fixtureListener.next(t)
	args := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "split"}, Title: "核对准备事项", Description: "列出核对结果"}
	first := turn.call(t, domain.ToolCreateTask, args, false)
	child := toolResponse[domain.Task](t, first)
	channel := channelAPI(f.scope)
	parentPath := channel + "/tasks/" + string(parent.ID)
	childPath := channel + "/tasks/" + string(child.ID)
	detail := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, childPath, "", "", nil), http.StatusOK)
	if detail.Mandate == nil || detail.Mandate.ParentTaskID != parent.ID || detail.Mandate.ParentMandateID == "" ||
		child.ChannelID != parent.ChannelID || child.WorkspaceWrite {
		t.Fatalf("preparation split has incorrect authority: %+v", detail)
	}
	message := domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "message"}, Content: "已列出准备事项"}
	sent := turn.call(t, domain.ToolSendMessage, message, false)
	toolResponse[domain.MessageResult](t, sent)
	updated := libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, http.MethodPost, parentPath+"/work-inputs", "new-constraint", "",
		domain.WorkInput{Content: "只使用当日样本", Constraint: "只使用当日样本"}), http.StatusCreated)
	if updated.TaskRevision != parent.Revision+1 {
		t.Fatalf("parent task work input advanced to revision %d, want %d", updated.TaskRevision, parent.Revision+1)
	}
	replay := turn.call(t, domain.ToolCreateTask, args, false)
	if replay.Code != first.Code || !bytes.Equal(replay.Body.Bytes(), first.Body.Bytes()) {
		got := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, replay, http.StatusOK), true)
		t.Errorf("split replay after parent revision returned %s, want the original receipt", string(got.Code))
	} else {
		t.Log("split replay after parent revision returned the original MCP response byte for byte")
	}
	denied := func(label string, reply *httptest.ResponseRecorder, want domain.Code) {
		t.Helper()
		got := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, reply, http.StatusOK), true)
		if got.Code != want {
			t.Errorf("%s returned %s, want %s", label, string(got.Code), string(want))
		}
	}
	changed := args
	changed.Title = "不同的准备事项"
	denied("changed split payload", turn.call(t, domain.ToolCreateTask, changed, false), domain.Conflict)
	changed.IdempotencyKey = "new-split"
	denied("new split from the stale turn", turn.call(t, domain.ToolCreateTask, changed, false), domain.PreconditionFailed)
	if got := turn.call(t, domain.ToolSendMessage, message, false); got.Code != sent.Code || !bytes.Equal(got.Body.Bytes(), sent.Body.Bytes()) {
		t.Errorf("send_message replay after parent revision = HTTP %d %s, want the original response", got.Code, got.Body)
	}
	message.IdempotencyKey = "new-message"
	denied("new send_message from the stale turn", turn.call(t, domain.ToolSendMessage, message, false), domain.PreconditionFailed)
	if got := turn.call(t, domain.ToolCreateTask, args, true); got.Code != http.StatusUnauthorized {
		t.Errorf("split replay with an invalid bearer returned HTTP %d, want HTTP 401", got.Code)
	}
	revoked := owner.MemberInput
	revoked.Tools = []domain.ToolName{domain.ToolSendMessage}
	libraryResponse[domain.Member](t, libraryRequest(t, api, http.MethodPatch, channel+"/members/"+string(owner.ID), "revoke", "", revoked), http.StatusOK)
	denied("split replay with the tool revoked", turn.call(t, domain.ToolCreateTask, args, false), domain.Forbidden)
	persisted := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet,
		channel+"/tasks", "", "", nil), http.StatusOK)
	if len(persisted.Items) != 2 || !slices.ContainsFunc(persisted.Items, func(task domain.Task) bool { return task.ID == child.ID }) {
		t.Error("task list did not preserve exactly one committed child")
	}
	turn.finish(t)
}

func approvePreparationParent(t *testing.T, f fixture, api *http.Server) (domain.Message, domain.Decision, domain.Task) {
	t.Helper()
	path := channelAPI(f.scope)
	libraryResponse[domain.Policy](t, libraryRequest(t, api, http.MethodPut, path+"/policy", "preparation", "", domain.PolicyInput{
		Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, MaxAdmissions: 2}), http.StatusOK)
	const goal = "目标：核对旧版 CSV 导出"
	spec := fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal}
	fixtureRoutes.Store(goal, spec)
	defer fixtureRoutes.Delete(goal)
	work := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, path+"/messages", "start", "",
		domain.MessageInput{Content: goal}), http.StatusCreated)
	origin := work.Message
	if err := f.s.AdvanceMessageRouteForTest(context.WithValue(f.ctx, fixtureRouteKey{}, spec), f.scope, origin.ID); err != nil {
		t.Fatal(err)
	}
	decisions := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scopedDecisionList(f.scope), "", "", nil), http.StatusOK)
	pos := slices.IndexFunc(decisions.Items, func(d domain.Decision) bool {
		return d.SourceMessageID == origin.ID && d.Question.Action == domain.AuthorizeWork
	})
	if pos < 0 {
		t.Fatalf("chat did not ask the user to authorize the task: %+v", decisions)
	}
	pending := decisions.Items[pos]
	choice := 0
	answer := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, "/api/v1/me/decisions/"+string(pending.ID)+"/answer",
		"authorize", "", domain.AnswerInput{Version: pending.Version, OptionIndex: &choice}), http.StatusOK)
	tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet, path+"/tasks",
		"", "", nil), http.StatusOK)
	if answer.AnswerMessageID == "" || len(tasks.Items) != 1 {
		t.Fatal("user approval did not create its task and answer receipt")
	}
	return origin, answer, tasks.Items[0]
}

const experiencePreparationGate = "AW_EXPERIENCE_PREPARATION_GATE"

type experienceFixtureCall struct {
	Payload    json.RawMessage `json:"payload,omitempty"`
	WrongToken bool
	StopReason string
}

type experienceFixtureReply struct {
	Status int
	Body   string
}

type experienceFixtureListener struct{ *net.TCPListener }

type experienceFixtureTools struct {
	in     *json.Decoder
	out    *json.Encoder
	prompt string
}

func newExperiencePreparationFixture(t *testing.T, names ...domain.ToolName) (fixture, domain.Member, experienceFixtureListener) {
	t.Helper()
	return experiencePreparationFixture(t, false, names...)
}

func experiencePreparationFixture(t *testing.T, cancelUnavailable bool, names ...domain.ToolName) (fixture, domain.Member, experienceFixtureListener) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	d := genericEvidenceDescriptor(t, root, "experience-preparation", provider.TransportACP)
	d.Args = []string{"-test.run=^TestExperiencePreparationFixtureProcess$"}
	d.Env = append(d.Env, experiencePreparationGate+"="+listener.Addr().String())
	d.NoAccount = true
	d.Timeout = 20 * time.Second
	registry := newGenericEvidenceRegistry(t, genericEvidenceBase{}, d)
	if cancelUnavailable {
		registry = newGenericEvidenceRegistry(t, acpCancelUnavailable{registry})
	}
	s, _ := prepareGenericEvidenceService(t, root, registry)
	f, owner := genericEvidenceMember(t, s, d.ID)
	member := owner.MemberInput
	member.Tools = names
	api := libraryAPI(t, f)
	owner = libraryResponse[domain.Member](t, libraryRequest(t, api, http.MethodPatch, channelAPI(f.scope)+"/members/"+string(owner.ID),
		"grant-tools", "", member), http.StatusOK)
	f.startLegacyChannel(t)
	return f, owner, experienceFixtureListener{listener}
}

func (listener experienceFixtureListener) next(t *testing.T) experienceFixtureTools {
	t.Helper()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatalf("offline ACP fixture did not reach session/prompt: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	turn := experienceFixtureTools{in: json.NewDecoder(conn), out: json.NewEncoder(conn)}
	if err := turn.in.Decode(&turn.prompt); err != nil {
		t.Fatal(err)
	}
	return turn
}

func (f experienceFixtureTools) finish(t *testing.T) {
	t.Helper()
	if err := f.out.Encode(experienceFixtureCall{}); err != nil {
		t.Fatal(err)
	}
}

func (f experienceFixtureTools) call(t *testing.T, name domain.ToolName, args any, wrongToken bool) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.out.Encode(experienceFixtureCall{Payload: payload, WrongToken: wrongToken}); err != nil {
		t.Fatal(err)
	}
	var reply experienceFixtureReply
	if err := f.in.Decode(&reply); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	response.WriteHeader(reply.Status)
	response.Body.WriteString(reply.Body)
	return response
}

func TestExperiencePreparationFixtureProcess(t *testing.T) {
	gate := os.Getenv(experiencePreparationGate)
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
		if err := input.Decode(&req); err != nil || req.Method != method || req.ID == 0 {
			t.Fatalf("ACP expected %s, got %s: %v", method, req.Method, err)
		}
		var result any
		switch method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"mcpCapabilities": map[string]bool{"http": true}}}
		case "session/new":
			if json.Unmarshal(req.Params, &setup) != nil || len(setup.MCPServers) != 1 || setup.MCPServers[0].Name != domain.MemberMCPName ||
				len(setup.MCPServers[0].Headers) != 1 || setup.MCPServers[0].Headers[0].Name != "Authorization" {
				t.Fatal("ACP did not receive the member MCP server")
			}
			result = map[string]string{"sessionId": "offline-experience-preparation"}
		case "session/prompt":
			var prompt struct {
				Prompt []struct{ Text string }
			}
			if err := json.Unmarshal(req.Params, &prompt); err != nil || len(prompt.Prompt) == 0 {
				t.Fatalf("ACP did not receive the prompt: %v", err)
			}
			server := setup.MCPServers[0]
			reason := runExperiencePreparationCalls(t, gate, server.URL, server.Headers[0].Value, prompt.Prompt[len(prompt.Prompt)-1].Text)
			result = map[string]string{"stopReason": reason}
		}
		if err := output.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func runExperiencePreparationCalls(t *testing.T, gate, endpoint, auth, prompt string) string {
	t.Helper()
	control, err := net.DialTimeout("tcp4", gate, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	in, out := json.NewDecoder(control), json.NewEncoder(control)
	if err := out.Encode(prompt); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	for {
		var call experienceFixtureCall
		if err := in.Decode(&call); err != nil {
			t.Fatal(err)
		}
		if len(call.Payload) == 0 {
			if call.StopReason != "" {
				return call.StopReason
			}
			return "end_turn"
		}
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(call.Payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", auth)
		if call.WrongToken {
			req.Header.Set("Authorization", "Bearer "+strings.Repeat("0", 64))
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", domain.MemberMCPVersion)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := out.Encode(experienceFixtureReply{Status: resp.StatusCode, Body: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
}
