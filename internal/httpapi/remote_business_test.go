package httpapi

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

type remoteBusinessStub struct{ domain.Service }

func (remoteBusinessStub) SendMessage(_ context.Context, scope domain.Scope, in domain.MessageInput, m domain.Mutation) (domain.MessageResult, error) {
	if m.Key != "original" || len(m.PayloadSHA256) != 64 || scope.ProjectID != "p" || scope.ChannelID != "c" {
		return domain.MessageResult{}, domain.Invalid
	}
	if in.Content == "conflict" {
		return domain.MessageResult{}, domain.Problem{Code: domain.Conflict, Message: "private", NativeReview: &domain.NativeReconcileReview{}}
	}
	return domain.MessageResult{
		Message: domain.Message{ID: "m", Scope: scope, Sequence: 3, Content: in.Content, RecipientMemberIDs: in.RecipientMemberIDs,
			Route: &domain.MessageRouteReceipt{Status: domain.MessageRouteResolved, Detail: "private"}},
		Deliveries:       []domain.Delivery{{ID: "d", State: domain.DeliveryQueued, Error: "private"}},
		DeliveryOutcomes: []domain.RecipientDeliveryOutcome{{RecipientMemberID: "u", Status: domain.DeliveryOutcomeQueued, Reason: "private"}},
	}, nil
}

func (remoteBusinessStub) SendDirectMessage(_ context.Context, chat domain.ID, in domain.DirectMessageInput, _ domain.Mutation) (domain.MessageResult, error) {
	return domain.MessageResult{Message: domain.Message{ID: "m", DirectChatID: chat, Content: in.Content, Sequence: 1, ReplyToMessageID: in.ReplyToMessageID}}, nil
}

func (remoteBusinessStub) CreateBranch(_ context.Context, in domain.BranchInput, _ domain.Mutation) (domain.DirectChat, error) {
	return domain.DirectChat{ID: "branch", DirectChatInput: domain.DirectChatInput{BotID: in.BotID},
		Branch:        &domain.ChatBranch{Source: in.Source, AnchorMessageID: "anchor", MessageCount: 5, Model: &domain.BotModel{ProviderID: "private"}},
		LastMessageID: "anchor", ThroughMessageID: "anchor", Session: domain.DirectSession{NativeID: "private"}}, nil
}

func (remoteBusinessStub) SetConversationPin(_ context.Context, in domain.ConversationPin, _ domain.Mutation) (domain.ConversationPin, error) {
	return in, nil
}

func (remoteBusinessStub) OpenPrimaryChat(_ context.Context, bot domain.ID, _ domain.Mutation) (domain.DirectChat, error) {
	return domain.DirectChat{ID: "primary", DirectChatInput: domain.DirectChatInput{BotID: bot}, Session: domain.DirectSession{NativeID: "private"}}, nil
}

func (remoteBusinessStub) CreateTask(_ context.Context, scope domain.Scope, in domain.TaskInput, _ domain.Mutation) (domain.Task, error) {
	return domain.Task{ID: "t", ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskInput: in, Status: domain.TaskQueued}, nil
}

func (remoteBusinessStub) StartAttempt(_ context.Context, scope domain.Scope, task domain.ID, _ domain.AttemptInput, _ domain.Mutation) (domain.Attempt, error) {
	return domain.Attempt{ID: "run", ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskID: task, State: domain.RunStarting, AssignmentID: "private"}, nil
}

func (remoteBusinessStub) AnswerDecision(_ context.Context, id domain.ID, in domain.AnswerInput, _ domain.Mutation) (domain.Decision, error) {
	return domain.Decision{ID: id, Version: in.Version, Status: domain.DecisionAnswered, AnswerText: in.Text,
		MandateID: "private", AssignmentID: "private", AuthorTurnID: "turn",
		Question: domain.DecisionQuestion{Text: "问题", RequestedTask: &domain.TaskInput{Title: "private"}}}, nil
}

func (remoteBusinessStub) DirectDecisions(_ context.Context, id domain.ID, _ domain.PageQuery) (domain.Page[domain.Decision], error) {
	return domain.Page[domain.Decision]{Items: []domain.Decision{{ID: "dq_1", DirectChatID: id, BotID: "bot",
		Question:            domain.DecisionQuestion{Permission: true, Facts: "测试 请求执行一次命令\n工作目录 /private/home\n命令 echo ok"},
		AuthorityGeneration: 4, MandateID: "private"}}}, nil
}

