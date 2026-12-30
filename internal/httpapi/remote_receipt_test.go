package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

type receiptStub struct {
	domain.Service
	original domain.Mutation
	calls    int
}

func (s *receiptStub) SendMessage(_ context.Context, scope domain.Scope, in domain.MessageInput, m domain.Mutation) (domain.MessageResult, error) {
	s.calls++
	s.original = m
	return domain.MessageResult{Message: domain.Message{ID: "saved", Scope: scope, Content: in.Content}}, nil
}

func (s *receiptStub) ReadReceipt(_ context.Context, q domain.ReceiptQuery, m domain.Mutation) (json.RawMessage, error) {
	if q.Operation != "send_message" || q.ProjectID != "p" || q.ChannelID != "c" || m.Key != s.original.Key {
		return nil, domain.Problem{Code: domain.NotFound, Message: "private"}
	}
	if m.PayloadSHA256 != s.original.PayloadSHA256 {
		return nil, domain.Conflict
	}
	return json.Marshal(domain.MessageResult{Message: domain.Message{ID: "saved", Scope: q.Scope, Content: "你好", Route: &domain.MessageRouteReceipt{Status: domain.MessageRoutePending, Detail: "private"}}, Deliveries: []domain.Delivery{{ID: "d", Error: "private"}}})
}

func TestRemoteReceiptLookupOnly(t *testing.T) {
	s := &receiptStub{}
	h, err := routeHandler(remoteRoutes(s))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Addr: "ct0x.internal", Handler: h}
	const path = "/api/v1/projects/p/channels/c/messages"
	const check = path + "/receipt"
	const body = `{"content":"你好"}`
	for _, tc := range []struct {
		method, path, body, key string
		status                  int
	}{
		{"POST", path, body, "same", 201},
		{"POST", check, `{ "content" : "你好" }`, "same", 200},
		{"POST", check, body, "same", 200},
		{"POST", check, body, "other", 404},
		{"POST", check, `{"content":"其他"}`, "same", 409},
		{"POST", check, `{"content":"请推送"}`, "same", 403},
		{"POST", check, `{"content":"你好","actor":"user"}`, "same", 400},
		{"POST", check, body, "", 400},
		{"POST", check + "?channel_id=c", body, "same", 400},
		{"POST", "/api/v1/me/accounts/receipt", body, "same", 404},
		{"POST", "/api/v1/projects/p/channels/c/attachments/receipt", body, "same", 404},
		{"GET", check, "", "same", 405},
	} {
		w := callHTTP(t, server, tc.method, tc.path, tc.body, http.Header{"Idempotency-Key": {tc.key}})
		got := w.Body.String()
		if w.Code != tc.status || strings.Contains(got, "private") || tc.status == 200 && !strings.Contains(got, `"id":"saved"`) {
			t.Fatalf("%s %s: %d want %d", tc.method, tc.path, w.Code, tc.status)
		}
	}
	if s.calls != 1 {
		t.Fatalf("回执查询重复执行了原写入 %d 次", s.calls)
	}
}

func TestRemoteReceiptDeviceAndMethod(t *testing.T) {
	const path = "/api/v1/conversations/pin"
	body := domain.ConversationPin{DirectChatID: "chat"}
	local := canonicalSHA(struct {
		Path  string                 `json:"path"`
		Query string                 `json:"query"`
		Body  domain.ConversationPin `json:"body"`
	}{path, "", body})
	if mutationSHA("PUT", path, "", "", body) != local {
		t.Fatal("既有本机摘要发生变化")
	}
	first := mutationSHA("PUT", path, "", "phone", body)
	if first == local || first == mutationSHA("POST", path, "", "phone", body) || first == mutationSHA("PUT", path, "", "tablet", body) {
		t.Fatal("摘要未按原方法和受信设备隔离")
	}
}

func TestPersonalBotReceiptIdentity(t *testing.T) {
	for _, tc := range []struct {
		path          string
		before, after any
	}{
		{"/api/v1/bots/example/primary-chat", struct{}{}, remotePrimaryInput{}},
		{directChatsPath + "/branches", domain.BranchInput{BotID: "example", Source: domain.BranchSource{DirectChatID: "c", MessageID: "m"}}, remoteBranchInput{BranchInput: domain.BranchInput{BotID: "example", Source: domain.BranchSource{DirectChatID: "c", MessageID: "m"}}}},
	} {
		if mutationSHA("POST", tc.path, "", "phone", tc.before) != mutationSHA("POST", tc.path, "", "phone", tc.after) {
			t.Fatal("个人主机升级后无法核对旧的 Bot 写入回执")
		}
	}
}
