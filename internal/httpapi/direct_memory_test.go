package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectMemoryLocalWorkbenchOnly(t *testing.T) {
	s, closeServer := accountServer(t, t.TempDir())
	defer closeServer()
	call := memoryRequest(t, s)
	var bot domain.Bot
	call("POST", "/api/v1/bots", `{"name":"私聊审核","role":"校对","provider_id":"pi"}`, "bot", 201, &bot)
	var chat domain.DirectChat
	call("POST", "/api/v1/direct-chats", `{"bot_id":"`+string(bot.ID)+`"}`, "chat", 201, &chat)
	root := "/api/v1/direct-chats/" + string(chat.ID) + "/memory/"
	origin := "http://" + s.Addr
	const secret = "记住并保密：每周三发周报"
	body := `{"content":"` + secret + `"}`
	post := func(path, body string, headers http.Header, want int, result any) {
		t.Helper()
		headers.Set("Idempotency-Key", "request")
		w := callHTTP(t, s, http.MethodPost, root+path, body, headers)
		if w.Code != want || w.Code == 200 && w.Header().Get("Cache-Control") != "no-store" || want != 200 && strings.Contains(w.Body.String(), "周报") {
			t.Fatalf("路径 %s，应为 %d，得到 %d", path, want, w.Code)
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	var preview domain.DirectMemoryPreview
	post("preview", body, http.Header{"Origin": {origin}}, http.StatusOK, &preview)
	if preview.Action != "add" || !preview.Private || preview.BotID != bot.ID {
		t.Fatal("预览未绑定当前 Bot 或隐私设置")
	}
	action, _ := json.Marshal(domain.DirectMemoryConfirmation{Content: secret, BaseRevision: preview.BaseRevision, PreviewID: preview.PreviewID})
	for _, h := range []http.Header{{}, {"Origin": {"https://other.example"}}, {"Origin": {origin}, "Authorization": {"Bearer fixture"}},
		{"Origin": {origin}, "X-Forwarded-Host": {"other.example"}}} {
		post("preview", body, h, http.StatusForbidden, nil)
		post("actions", string(action), h, http.StatusForbidden, nil)
	}
	var receipt domain.DirectMemoryReceipt
	post("actions", string(action), http.Header{"Origin": {origin}}, http.StatusOK, &receipt)
	if receipt.ChatID != chat.ID || receipt.Revision == preview.BaseRevision || receipt.PreviewID != preview.PreviewID {
		t.Fatal("回执与当前私聊或操作不符")
	}
}