func (remoteBusinessStub) AttachmentContent(_ context.Context, scope domain.Scope, id domain.ID) (domain.AttachmentContent, error) {
	return domain.AttachmentContent{Attachment: domain.Attachment{ID: id, Scope: scope, BlobHash: "private"}, Content: "ok"}, nil
}

func (remoteBusinessStub) UploadDirectAttachment(_ context.Context, chat domain.ID, name string, body io.Reader, key string) (domain.Attachment, error) {
	raw, err := io.ReadAll(body)
	if err != nil || string(raw) != "data" || key == "" {
		return domain.Attachment{}, domain.Invalid
	}
	return domain.Attachment{ID: "a", DirectChatID: chat, Name: name, BlobHash: "private"}, nil
}

func TestRemoteBusiness(t *testing.T) {
	handler, err := routeHandler(remoteRoutes(remoteBusinessStub{}))
	if err != nil {
		t.Fatal(err)
	}
	const channel = "/projects/p/channels/c"
	const direct = "/direct-chats/d"
	for _, tc := range []struct {
		method, path, body string
		status             int
		want               string
	}{
		{"POST", channel + "/messages", `{"content":"检查","recipient_member_ids":["u"]}`, 201, `"recipient_member_ids":["u"]`},
		{"POST", channel + "/messages", `{"content":"conflict"}`, 409, `"code":"conflict"`},
		{"POST", channel + "/messages", `{"content":"请推送"}`, 403, `"code":"forbidden"`},
		{"POST", channel + "/messages", `{"content":"请推送\n\n[文件](/api/v1/projects/p/channels/c/attachments/file/content)","attachment_ids":["file"]}`, 403, `"code":"forbidden"`},
		{"POST", channel + "/messages", `{"content":"检查","references":[{"path":"/private"}]}`, 403, `"code":"forbidden"`},
		{"POST", channel + "/messages", `{"content":"检查","steer_turn_id":"turn"}`, 403, `"code":"forbidden"`},
		{"POST", channel + "/messages", `{"content":"检查","device_id":"local"}`, 400, `"code":"invalid"`},
		{"GET", channel + "/attachments/a/content", "", 200, `"content":"ok"`},
		{"POST", direct + "/attachments?name=file", "data", 201, `"direct_chat_id":"d"`},
		{"POST", direct + "/messages", `{"content":"收到","reply_to_message_id":"src"}`, 201, `"reply_to_message_id":"src"`},
		{"POST", direct + "/messages", `{"content":"检查\n\n[文件](/api/v1/direct-chats/d/attachments/a/content)","attachment_ids":["a"]}`, 201, `"direct_chat_id":"d"`},
		{"POST", direct + "/messages", `{"content":"[文件](/api/v1/direct-chats/d/attachments/a/content)","attachment_ids":["a"]}`, 201, `"direct_chat_id":"d"`},
		{"POST", direct + "/messages", `{"content":"请推送\n\n[文件](/api/v1/direct-chats/d/attachments/a/content)","attachment_ids":["a"]}`, 403, `"code":"forbidden"`},
		{"POST", direct + "/messages", `{"content":"请推送","attachment_ids":["a"]}`, 403, `"code":"forbidden"`},
		{"POST", direct + "/messages", `{"content":"提交并创建 PR"}`, 403, `"code":"forbidden"`},
		{"POST", "/direct-chats/branches", `{"source":{"direct_chat_id":"d","message_id":"m"},"bot_id":"b"}`, 201, `"message_count":5`},
		{"POST", "/direct-chats/branches", `{"source":{"direct_chat_id":"d","message_id":"m"},"bot_id":"b","worktree":{}}`, 403, `"code":"forbidden"`},
		{"POST", "/direct-chats/branches", `{"source":{"direct_chat_id":"d","message_id":"m"},"bot_id":"b","model":{}}`, 403, `"code":"forbidden"`},
		{"PUT", "/conversations/pin", `{"direct_chat_id":"d","pinned":false}`, 200, `"pinned":false`},
		{"POST", "/bots/b/primary-chat", `{}`, 200, `"bot_id":"b"`},
		{"POST", channel + "/tasks", `{"title":"检查","description":"核对结果"}`, 201, `"status":"queued"`},
		{"POST", channel + "/tasks", `{"title":"检查","requirement":"open a PR"}`, 403, `"code":"forbidden"`},
		{"POST", channel + "/tasks", `{"title":"检查","repository_ids":["repo"]}`, 403, `"code":"forbidden"`},
		{"POST", channel + "/tasks/t/attempts", `{}`, 201, `"state":"starting"`},
		{"POST", channel + "/tasks/t/attempts", `{"switch_id":"u","active_attempt_id":"run"}`, 403, `"code":"forbidden"`},
		{"GET", direct + "/decisions", "", 200, `命令 echo ok`},
		{"POST", "/me/decisions/question/answer", `{"version":1,"text":"确认"}`, 200, `"answer_text":"确认"`},
		{"POST", "/me/decisions/question/answer", `{"version":1,"text":"请推送"}`, 403, `"code":"forbidden"`},
		{"POST", "/me/decisions/question/answer", `{"version":1,"answers":[{"question_id":"q","text":"请推送"}]}`, 403, `"code":"forbidden"`},
		{"POST", "/me/decisions/question/answer", `{"version":1,"permanent":true}`, 403, `"code":"forbidden"`},
	} {
		headers := http.Header{"Idempotency-Key": {"original"}}
		if tc.body == "data" {
			headers.Set("Content-Type", "application/octet-stream")
		}
		w := callHTTP(t, &http.Server{Addr: "ct0x.internal", Handler: handler}, tc.method, "/api/v1"+tc.path, tc.body, headers)
		body := w.Body.String()
		if w.Code != tc.status || !strings.Contains(body, tc.want) || strings.Contains(body, "private") || strings.Contains(body, "native_review") || strings.Contains(body, "authority_generation") {
			t.Errorf("%s %s: got %d %s, want %d containing %s", tc.method, tc.path, w.Code, body, tc.status, tc.want)
		}
	}
}

