package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRESTBotMemory(t *testing.T) {
	dir := t.TempDir()
	server, closeServer := accountServer(t, dir)
	call := func(method, path, body, key string, code int, out any) {
		t.Helper()
		headers := make(http.Header)
		if key != "" {
			headers.Set("Idempotency-Key", key)
		}
		w := callHTTP(t, server, method, path, body, headers)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s = %d, 需要 %d 和 no-store: %s", method, path, w.Code, code, w.Body)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var bot domain.Bot
	call("POST", "/api/v1/bots", `{"name":"星星","role":"编辑","provider_id":"pi"}`, "bot", 201, &bot)
	root := "/api/v1/bots/" + string(bot.ID)
	path := root + "/memory"
	action := path + "/actions"
	var before, saved, replayed, disk domain.BotMemory
	call("GET", path, "", "", 200, &before)
	if before.BotID != bot.ID || before.Revision == "" || before.Items == nil || len(before.Items) != 0 {
		t.Fatalf("空列表格式错误 %+v", before)
	}
	body := `{"base_revision":"` + before.Revision + `","action":"save","content":"每周五发送纸质周报"}`
	call("POST", action, body, "", 400, nil)
	call("POST", action, `{"action":"save","content":"无基线"}`, "no-base", 428, nil)
	call("POST", action, body, "save", 200, &saved)
	if saved.Revision == before.Revision || !saved.CanUndo || len(saved.Items) != 1 || saved.Items[0].ID == "" || saved.Items[0].SourceRevision != saved.Revision || saved.Items[0].UpdatedAt.IsZero() || saved.Items[0].Origin != "editor" {
		t.Fatalf("保存回执有误 %+v", saved)
	}
	var doc domain.BotDocument
	call("GET", root+"/documents/memory", "", "", 200, &doc)
	if doc.Content != "每周五发送纸质周报" || doc.Revision != saved.Revision {
		t.Fatalf("普通记忆与原文件不符 %+v", doc)
	}
	for _, h := range []http.Header{{"Authorization": {"Bearer fixture"}}, {"Sec-Fetch-Site": {"cross-site"}}, {"Origin": {"https://other.example"}}} {
		for _, req := range []struct{ method, path, body string }{{"GET", path, ""}, {"POST", action, body}} {
			h.Set("Idempotency-Key", "save")
			w := callHTTP(t, server, req.method, req.path, req.body, h)
			if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "纸质周报") {
				t.Fatalf("越权访问 %s %s %d", req.method, req.path, w.Code)
			}
		}
	}
	call("GET", "/api/v1/bots/unknown/memory", "", "", 404, nil)
	call("GET", path+"?scope=all", "", "", 400, nil)
	call("POST", action, strings.Replace(body, "每周五", "每天", 1), "save", 409, nil)
	call("POST", action, body, "stale", 412, nil)
	for _, partial := range []string{
		`"action":"save","content":"冒充","origin":"disk"`,
		`"action":"save","content":"正文","expires_at":"不是时间"`,
		`"action":"save","content":"正文","channel_id":"missing"`,
		`"action":"save","content":"<!--aw:m 123-->"`,
		`"action":"save","content":"   "`,
		`"action":"resolve","content":"正文"`,
		`"action":"remove"`,
		`"action":"undo","id":"任意"`,
		`"action":"approve"`,
	} {
		call("POST", action, `{"base_revision":"`+saved.Revision+`",`+partial+`}`, "invalid", 400, nil)
	}
	closeServer()
	server, _ = accountServer(t, dir)
	call("POST", action, body, "save", 200, &replayed)
	if replayed.Revision != saved.Revision || replayed.Items[0].ID != saved.Items[0].ID {
		t.Fatalf("重启后重复记账 %+v", replayed)
	}
	if err := os.WriteFile(doc.Path, []byte("外部修改\n"), 0600); err != nil {
		t.Fatal(err)
	}
	call("POST", action, body, "save", 412, nil)
	call("POST", action, `{"base_revision":"`+saved.Revision+`","action":"undo"}`, "undo", 412, nil)
	call("GET", path, "", "", 200, &disk)
	if disk.CanUndo || disk.Items[0].Origin != "disk" || disk.Items[0].Content != "外部修改" || disk.Items[0].SourceRevision != disk.Revision {
		t.Fatalf("外部修改被覆盖 %+v", disk)
	}
}
