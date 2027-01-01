package httpapi

import (
	"context"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

type teamApprovalAPI struct {
	domain.Service
	local  bool
	writes int
}

func (a *teamApprovalAPI) SendDirectMessage(_ context.Context, _ domain.ID, in domain.DirectMessageInput, _ domain.Mutation) (domain.MessageResult, error) {
	a.local = in.LocalInput
	return domain.MessageResult{}, nil
}

func (a *teamApprovalAPI) DecideDirectTeam(_ context.Context, _, _ domain.ID, _ domain.DirectTeamDecision, _ domain.Mutation) (domain.DirectTeamPlan, error) {
	a.writes++
	return domain.DirectTeamPlan{}, nil
}

func TestTeamApprovalRequiresLocalInput(t *testing.T) {
	api := &teamApprovalAPI{}
	server := serverFor(t, api, DefaultAddress)
	base := "/api/v1/direct-chats/chat"
	origin := "http://" + server.Addr
	for _, header := range []http.Header{
		{}, {"Origin": {origin}, "X-Forwarded-Proto": {"https"}}, {"Origin": {origin}, "Forwarded": {"for=127.0.0.1"}},
		{"Origin": {origin}, "Proxy-Authorization": {"unverified"}},
	} {
		header.Set("Idempotency-Key", "test")
		api.local = true
		if res := callHTTP(t, server, "POST", base+"/messages", `{"content":"创建两个 Bot"}`, header); res.Code != 201 || api.local {
			t.Fatalf("不可信来源只能发普通消息，状态 %d，本机 %v", res.Code, api.local)
		}
		if res := callHTTP(t, server, "POST", base+"/team-plans/reply", `{"action":"group","publish_roles":true,"review":"untrusted"}`, header); res.Code != 403 || api.writes != 0 {
			t.Fatalf("不可信来源能建群或公开职责，状态 %d", res.Code)
		}
		if res := callHTTP(t, server, "POST", base+"/team-plans/reply", `{"action":"create"}`, header); res.Code != 403 || api.writes != 0 {
			t.Fatalf("不可信来源能批准方案，状态 %d", res.Code)
		}
	}
	header := http.Header{"Idempotency-Key": {"local"}, "Origin": {origin}}
	if res := callHTTP(t, server, "POST", base+"/messages", `{"content":"创建两个 Bot","local_input":true}`, header); res.Code != 400 {
		t.Fatalf("请求体能伪造本机来源，状态 %d", res.Code)
	}
	if res := callHTTP(t, server, "POST", base+"/messages", `{"content":"创建两个 Bot"}`, header); res.Code != 201 || !api.local {
		t.Fatalf("本机工作台失去授权，状态 %d", res.Code)
	}
	if res := callHTTP(t, server, "POST", base+"/team-plans/reply", `{"action":"create","bots":[]}`, header); res.Code != 400 || api.writes != 0 {
		t.Fatalf("批准时可以覆盖名单，状态 %d", res.Code)
	}
	if res := callHTTP(t, server, "POST", base+"/team-plans/reply", `{"action":"create"}`, header); res.Code != 200 || api.writes != 1 {
		t.Fatalf("无法批准本机方案，状态 %d", res.Code)
	}
}