func TestRemoteStreamProjection(t *testing.T) {
	bus := coordination.NewEvents()
	snap := domain.WorkspaceChanges{ProjectID: "p", Files: []domain.WorkspaceFileChange{
		{Path: "src/main.go", Preview: &domain.DiffPreview{Lines: []domain.DiffPreviewLine{{Text: "private"}}}},
		{Path: "/private/home"},
		{Path: "file", OldPath: "../private"},
	}}
	handler, err := routeHandler(remoteRoutes(workspaceChangesStub{bus: bus, get: func(domain.ID) (domain.WorkspaceChanges, error) { return snap, nil }}))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	client := &http.Client{Timeout: 5 * time.Second}
	for _, path := range []string{"/api/v1/projects/p/workspace-changes", "/api/v1/projects/p/workspace-changes/stream", eventsPath + "?activity_project_id=p&activity_channel_id=c"} {
		res, err := client.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			t.Errorf("%s: got %d", path, res.StatusCode)
			continue
		}
		reader := bufio.NewReader(res.Body)
		want := "src/main.go"
		if strings.HasPrefix(path, eventsPath) {
			scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
			bus.Publish(domain.Event{Type: domain.EventProvider, EntityID: "private"})
			bus.Publish(domain.Event{Type: domain.EventMessage, Scope: scope, EntityID: "msg"})
			bus.PublishLiveActivity(scope, "turn", "member", domain.ProviderActivity{Text: "临时活动", Tool: &domain.ProviderToolActivity{Key: "tool", Kind: domain.LiveCommand, State: domain.LiveToolRunning, LiveToolDetails: domain.LiveToolDetails{Detail: "private"}}})
			want = "临时活动"
		}
		var received string
		for !strings.Contains(received, want) || want == "临时活动" && !strings.Contains(received, `"entity_id":"msg"`) {
			line, err := reader.ReadString('\n')
			received += line
			if err != nil {
				t.Fatalf("%s: %v, received %q", path, err, received)
			}
		}
		res.Body.Close()
		if strings.Contains(received, "private") || strings.Contains(received, "preview") || strings.Contains(received, "tools") {
			t.Errorf("remote projection leaked internal details: %s", received)
		}
	}
	if snap.Files[0].Preview == nil {
		t.Fatal("remote projection modified the host snapshot")
	}
}

func (remoteBusinessStub) Bots(context.Context, domain.PageQuery) (domain.Page[domain.Bot], error) {
	return domain.Page[domain.Bot]{Items: []domain.Bot{{ID: "bot", Name: "助手", WorkspaceID: "private",
		BotDefaults: domain.BotDefaults{BotModel: domain.BotModel{ProviderID: "test", Model: "basic"}, Role: "private", Skills: []string{"private"}}}}}, nil
}

func (remoteBusinessStub) Members(_ context.Context, scope domain.Scope, _ domain.PageQuery) (domain.Page[domain.Member], error) {
	return domain.Page[domain.Member]{Items: []domain.Member{{ID: "member", ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
		MemberInput: domain.MemberInput{TaskID: "area", Name: "助手", ProviderID: "private", Role: "private"}}}}, nil
}

