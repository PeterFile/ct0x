package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type apiStub struct {
	domain.Service
	bus       domain.EventBus
	history   func(domain.Scope, domain.HistoryQuery) (domain.Page[domain.Message], error)
	create    func(domain.ProjectInput, domain.Mutation) (domain.Project, error)
	reconcile func(domain.ReconcileInput) (domain.ReconcileResult, error)
	auth      func(string) (domain.ExecutionIdentity, error)
	tool      func(domain.ExecutionIdentity, domain.MemberCall) (any, error)
}

func (s apiStub) Events() domain.EventBus { return s.bus }
func (s apiStub) History(_ context.Context, scope domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	return s.history(scope, q)
}
func (s apiStub) CreateProject(_ context.Context, in domain.ProjectInput, m domain.Mutation) (domain.Project, error) {
	return s.create(in, m)
}
func (s apiStub) ReconcileAttempt(_ context.Context, _, _ domain.ID, in domain.ReconcileInput, _ domain.Mutation) (domain.ReconcileResult, error) {
	return s.reconcile(in)
}
func (s apiStub) CancelAttempt(_ context.Context, p, a domain.ID, _ domain.Mutation) (domain.Attempt, error) {
	return domain.Attempt{ID: a, ProjectID: p, State: domain.RunCancelRequested}, nil
}
func (s apiStub) ChannelByName(_ context.Context, p domain.ID, name string) (domain.Channel, error) {
	return domain.Channel{ProjectID: p, ChannelInput: domain.ChannelInput{Name: name}}, nil
}
func (s apiStub) AuthenticateMember(_ context.Context, token string) (domain.ExecutionIdentity, error) {
	return s.auth(token)
}
func (apiStub) ListMemberTools(context.Context, domain.ExecutionIdentity) ([]domain.ToolName, error) {
	var names []domain.ToolName
	for _, tool := range memberTools {
		names = append(names, tool.Name)
	}
	return names, nil
}

func (s apiStub) CallMemberTool(_ context.Context, identity domain.ExecutionIdentity, call domain.MemberCall) (any, error) {
	return s.tool(identity, call)
}
func (apiStub) ObserveMCP(context.Context, domain.ExecutionIdentity) {}

