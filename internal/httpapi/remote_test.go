package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRemoteSettings(t *testing.T) {
	const dev = "http://localhost:5173"
	const origin = "http://" + DefaultAddress
	calls := 0
	server, err := NewServerWithConfig(Config{Address: DefaultAddress, DevOrigin: dev, Remote: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != remotePath {
			t.Fatal(r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	})}, apiStub{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method string
		origin string
		change func(*http.Request)
		want   int
	}{
		{"GET", "", nil, 204},
		{"GET", origin, nil, 204},
		{"POST", origin, nil, 204},
		{"POST", "", nil, 403},
		{"POST", dev, nil, 403},
		{"GET", dev, nil, 403},
		{"GET", "", func(r *http.Request) { r.Header.Set("Referer", dev+"/") }, 403},
		{"GET", "", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		{"GET", "", func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "navigate") }, 403},
		{"GET", "", func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "iframe") }, 403},
		{"GET", "", func(r *http.Request) { r.Header.Del("X-CT0X-Settings") }, 403},
		{"GET", "", func(r *http.Request) { r.Header.Set("Authorization", "test") }, 403},
		{"GET", "", func(r *http.Request) { r.RemoteAddr = "192.0.2.1:1234" }, 403},
		{"POST", origin, func(r *http.Request) { r.Header.Add("X-CT0X-Settings", "1") }, 403},
		{"POST", origin, func(r *http.Request) { r.Header.Set("Forwarded", "for=localhost") }, 403},
		{"POST", origin, func(r *http.Request) { r.Header.Set("X-Forwarded-Host", DefaultAddress) }, 403},
		{"POST", origin, func(r *http.Request) { r.Header.Set("Proxy-Authorization", "test") }, 403},
		{"POST", origin, func(r *http.Request) { r.Host = "ct0x.internal" }, 403},
		{"PUT", origin, nil, 405},
	} {
		r := httptest.NewRequest(tc.method, origin+remotePath, nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("X-CT0X-Settings", "1")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Referer", origin+"/")
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.change != nil {
			tc.change(r)
		}
		w := httptest.NewRecorder()
		server.Handler.ServeHTTP(w, r)
		if w.Code != tc.want || tc.want == 204 && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("method=%s origin=%q headers=%v got %d want %d", tc.method, tc.origin, r.Header, w.Code, tc.want)
		}
	}
	if calls != 3 {
		t.Fatalf("management requests reached manager %d times", calls)
	}
}

func (remoteReader) Workspace(context.Context) (domain.Workspace, error) {
	return domain.Workspace{}, nil
}

func TestRemoteIdentity(t *testing.T) {
	handler, err := NewRemoteHandler(remoteReader{})
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"ct0x.internal", DefaultAddress} {
		for _, spoof := range []bool{false, true} {
			r := httptest.NewRequest("GET", "/api/v1/conversations", nil)
			r.Host = host
			r.RemoteAddr = "127.0.0.1:1234"
			if spoof {
				r.Header.Set("Origin", "http://"+DefaultAddress)
				r.Header.Set("X-Forwarded-Host", DefaultAddress)
				r.Header.Set("Sec-Fetch-Site", "same-origin")
				r.Header.Set("X-Device-ID", "test")
				r.Header.Set("X-CT0X-Settings", "1")
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("unpaired host=%s spoof=%v got %d", host, spoof, w.Code)
			}
		}
	}
}

type remoteReader struct{ domain.Service }

func (remoteReader) Projects(ctx context.Context, page domain.PageQuery) (domain.Page[domain.Project], error) {
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > restRequestTimeout || page.Limit != 2 || page.Before != "first" {
		return domain.Page[domain.Project]{}, domain.Invalid
	}
	return domain.Page[domain.Project]{Items: []domain.Project{{ID: "p", ProjectInput: domain.ProjectInput{Name: "项目", RootPath: "private"}}}, NextCursor: "next"}, nil
}

func (remoteReader) Conversations(context.Context) (domain.Conversations, error) {
	return domain.Conversations{Items: []domain.Conversation{
		{Channel: &domain.Channel{ID: "c", ProjectID: "p", ChannelInput: domain.ChannelInput{Name: "频道", Description: "private"}}, Pinned: true},
		{DirectChatID: "branch"},
	}, Bots: []domain.BotConversation{{Role: "private", ProviderID: "private", Model: "private", LastMessage: "private"}}}, nil
}

func (remoteReader) DirectChats(context.Context, domain.PageQuery) (domain.Page[domain.DirectChat], error) {
	return domain.Page[domain.DirectChat]{Items: []domain.DirectChat{{
		ID: "branch", DirectChatInput: domain.DirectChatInput{Title: "分支", BotID: "b"}, BotName: "小禾", ReadOnly: true,
		Branch: &domain.ChatBranch{SourceTitle: "来源", AnchorMessageID: "m", Model: &domain.BotModel{ProviderID: "private"}, Worktree: &domain.BranchWorktree{RepositoryName: "private"}},
	}, {
		ID: "delivery", DirectChatInput: domain.DirectChatInput{Title: "交接", BotID: "peer"}, BotName: "小圆", Handoff: true,
	}}}, nil
}

