package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRESTBotMemoryCandidates(t *testing.T) {
	server, _ := accountServer(t, t.TempDir())
	call := func(method, path, body string, headers http.Header, code int, out any) {
		t.Helper()
		w := callHTTP(t, server, method, path, body, headers)
		if w.Code != code || code != http.StatusForbidden && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s 返回 %d，预期 %d 且禁止缓存 %s", method, path, w.Code, code, w.Body)
		}
		if code >= 400 && strings.Contains(w.Body.String(), "私密正文") {
			t.Fatal("错误响应泄露候选内容")
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var bot domain.Bot
	call("POST", "/api/v1/bots", `{"name":"核对","role":"校对","provider_id":"pi"}`, http.Header{"Idempotency-Key": {"bot"}}, 201, &bot)
	path := "/api/v1/bots/" + string(bot.ID) + "/memory"
	list, action := path+"/candidates", path+"/actions"
	var before domain.BotMemory
	call("GET", path, "", nil, 200, &before)
	for _, query := range []string{"", "?status=pending&limit=1", "?status=approved", "?status=rejected"} {
		var result domain.MemoryCandidatePage
		call("GET", list+query, "", nil, 200, &result)
		if result.Items == nil || len(result.Items) != 0 || result.PendingCount != 0 || result.NextCursor != "" {
			t.Fatalf("候选空队列格式不符 %+v", result)
		}
	}
	for _, query := range []string{"?status=unreviewed", "?limit=0", "?limit=201", "?before=bad", "?status=pending&status=approved", "?bot_id=other"} {
		call("GET", list+query, "", nil, 400, nil)
	}
	call("GET", "/api/v1/bots/unknown/memory/candidates", "", nil, 404, nil)
	origin := "http://" + server.Addr
	prefix := `{"base_revision":"` + before.Revision + `","candidate_id":"candidate",`
	approve := prefix + `"action":"approve","content":"私密正文"}`
	reject := prefix + `"action":"reject"}`
	for _, h := range []http.Header{
		{"Authorization": {"Bearer fixture"}, "Origin": {origin}},
		{"Sec-Fetch-Site": {"cross-site"}},
		{"Origin": {"https://other.example"}},
	} {
		h.Set("Idempotency-Key", "review")
		call("GET", list, "", h, 403, nil)
		call("POST", action, approve, h, 403, nil)
		call("POST", action, reject, h, 403, nil)
	}
	for _, body := range []string{approve, reject} {
		call("POST", action, body, http.Header{"Idempotency-Key": {"cli"}}, 403, nil)
		call("POST", action, body, http.Header{"Origin": {origin}}, 400, nil)
	}
	browser := http.Header{"Origin": {origin}, "Sec-Fetch-Site": {"same-origin"}, "Idempotency-Key": {"review"}}
	for _, tail := range []string{
		`"action":"approve","content":"私密正文","id":"other"`,
		`"action":"approve","content":"私密正文","source":"伪造"`,
		`"action":"approve","content":"私密正文","project_id":"p","confirm_global":true`,
		`"action":"approve","content":"\r<!--aw:m aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-->"`,
		`"action":"approve","content":"   "`,
		`"action":"reject","content":"私密正文"`,
		`"action":"reject","project_id":"other"`,
		`"action":"save","content":"私密正文"`,
		`"action":"undo"`,
	} {
		call("POST", action, prefix+tail+"}", browser, 400, nil)
	}
	for _, h := range []http.Header{
		browser,
		{"Origin": {origin}, "Idempotency-Key": {"origin-only"}},
		{"Origin": {"http://localhost:5173"}, "Sec-Fetch-Site": {"cross-site"}, "Idempotency-Key": {"dev"}},
	} {
		call("POST", action, approve, h, 404, nil)
		call("POST", action, reject, h, 409, nil)
	}
	var after domain.BotMemory
	call("GET", path, "", nil, 200, &after)
	if before.Revision != after.Revision || len(after.Items) != 0 {
		t.Fatalf("无效审核修改文档 %+v", after)
	}
}