func serverFor(t *testing.T, s domain.Service, addr string) *http.Server {
	t.Helper()
	server, err := NewServerWithConfig(Config{Address: addr, DevOrigin: "http://localhost:5173", SQLiteSync: "normal", UserVersion: 100, ExecutionNodeID: "fixture-node"}, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func callHTTP(t *testing.T, server *http.Server, method, target, body string, headers http.Header) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://"+server.Addr+target, strings.NewReader(body))
	r.Header = headers.Clone()
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	if body != "" && r.Header.Get("Content-Type") == "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	server.Handler.ServeHTTP(w, r)
	return w
}

func TestRESTMutationAndReconcileStatus(t *testing.T) {
	var first domain.Mutation
	calls := 0
	stub := apiStub{
		create: func(in domain.ProjectInput, m domain.Mutation) (domain.Project, error) {
			calls++
			if m.Key != "request-1" || len(m.PayloadSHA256) != 64 {
				t.Fatalf("mutation = %+v", m)
			}
			if first.Key == "" {
				first = m
			}
			if first.PayloadSHA256 != m.PayloadSHA256 {
				return domain.Project{}, domain.Conflict
			}
			return domain.Project{ID: "prj", ProjectInput: in}, nil
		},
		reconcile: func(in domain.ReconcileInput) (domain.ReconcileResult, error) {
			if in.Process.PID == 1 {
				return domain.ReconcileResult{}, domain.PreconditionFailed
			}
			return domain.ReconcileResult{}, &domain.Problem{Code: domain.PreconditionRequired, NativeReview: &domain.NativeReconcileReview{Revision: "tree-1", Count: 1, Paths: []string{"note.txt"}}}
		},
	}
	s := serverFor(t, stub, DefaultAddress)
	headers := http.Header{"Idempotency-Key": {"request-1"}}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"name":"项目","description":"用途"}`, 201},
		{`{ "description":"用途", "name":"项目" }`, 201},
		{`{"name":"其他","description":"用途"}`, 409},
		{`{"name":"项目","name":"其他"}`, 400},
		{`{"name":"项目","workspace_id":"forged"}`, 400},
	} {
		w := callHTTP(t, s, "POST", "/api/v1/projects", tc.body, headers)
		if w.Code != tc.status {
			t.Fatalf("%d wanted %d: %s", w.Code, tc.status, w.Body.String())
		}
	}
	if calls != 3 {
		t.Fatalf("project calls = %d", calls)
	}
	cancel := callHTTP(t, s, "POST", "/api/v1/projects/p/attempts/a/cancel", "", nil)
	if cancel.Code != 202 || !strings.Contains(cancel.Body.String(), `"state":"cancel_requested"`) {
		t.Fatalf("cancel: %d %s", cancel.Code, cancel.Body.String())
	}
	retired := callHTTP(t, s, "POST", "/api/v1/projects/p/attempts/a/reconcile", `{"process":{"pid":2},"mode":"secondary_write_hash_confirmed","confirmations":[{"operation_id":"retired"}]}`, nil)
	if retired.Code != http.StatusBadRequest {
		t.Fatalf("旧文件代理确认仍可提交 %d", retired.Code)
	}
	for _, pid := range []int{1, 2} {
		response := callHTTP(t, s, "POST", "/api/v1/projects/p/attempts/a/reconcile", fmt.Sprintf(`{"process":{"pid":%d},"mode":"failed_reconciled"}`, pid), nil)
		status := 412
		if pid == 2 {
			status = 428
		}
		if response.Code != status || pid == 2 && !strings.Contains(response.Body.String(), `"native_review":{"revision":"tree-1"`) {
			t.Fatalf("reconcile: %d %s", response.Code, response.Body.String())
		}
	}
	for _, tc := range []struct {
		method, target string
		headers        http.Header
		status         int
	}{
		{"GET", "/api/v1/projects/p/channels/by-name/messages", nil, 200},
		{"GET", "/api/v1/projects/p/channels/by-name/messages", http.Header{"Origin": {"http://localhost:5173"}}, 200},
		{"GET", "/api/v1/projects/p/channels/by-name/messages", http.Header{"Origin": {"http://remote.invalid"}}, 403},
	} {
		w := callHTTP(t, s, tc.method, tc.target, "", tc.headers)
		if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%s %s: %d %s", tc.method, tc.target, w.Code, w.Body.String())
		}
	}
}

func TestAttachmentAndReportPathBounds(t *testing.T) {
	s := serverFor(t, apiStub{}, DefaultAddress)
	const channel = "/api/v1/projects/p/channels/c"
	id := strings.Repeat("a", 257)
	for _, path := range []string{channel + "/attachments/" + id + "/content", channel + "/tasks/t/reports/" + id} {
		if w := callHTTP(t, s, http.MethodGet, path, "", nil); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: HTTP %d", path, w.Code)
		}
	}
}

func TestRESTWrappedDomainErrors(t *testing.T) {
	const privateDetail = "private SQLite detail"
	const identityMessage = "工作树路径或 Git 登记已变化，记录已保留"
	const confirmMessage = "请先核对当前磁盘上的文件"
	review := &domain.NativeReconcileReview{Revision: "tree-1", Count: 1, Paths: []string{"note.txt"}}
	internal := domain.Problem{Code: domain.Internal, Message: "内部错误"}
	cases := []struct {
		name   string
		err    error
		status int
		want   domain.Problem
	}{
		{
			name:   "value problem",
			err:    domain.Problem{Code: domain.PreconditionFailed, Message: identityMessage},
			status: http.StatusPreconditionFailed,
			want:   domain.Problem{Code: domain.PreconditionFailed, Message: identityMessage},
		},
		{
			name:   "pointer problem with review",
			err:    &domain.Problem{Code: domain.PreconditionRequired, Message: confirmMessage, NativeReview: review},
			status: http.StatusPreconditionRequired,
			want:   domain.Problem{Code: domain.PreconditionRequired, Message: confirmMessage, NativeReview: review},
		},
		{
			name:   "default problem message",
			err:    &domain.Problem{Code: domain.PreconditionRequired, NativeReview: review},
			status: http.StatusPreconditionRequired,
			want:   domain.Problem{Code: domain.PreconditionRequired, Message: "请先核对本轮执行记录", NativeReview: review},
		},
		{
			name:   "code",
			err:    domain.Conflict,
			status: http.StatusConflict,
			want:   domain.Problem{Code: domain.Conflict, Message: "操作与当前状态冲突"},
		},
		{
			name:   "deadline",
			err:    context.DeadlineExceeded,
			status: http.StatusServiceUnavailable,
			want:   domain.Problem{Code: domain.Unavailable, Message: "服务暂时不可用"},
		},
		{
			name:   "internal problem",
			err:    domain.Problem{Code: domain.Internal, Message: privateDetail, NativeReview: review},
			status: http.StatusInternalServerError,
			want:   internal,
		},
		{
			name:   "unknown problem code",
			err:    domain.Problem{Code: "unknown", Message: privateDetail, NativeReview: review},
			status: http.StatusInternalServerError,
			want:   internal,
		},
		{
			name:   "unexpected error",
			err:    errors.New(privateDetail),
			status: http.StatusInternalServerError,
			want:   internal,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := serverFor(t, apiStub{reconcile: func(domain.ReconcileInput) (domain.ReconcileResult, error) {
				return domain.ReconcileResult{}, fmt.Errorf("%s: %w", privateDetail, tc.err)
			}}, DefaultAddress)
			response := callHTTP(t, s, http.MethodPost, "/api/v1/projects/p/attempts/a/reconcile", `{"process":{"pid":2},"mode":"failed_reconciled"}`, nil)
			var body struct {
				Error domain.Problem `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if response.Code != tc.status || !reflect.DeepEqual(body.Error, tc.want) || strings.Contains(response.Body.String(), privateDetail) {
				t.Fatalf("response = %d %s, want %d %+v", response.Code, response.Body.String(), tc.status, tc.want)
			}
		})
	}
}

