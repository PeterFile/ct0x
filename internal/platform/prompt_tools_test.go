package platform_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func checkPromptTools(t *testing.T, f fixture, id domain.ExecutionIdentity, req domain.RunRequest) []domain.ToolName {
	t.Helper()
	want, err := f.s.ListMemberTools(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	body := req.Prompt
	if _, snapshot, ok := strings.Cut(body, "\n"); ok {
		body = snapshot
	}
	var packet struct {
		AvailableTools []domain.ToolName `json:"available_tools"`
	}
	if err := json.Unmarshal([]byte(body), &packet); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(packet.AvailableTools, want) || len(want) == 0 {
		t.Errorf("运行请求中的工具名为 %v，本轮 MCP 授权为 %v", packet.AvailableTools, want)
	}
	return want
}

func TestPromptToolsFollowRoleAndStage(t *testing.T) {
	f := collaborationSetup(t, false)
	work := f.next(t)
	close(work.release)
	f.waitForSettled(t, work.identity.TurnID)
	first := teamChat(t, f, "现在有多少待办？")
	tools := checkPromptTools(t, f.fixture, first.identity, first.request)
	if !slices.Contains(tools, domain.ToolChannelTodos) || slices.Contains(tools, domain.ToolSearchSkills) {
		t.Errorf("主频道接话人收到错误的工具 %v", tools)
	}
	if turn := readTurn(t, first.request); !turn.Coordination || turn.CanForward {
		t.Error("指定接话人应可管理频道，不能静默转交")
	}
	for _, duty := range []string{"shared to-dos", "request a pause", "pending until the task is paused", "Assemble a team", "native CLI tools", "local settings and permissions"} {
		if !strings.Contains(first.request.SystemPrompt, duty) {
			t.Errorf("接话人缺少职责说明 %q", duty)
		}
	}
	close(first.release)
	f.waitForSettled(t, first.identity.TurnID)

	discussion := teamChat(t, f, "先讨论一下按月统计的利弊")
	tools = checkPromptTools(t, f.fixture, discussion.identity, discussion.request)
	if discussion.request.NativeSessionID == "" || discussion.request.SessionID != first.request.SessionID ||
		!strings.Contains(discussion.request.Prompt, `"after_sequence":`) || slices.Contains(tools, domain.ToolChannelTodos) {
		t.Errorf("讨论应在原会话的增量包中收回待办工具 %v", tools)
	}
	stage := readTurn(t, discussion.request)
	if prompt := stage.Instructions; stage.Coordination || stage.CanForward || strings.Contains(prompt, "shared to-dos") || strings.Contains(prompt, "send_message") ||
		!strings.Contains(prompt, "without waiting or polling") || !strings.Contains(prompt, "schedules follow-ups") {
		t.Error("讨论轮应仅提示发言后结束并由平台调度后续回复")
	}
	close(discussion.release)
	f.waitForSettled(t, discussion.identity.TurnID)

	f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "请评审一下", RecipientMemberIDs: []domain.ID{f.coordinator.ID}}, key("guest"))
	guest := f.next(t)
	tools = checkPromptTools(t, f.fixture, guest.identity, guest.request)
	if turn := readTurn(t, guest.request); turn.CanAsk || turn.CanForward || turn.Coordination || turn.ProposalHeading != "" || !strings.Contains(turn.Instructions, "guest in this subarea") ||
		!slices.Equal(tools, []domain.ToolName{domain.ToolReadHistory, domain.ToolReadAttachment, domain.ToolSendMessage}) {
		t.Errorf("接话人临时受邀时收到错误的工具 %v", tools)
	}
	close(guest.release)
	f.waitForSettled(t, guest.identity.TurnID)

	f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "进度如何？", RecipientMemberIDs: []domain.ID{f.owner.ID}}, key("owner"))
	owner := f.next(t)
	defer close(owner.release)
	tools = checkPromptTools(t, f.fixture, owner.identity, owner.request)
	if !slices.Contains(tools, domain.ToolCoordinateTask) || slices.Contains(tools, domain.ToolDelegateWork) {
		t.Errorf("子区负责人答疑时收到错误的工具 %v", tools)
	}
}