func (remoteReader) DirectActivity(_ context.Context, id domain.ID) (domain.DirectActivity, error) {
	if id != "branch" {
		return domain.DirectActivity{}, domain.Problem{Code: domain.NotFound, Message: "private", NativeReview: &domain.NativeReconcileReview{}}
	}
	return domain.DirectActivity{State: domain.RunRunning, Text: "正在工作", Reason: "private", Handoffs: []domain.HandoffPreview{{Content: "private"}}}, nil
}

func (remoteReader) History(_ context.Context, scope domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	if q.SubareaID == nil || *q.SubareaID != "s" {
		return domain.Page[domain.Message]{}, domain.Invalid
	}
	return domain.Page[domain.Message]{Items: []domain.Message{{ID: "m", Scope: scope, Content: "收到", SourceKind: domain.SourceUser, SenderID: "user", Sequence: 3, Route: &domain.MessageRouteReceipt{Detail: "private"}}}}, nil
}

func (remoteReader) DirectHistory(_ context.Context, id domain.ID, _ domain.HistoryQuery) (domain.Page[domain.Message], error) {
	return domain.Page[domain.Message]{Items: []domain.Message{{ID: "d", DirectChatID: id, InheritedAuthor: "小禾", Sequence: 1, Content: "你好", SourceKind: domain.SourceMember, SenderID: "b", References: []domain.MessageReference{{Path: "private"}}}}}, nil
}

func (remoteReader) AgentRuns(_ context.Context, scope domain.Scope, _ domain.ID, _ domain.PageQuery) (domain.Page[domain.AgentRun], error) {
	if scope.ProjectID != "p" || scope.ChannelID != "c" {
		return domain.Page[domain.AgentRun]{}, domain.Forbidden
	}
	return domain.Page[domain.AgentRun]{Items: []domain.AgentRun{{Turn: domain.Turn{ID: "run", State: domain.RunRunning, Reason: "private"}, MemberName: "小禾", WorkspaceAccess: "private"}}}, nil
}

func TestRemoteReads(t *testing.T) {
	handler, err := routeHandler(remoteReadRoutes(remoteReader{}))
	if err != nil {
		t.Fatal(err)
	}
	for route, want := range map[string]string{
		"/projects?before=first&limit=2":               `{"items":[{"id":"p","name":"项目"}],"next_cursor":"next"}`,
		"/conversations":                               `{"items":[{"channel":{"id":"c","project_id":"p","name":"频道"},"pinned":true},{"direct_chat_id":"branch","pinned":false}]}`,
		"/direct-chats":                                `{"items":[{"id":"branch","bot_id":"b","title":"分支","bot_name":"小禾","read_only":true,"branch":{"source_title":"来源","anchor_message_id":"m"}},{"id":"delivery","bot_id":"peer","title":"交接","bot_name":"小圆","read_only":true,"handoff":true}],"next_cursor":""}`,
		"/direct-chats/branch/activity":                `{"state":"running","text":"正在工作"}`,
		"/projects/p/channels/c/messages?subarea_id=s": `{"items":[{"id":"m","project_id":"p","channel_id":"c","content":"收到","sender_id":"user","source_kind":"local_user_chat","sequence":3,"created_at":"0001-01-01T00:00:00Z"}],"next_cursor":""}`,
		"/direct-chats/branch/messages":                `{"items":[{"id":"d","direct_chat_id":"branch","inherited_author":"小禾","sender_id":"b","content":"你好","source_kind":"member","sequence":1,"created_at":"0001-01-01T00:00:00Z"}],"next_cursor":""}`,
		"/me/agent-runs?project_id=p&channel_id=c":     `{"items":[{"id":"run","state":"running","member_name":"小禾"}],"next_cursor":""}`,
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1"+route, nil))
		var expected, got any
		if w.Code != 200 || json.Unmarshal([]byte(want), &expected) != nil || json.Unmarshal(w.Body.Bytes(), &got) != nil || !reflect.DeepEqual(expected, got) {
			t.Errorf("GET %s: %d %s, want %s", route, w.Code, w.Body.String(), want)
		}
	}
}

func TestRemoteAllowlist(t *testing.T) {
	handler, err := routeHandler(remoteReadRoutes(remoteReader{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"POST", domain.MemberMCPPath, 404},
		{"GET", "/healthz", 404},
		{"GET", eventsPath, 404},
		{"GET", remotePath, 404},
		{"POST", remotePath, 404},
		{"GET", "/api/v1/me/accounts", 404},
		{"GET", "/api/v1/me/agent-runs/run", 404},
		{"GET", "/api/v1/me/agent-runs", 400},
		{"GET", "/api/v1/me/agent-runs?project_id=p", 400},
		{"GET", "/api/v1/me/agent-runs?project_id=p&channel_id=c&member_id=x", 400},
		{"GET", "/api/v1/projects/p/channels/c/messages?project_id=other", 400},
		{"GET", "/api/v1/projects/p/channels/c/attachments/a/content", 404},
		{"GET", "/api/v1/direct-chats/unknown/activity", 404},
		{"GET", "/api/v1/direct-chats/branch/decisions", 404},
		{"POST", "/api/v1/direct-chats/branch/messages", 405},
		{"PUT", "/api/v1/conversations/pin", 404},
		{"HEAD", "/api/v1/conversations", 405},
		{"POST", "/api/v1/projects/p/channels/c/messages", 405},
		{"GET", "/api/v1/terminals", 404},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Host = DefaultAddress
		r.Header.Set("Origin", "http://"+DefaultAddress)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "native_review") {
			t.Errorf("%s %s got %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