type busStub struct {
	subscribe func(domain.Scope, string) <-chan domain.Event
}

func (b busStub) Publish(domain.Event) { panic("read transport published an event") }
func (b busStub) Subscribe(_ context.Context, scope domain.Scope, after string) (<-chan domain.Event, error) {
	return b.subscribe(scope, after), nil
}

func TestBoundedSSEPaginationCursorNotAckAndChineseErrors(t *testing.T) {
	var historyCalls int
	var gotFuzzy bool
	baseScope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	observed := make(chan string, 4)
	stub := apiStub{
		history: func(scope domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
			historyCalls++
			gotFuzzy = q.Fuzzy
			if scope != baseScope || q.Limit != 2 || q.Before != "previous" || q.Text != "关键词" {
				t.Fatalf("bounded query: %+v %+v", scope, q)
			}
			return domain.Page[domain.Message]{Items: []domain.Message{}, NextCursor: "next"}, nil
		},
		bus: busStub{subscribe: func(scope domain.Scope, after string) <-chan domain.Event {
			observed <- string(scope.ProjectID) + "/" + string(scope.ChannelID) + ":" + after
			size := 300
			if strings.HasPrefix(after, "expired") {
				size = 1
			}
			ch := make(chan domain.Event, size)
			for i := 1; i <= size; i++ {
				event := domain.Event{ID: fmt.Sprint(i), Type: domain.EventMessage, Scope: scope}
				if strings.HasPrefix(after, "expired") {
					event.Type = domain.EventReset
					event.ID = "new-cursor"
					if after == "expired-empty" {
						event.ID = ""
					}
				}
				ch <- event
			}
			close(ch)
			return ch
		}},
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := serverFor(t, stub, listener.Addr().String())
	go s.Serve(listener)
	t.Cleanup(func() { _ = s.Close() })
	path := "/api/v1/projects/p/channels/c/history"
	for _, q := range []string{"limit=201", "limit=1&limit=2", "limit=0", "after_sequence=-1", "thread_id=t", "unbounded=true", "fuzzy=maybe"} {
		w := callHTTP(t, s, "GET", path+"?"+q, "", nil)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "请求参数有误") {
			t.Fatalf("invalid %s: %d %s", q, w.Code, w.Body.String())
		}
	}
	w := callHTTP(t, s, "GET", path+"?limit=2&before=previous&q=%E5%85%B3%E9%94%AE%E8%AF%8D", "", nil)
	if historyCalls != 1 || w.Code != 200 || gotFuzzy || !strings.Contains(w.Body.String(), `"next_cursor":"next"`) {
		t.Fatalf("history: %d %s (calls=%d)", w.Code, w.Body.String(), historyCalls)
	}
	for _, tc := range []struct {
		param string
		want  bool
	}{
		{"1", true},
		{"true", true},
		{"0", false},
		{"false", false},
		{"", false},
	} {
		gotFuzzy = !tc.want
		w := callHTTP(t, s, "GET", path+"?limit=2&before=previous&q=%E5%85%B3%E9%94%AE%E8%AF%8D&fuzzy="+tc.param, "", nil)
		if w.Code != 200 || gotFuzzy != tc.want {
			t.Fatalf("history fuzzy=%q: %d got=%v want=%v %s", tc.param, w.Code, gotFuzzy, tc.want, w.Body.String())
		}
	}
	client := &http.Client{Timeout: 3 * time.Second}
	for _, tc := range []struct {
		after, last, want string
		events            int
	}{
		{"initial", "resume-12", "resume-12", 256},
		{"expired", "", "expired", 1},
		{"expired-empty", "", "expired-empty", 1},
	} {
		r, err := http.NewRequest("GET", "http://"+s.Addr+eventsPath+"?project_id=p&channel_id=c&after="+tc.after, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.last != "" {
			r.Header.Set("Last-Event-ID", tc.last)
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("stream: %d %s %v", res.StatusCode, res.Header, err)
		}
		if got := <-observed; got != "p/c:"+tc.want {
			t.Fatalf("subscription = %s", got)
		}
		text := string(body)
		if strings.Count(text, "\nevent: ") != tc.events {
			t.Fatalf("expected %d frames", tc.events)
		}
		if tc.after == "expired" && !strings.Contains(text, "id: new-cursor\nevent: reset\n") {
			t.Fatalf("reset frame: %s", text)
		}
		if tc.after == "expired-empty" && !strings.Contains(text, "id: \nevent: reset\n") {
			t.Fatalf("reset did not clear EventSource cursor: %s", text)
		}
		if tc.last != "" && !strings.Contains(text, "id: 256\nevent: message\n") {
			t.Fatal("missing final bounded message")
		}
	}
}

func TestMemberMCPLoopbackBoundary(t *testing.T) {
	server := serverFor(t, nil, DefaultAddress)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	foreign := callHTTP(t, server, "POST", domain.MemberMCPPath, body, http.Header{"Origin": {"http://localhost:5173"}})
	if foreign.Code != http.StatusForbidden || foreign.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("development origin reached member authentication: %d %s", foreign.Code, foreign.Body.String())
	}
	for _, path := range []string{"/api/v1/%6dember-tools/mcp", domain.MemberMCPPath + "?", domain.MemberMCPPath + "?member_id=other"} {
		res := callHTTP(t, server, "POST", path, body, nil)
		if res.Code != http.StatusBadRequest || res.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("non-canonical member endpoint reached authentication: %d", res.Code)
		}
	}
	local := callHTTP(t, server, "POST", domain.MemberMCPPath, body, http.Header{"Origin": {"http://" + server.Addr}})
	if local.Code != http.StatusUnauthorized || local.Header().Get("WWW-Authenticate") != `Bearer realm="aw_member"` {
		t.Fatalf("same-origin request did not reach member authentication: %d %s", local.Code, local.Body.String())
	}
}