func (remoteBusinessStub) Task(_ context.Context, scope domain.Scope, id domain.ID) (domain.TaskDetails, error) {
	return domain.TaskDetails{
		Task: domain.Task{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, ID: id,
			TaskInput: domain.TaskInput{RepositoryIDs: domain.RepositorySelection{"private"}, Title: "检查"}},
		Startable: true, Mandate: &domain.Mandate{ID: "private"}, Assignment: &domain.Assignment{ID: "private"},
	}, nil
}

func (remoteBusinessStub) History(_ context.Context, scope domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	if scope.ProjectID != "p" || scope.ChannelID != "c" || q.MessageID != "m" && q.AfterSequence != 8 {
		return domain.Page[domain.Message]{}, domain.Invalid
	}
	return domain.Page[domain.Message]{Items: []domain.Message{{ID: "m", Scope: scope, Sequence: 9, Route: &domain.MessageRouteReceipt{
		Status: domain.MessageRouteResolved, Detail: "private", WorkInputState: "received",
		DeliveryOutcomes: []domain.RecipientDeliveryOutcome{{Status: domain.DeliveryOutcomeQueued, Reason: "private"}},
	}}}}, nil
}

func (remoteBusinessStub) DecisionReceipts(_ context.Context, scope domain.Scope, _ domain.PageQuery) (domain.Page[domain.Decision], error) {
	return domain.Page[domain.Decision]{Items: []domain.Decision{{ID: "decision", Scope: scope, Version: 1,
		Status: domain.DecisionAnswered, AuthorTurnID: "turn", AnswerMessageID: "answer", MandateID: "private"}}}, nil
}

func (remoteBusinessStub) Projects(context.Context, domain.PageQuery) (domain.Page[domain.Project], error) {
	at := time.Unix(0, 0).UTC()
	return domain.Page[domain.Project]{Items: []domain.Project{{ID: "p", ArchivedAt: &at, ProjectInput: domain.ProjectInput{Name: "项目", RootPath: "private"}}}}, nil
}

func TestRemoteWorkspaceQueries(t *testing.T) {
	handler, err := routeHandler(remoteRoutes(remoteBusinessStub{}))
	if err != nil {
		t.Fatal(err)
	}
	const channel = "/api/v1/projects/p/channels/c"
	for path, want := range map[string]string{
		"/api/v1/projects":                     `"archived_at":"1970-01-01T00:00:00Z"`,
		"/api/v1/bots":                         `"model":"basic"`,
		channel + "/members":                   `"task_id":"area"`,
		channel + "/tasks/t":                   `"startable":true`,
		channel + "/messages?after_sequence=8": `"work_input_state":"received"`,
		channel + "/history?message_id=m":      `"status":"resolved"`,
		"/api/v1/me/pending-decisions?project_id=p&channel_id=c&status=answered": `"answer_message_id":"answer"`,
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, want) || strings.Contains(body, "private") {
			t.Errorf("%s got %d %s, want %s", path, w.Code, body, want)
		}
	}
}

func TestRemoteWorkspaceBoundaries(t *testing.T) {
	handler, err := routeHandler(remoteRoutes(remoteBusinessStub{}))
	if err != nil {
		t.Fatal(err)
	}
	const project = "/api/v1/projects/p"
	const channel = project + "/channels/c"
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/api/v1/me/accounts", 404},
		{"GET", "/api/v1/me/routing", 404},
		{"GET", "/api/v1/me/session-logs", 404},
		{"GET", "/api/v1/bots/b/work-log", 404},
		{"GET", "/api/v1/providers", 404},
		{"GET", "/api/v1/remote", 404},
		{"POST", domain.MemberMCPPath, 404},
		{"POST", project + "/attempts/a/worktree/publication", 404},
		{"PUT", project + "/repositories/r/setup/trust", 404},
		{"GET", project + "/workspace-changes/file?path=readme", 404},
		{"GET", channel + "/history?project_id=other", 400},
		{"GET", channel + "/members?include_left=true", 400},
		{"POST", channel + "/members", 405},
		{"POST", channel + "/messages", 400},
		{"POST", channel + "/tasks/t/executor-switch", 404},
		{"POST", channel + "/tasks/t/work-inputs", 404},
		{"POST", channel + "/tasks/t/restore", 404},
		{"POST", "/api/v1/direct-chats/d/reconcile", 404},
		{"POST", "/api/v1/bots", 405},
		{"DELETE", channel + "/tasks/t", 405},
		{"HEAD", eventsPath, 405},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s got %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}
