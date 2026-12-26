package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRESTWorkspaceBots(t *testing.T) {
	dir := t.TempDir()
	s, closeServer := accountServer(t, dir)
	const path = "/api/v1/bots"
	call := func(method, target, body, key string, status int) []byte {
		t.Helper()
		h := make(http.Header)
		if key != "" {
			h.Set("Idempotency-Key", key)
		}
		w := callHTTP(t, s, method, target, body, h)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s = %d %s, want %d and no-store", method, target, w.Code, w.Body, status)
		}
		return w.Body.Bytes()
	}
	const blank = `{"name":"海星","role":"提炼要点","provider_id":"pi","avatar":{"shape":"star","tint":"violet"}}`
	var first, replay, got domain.Bot
	if err := json.Unmarshal(call("POST", path, blank, "add", 201), &first); err != nil || first.ID == "" ||
		first.WorkspaceID == "" || first.TemplateProfileID != "" {
		t.Fatalf("工作区 Bot 缺少独立身份 %+v %v", first, err)
	}
	if err := json.Unmarshal(call("POST", path, blank, "add", 201), &replay); err != nil || replay.ID != first.ID {
		t.Fatalf("重试未返回同一个 Bot %v", err)
	}
	item := path + "/" + string(first.ID)
	if w := callHTTP(t, s, "GET", item, "", http.Header{"Authorization": {"Bearer member-key"}}); w.Code != http.StatusForbidden {
		t.Fatalf("成员令牌可读取工作区 Bot %d", w.Code)
	}
	const edited = `{"name":"海星","role":"核实数据","provider_id":"pi","model":"local","avatar":{"shape":"leaf","tint":"green"}}`
	call("POST", path, edited, "add", 409)
	if body := call("POST", path, blank, "same-name", 409); !strings.Contains(string(body), "名称") {
		t.Fatalf("未说明名称冲突 %s", body)
	}
	call("PUT", item, edited, "edit", 200)
	call("POST", path, strings.Replace(blank, "star", "bad", 1), "bad-shape", 400)
	call("POST", path, strings.Replace(blank, "violet", "bad", 1), "bad-tint", 400)
	call("POST", path, `{"name":"测试","provider_id":"pi","role":"测试","workspace_id":"other"}`, "foreign", 400)
	call("POST", path, `{"name":"测试","provider_id":"pi","role":"测试","tools":["invalid"]}`, "tools", 400)
	call("POST", path, `{"name":"测试","provider_id":"pi","role":"测试"}`, "second", 201)
	closeServer()
	s, _ = accountServer(t, dir)
	if err := json.Unmarshal(call("GET", item, "", "", 200), &got); err != nil || got.Avatar.Shape != "leaf" ||
		got.Avatar.Tint != "green" || got.Role != "核实数据" || got.Model != "local" {
		t.Fatalf("重启后资料不符 %+v %v", got, err)
	}
	var page, next domain.Page[domain.Bot]
	if err := json.Unmarshal(call("GET", path+"?limit=1", "", "", 200), &page); err != nil || len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatalf("缺少翻页游标 %+v %v", page, err)
	}
	if err := json.Unmarshal(call("GET", path+"?limit=1&before="+page.NextCursor, "", "", 200), &next); err != nil ||
		len(next.Items) != 1 || next.Items[0].ID == page.Items[0].ID || next.NextCursor != "" {
		t.Fatalf("分页失败 %+v %v", next, err)
	}
}