func TestMCPToolIdentityForgingRejected(t *testing.T) {
	identity := domain.ExecutionIdentity{Scope: domain.Scope{ProjectID: "bound-project", ChannelID: "bound-channel"}, MemberID: "bound-member", SessionID: "bound-session", Generation: 9}
	var calls int
	stub := apiStub{
		auth: func(token string) (domain.ExecutionIdentity, error) {
			if token != "private" {
				return domain.ExecutionIdentity{}, domain.Unauthorized
			}
			return identity, nil
		},
		tool: func(got domain.ExecutionIdentity, call domain.MemberCall) (any, error) {
			calls++
			if !reflect.DeepEqual(got, identity) || len(call.PayloadSHA256) != 64 {
				t.Fatalf("call identity = %+v, call = %+v", got, call)
			}
			if call.Name == domain.ToolSendMessage {
				in, ok := call.Input.(domain.ToolSendMessageInput)
				if !ok || in.Content != "已修复" || in.IdempotencyKey != "message-1" {
					t.Fatalf("typed message = %#v", call.Input)
				}
				return domain.Message{ID: "message"}, nil
			}
			in, ok := call.Input.(domain.ToolCreateTaskInput)
			if call.Name != domain.ToolCreateTask || !ok || in.Title != "题目" || in.IdempotencyKey != "write-1" {
				t.Fatalf("typed args = %#v", call.Input)
			}
			return domain.Task{ID: "result"}, nil
		},
	}
	s := serverFor(t, stub, DefaultAddress)
	headers := http.Header{"Accept": {"application/json, text/event-stream"}, "Authorization": {"Bearer private"}, "Mcp-Protocol-Version": {"2025-06-18"}}
	post := func(body string) *httptest.ResponseRecorder {
		return callHTTP(t, s, "POST", domain.MemberMCPPath, body, headers)
	}
	initialize := post(`{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"测试","version":"1"},"capabilities":{}}}`)
	if initialize.Code != 200 || !strings.Contains(initialize.Body.String(), `"name":"aw_member"`) {
		t.Fatalf("initialize: %d %s", initialize.Code, initialize.Body.String())
	}
	notification := post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if notification.Code != 202 || notification.Body.Len() != 0 {
		t.Fatalf("notification: %d %s", notification.Code, notification.Body.String())
	}
	list := post(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	t.Logf("成员工具目录响应 %d 字节", list.Body.Len())
	var definitions struct {
		Result struct {
			Tools []map[string]json.RawMessage
		}
	}
	if err := json.Unmarshal(list.Body.Bytes(), &definitions); err != nil || list.Code != 200 || len(definitions.Result.Tools) != len(memberTools)+1 {
		t.Fatalf("tools/list: %d %s (%v)", list.Code, list.Body.String(), err)
	}
	schemas := map[string]toolSchema{string(guideTool.Name): guideTool.Schema}
	for _, def := range memberTools {
		schemas[string(def.Name)] = def.Schema
	}
	names := make(map[string]bool)
	for _, tool := range definitions.Result.Tools {
		var name string
		if json.Unmarshal(tool["name"], &name) != nil || name == "" || names[name] {
			t.Fatalf("工具名缺失或重复 %q", name)
		}
		names[name] = true
		checkCatalogSchema(t, name, tool["inputSchema"], schemas[name])
		if name == "read_tool_guide" {
			if len(tool) != 3 || string(tool["annotations"]) != `{"readOnlyHint":true}` {
				t.Fatal("读取说明入口只能附加只读标记")
			}
		} else if len(tool) != 2 {
			t.Fatalf("%s 的目录声明应只包含 name 和 inputSchema", name)
		}
		if name == "submit_result" || name == "publish_artifact" || name == "read_artifact" {
			t.Fatal("removed tool still advertised")
		}
	}
	if !names["read_tool_guide"] || !names[string(domain.ToolReadAttachment)] || names["read_workspace_file"] || names["write_workspace_file"] || names["list_workspace_directory"] {
		t.Fatalf("附件工具缺失或仍暴露工作区文件工具 %v", names)
	}
	t.Logf("成员工具目录包含 %d 个不同的工具，已提供 read_attachment", len(names))
	parameters := `"idempotency_key":"write-1","title":"题目"`
	call := func(tool, args string) *httptest.ResponseRecorder {
		return post(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":%q,"arguments":{%s}}}`, tool, args))
	}
	for _, field := range []string{"member_id", "caller_id", "actor_id", "project_id", "channel_id", "thread_id", "session_id", "turn_id", "attempt_id", "generation", "grants", "grant_ids", "claim_token"} {
		w := call("create_task", parameters+fmt.Sprintf(",%q:\"forged\"", field))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"code":-32602`) {
			t.Fatalf("%s: %d %s", field, w.Code, w.Body.String())
		}
	}
	for _, bad := range []struct{ tool, args string }{
		{"read_tool_guide", ``},
		{"read_tool_guide", `"name":null`},
		{"read_tool_guide", `"name":"../read_history"`},
		{"read_tool_guide", `"name":"read_history.txt"`},
		{"read_tool_guide", `"name":"unknown"`},
		{"read_tool_guide", `"name":"read_tool_guide"`},
		{"read_tool_guide", `"Name":"read_history"`},
		{"read_tool_guide", `"name":"read_history","name":"create_task"`},
		{"read_tool_guide", `"name":"read_history","member_id":"forged"`},
		{"delegate_work", `"idempotency_key":"write-1","task_id":"t","delegate_member_id":"m","question":"问题","artifacts":[{"artifact_id":"a","version_id":"v","grants":["g"]}]`},
		{"list_members", `"limit":0`},
		{"list_members", `"limit":201`},
		{"list_members", `"limit":1,"limit":2`},
		{"list_members", `"limit":null`},
		{"list_members", `"Limit":1`},
		{"list_workspace_directory", `"read_grant_id":"grant","project_id":"forged"`},
		{"list_workspace_directory", `"path":"."`},
		{"read_artifact", `"artifact_id":"a","version_id":"v"`},
		{"publish_artifact", `"idempotency_key":"v1","name":"data","content":"x"`},
		{"read_attachment", `"attachment_id":"file","read_grant_id":"grant","path":"data"`},
		{"read_attachment", `"attachment_id":"file","report_id":"report"`},
		{"record_project_experience", `"idempotency_key":"remember","original_message_id":"message","problem":"格式","decision":"保留","component":"csv","applicable_version":"v1","attachment_id":"file"`},
		{"read_workspace_file", `"read_grant_id":"grant","path":"data"`},
		{"write_workspace_file", `"idempotency_key":"write-1","write_grant_id":"grant","path":"data","content":"x"`},
		{"create_task", parameters + `,"requirement":"自拟要求"`},
		{"create_task", parameters + `,"description":"子任务说明"`},
		{"create_task", parameters + `,"workspace_need":"workspace_write"`},
		{"create_task", parameters + `,"acceptance":"标准"`},
		{"create_task", parameters + `,"acceptance_quote":"标准"`},
		{"create_task", parameters + `,"acceptance_message_id":"message"`},
		{"submit_result", `"idempotency_key":"submit-1","summary":"已修复"`},
		{"unknown", ``},
	} {
		w := call(bad.tool, bad.args)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"code":-32602`) {
			t.Fatalf("%s %s: %d %s", bad.tool, bad.args, w.Code, w.Body.String())
		}
	}
	ok := call("create_task", parameters)
	if calls != 1 || ok.Code != 200 || !strings.Contains(ok.Body.String(), `"isError":false`) {
		t.Fatalf("tool calls=%d: %d %s", calls, ok.Code, ok.Body.String())
	}
	message := `"idempotency_key":"message-1","content":"已修复"`
	for _, field := range []string{"attempt_id", "member_id", "owner_id", "project_id", "channel_id", "write_grant_id", "turn_id", "task_id"} {
		w := call("send_message", message+fmt.Sprintf(",%q:\"forged\"", field))
		if calls != 1 || w.Code != 200 || !strings.Contains(w.Body.String(), `"code":-32602`) {
			t.Fatalf("send_message with %s: %d %s", field, w.Code, w.Body.String())
		}
	}
	if w := call("send_message", message); calls != 2 || w.Code != 200 || !strings.Contains(w.Body.String(), `"isError":false`) {
		t.Fatalf("bound message calls=%d: %d %s", calls, w.Code, w.Body.String())
	}
	headers.Set("Authorization", "Bearer forged")
	if w := post(`{"jsonrpc":"2.0","id":3,"method":"ping"}`); w.Code != 401 || w.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("auth: %d %s", w.Code, w.Body.String())
	}
}

func TestOversizeToolPayloadDoesNotReportDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		delivered  bool
	}{
		{"within limit", "样本", true},
		{"escaped payload above limit", strings.Repeat("<", domain.MaxMCPToolPayloadBytes/6+1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			observed := 0
			writeToolResult(w, json.RawMessage("1"), tc.body, nil, func() { observed++ })
			var reply struct {
				Result json.RawMessage
				Error  *struct{ Code int }
			}
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != http.StatusOK {
				t.Fatalf("HTTP %d %v", w.Code, err)
			}
			if tc.delivered {
				if observed != 1 || len(reply.Result) == 0 || reply.Error != nil {
					t.Fatal("工具响应未送达")
				}
			} else if observed != 0 || len(reply.Result) != 0 || reply.Error == nil || reply.Error.Code != -32603 {
				t.Fatal("超限响应不应有成功回执或正文")
			}
		})
	}
}
