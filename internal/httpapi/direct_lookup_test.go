package httpapi

import (
	"context"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

type lookupAPI struct {
	teamApprovalAPI
	chat, reply domain.ID
}

func (a *lookupAPI) DirectLookup(_ context.Context, chat, reply domain.ID) (domain.DirectLookup, error) {
	a.chat, a.reply = chat, reply
	return domain.DirectLookup{ChatID: chat, MessageID: reply}, nil
}

func TestDirectLookupBoundaries(t *testing.T) {
	api := &lookupAPI{}
	server := serverFor(t, api, DefaultAddress)
	base := "/api/v1/direct-chats/own"
	result := base + "/bot-lookups/reply"
	origin := "http://" + server.Addr
	for _, h := range []http.Header{
		{"Origin": {origin}, "X-Forwarded-Host": {"example.invalid"}},
		{"Origin": {origin}, "Forwarded": {"for=127.0.0.1"}},
	} {
		h.Set("Idempotency-Key", "only")
		api.local = true
		if res := callHTTP(t, server, "POST", base+"/messages", `{"content":"我能找到小圆吗"}`, h); res.Code != 201 || api.local {
			t.Fatal("转发请求伪造了本机直接输入", res.Code)
		}
		if res := callHTTP(t, server, "GET", result, "", h); res.Code != 403 || api.chat != "" {
			t.Fatal("转发者读取了查询卡", res.Code)
		}
	}
	h := http.Header{"Idempotency-Key": {"real"}, "Origin": {origin}}
	if res := callHTTP(t, server, "POST", base+"/messages", `{"content":"我能找到小圆吗","local_input":true}`, h); res.Code != 400 {
		t.Fatal("请求体伪造本机来源", res.Code)
	}
	if res := callHTTP(t, server, "POST", base+"/messages", `{"content":"我能找到小圆吗"}`, h); res.Code != 201 || !api.local {
		t.Fatal("本人输入来源未保留", res.Code)
	}
	if res := callHTTP(t, server, "GET", result, "", nil); res.Code != 200 || api.chat != "own" || api.reply != "reply" {
		t.Fatal("未按私聊与平台消息核对资料", res.Code)
	}
}