func TestPromptToolsOmittedWithoutMCPRoute(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
	f, _, _ := newProviderStatusService(t, p)
	m := f.member(t, "成员", domain.Permanent)
	f.message(t, domain.MessageInput{Content: "你好", RecipientMemberIDs: []domain.ID{m.ID}}, key("no route"))
	checkNoMCPChat(t, nextRun(t, f.p))
}

func TestPromptToolsOmittedWithoutMCPURL(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "接话人", domain.Permanent)
	f.member(t, "队友", domain.Permanent)
	setChatDefault(t, f, lead.ID, "default")
	cfg := f.serviceConfig
	cfg.MCPURL = ""
	service, err := platform.New(cfg, f.db, f.p)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f.s = service
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"上次的结论是什么？", "你们讨论一下这份建议"} {
		msg := f.message(t, domain.MessageInput{Content: text}, key(text)).Message
		req := nextRun(t, f.p)
		waitForContextRun(t, f, f.scope, lead.ID, msg.ID)
		if req.MCPURL != "" || req.OpenQuestion == nil || !strings.Contains(req.Prompt, text) {
			t.Fatal("无 MCP 时应保留原话和原生提问入口")
		}
		checkNoMCPChat(t, req)
	}
}

func checkNoMCPChat(t *testing.T, req domain.RunRequest) {
	t.Helper()
	var packet map[string]json.RawMessage
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if _, present := packet["available_tools"]; present {
		t.Fatal("不支持 MCP 的运行器仍收到工具名单")
	}
	if !strings.Contains(req.SystemPrompt, "excerpt_only") || !strings.Contains(req.SystemPrompt, "overflow") {
		t.Error("没有回读能力时仍需说明短摘和缺失的上下文")
	}
	turn := readTurn(t, req)
	if turn.Coordination || turn.CanForward || turn.CanAsk != (req.OpenQuestion != nil) {
		t.Error("本轮原生提问入口与提问开关不符")
	}
	prompt := strings.ToLower(req.SystemPrompt + turn.Instructions)
	for _, hint := range []string{
		"read_history", "retrieve the original", "silently forward", "invite relevant", "send_message",
		"shared to-dos", "request a pause", "assign substantial", "assemble a team", "schedules follow-ups",
	} {
		if strings.Contains(prompt, hint) {
			t.Errorf("无 MCP 时不应提示 %q", hint)
		}
	}
}

func TestPromptCoordinatorRulesFollowGrants(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "接话人", domain.Permanent)
	setChatDefault(t, f, lead.ID, "default")
	lead.Tools = []domain.ToolName{domain.ToolChannelTodos}
	if _, err := f.s.SaveMember(f.ctx, f.scope, lead.ID, lead.MemberInput, key("limit")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	msg := f.message(t, domain.MessageInput{Content: "列一下本周的待办"}, key("todos")).Message
	req := nextRun(t, f.p)
	waitForContextRun(t, f, f.scope, lead.ID, msg.ID)
	turn := readTurn(t, req)
	if !turn.Coordination || turn.CanForward || turn.CanAsk || req.OpenQuestion != nil ||
		!slices.Contains(turn.AvailableTools, domain.ToolChannelTodos) || !strings.Contains(req.SystemPrompt, "shared to-dos") {
		t.Fatal("接话人只应收到可用的待办职责")
	}
	for _, rule := range []string{"silently forward", "request a pause", "Assign substantial", "Assemble a team", "append the user's original message"} {
		if strings.Contains(req.SystemPrompt+turn.Instructions, rule) {
			t.Errorf("接话人收到未授权的职责 %q", rule)
		}
	}
}
