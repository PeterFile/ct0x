package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func memoryRequest(t *testing.T, server *http.Server) func(string, string, string, string, int, any) {
	t.Helper()
	return func(method, path, body, key string, code int, out any) {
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
}

func TestRESTBotMemory(t *testing.T) {
	dir := t.TempDir()
	server, closeServer := accountServer(t, dir)
	call := memoryRequest(t, server)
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
	call = memoryRequest(t, server)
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

func TestRESTBotMemoryOrganize(t *testing.T) {
	dir := t.TempDir()
	server, closeServer := accountServer(t, dir)
	call := memoryRequest(t, server)
	var bot domain.Bot
	call("POST", "/api/v1/bots", `{"name":"整理","role":"编辑","provider_id":"pi"}`, "bot", 201, &bot)
	root := "/api/v1/bots/" + string(bot.ID)
	path, actions := root+"/memory", root+"/memory/actions"
	var doc domain.BotDocument
	call("GET", root+"/documents/memory", "", "", 200, &doc)
	const content = "周报  \r\n\r\n周报  \r\n"
	if err := os.WriteFile(doc.Path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	var preview, saved, replay, undo domain.BotMemory
	call("GET", path, "", "", 200, &preview)
	if len(preview.Items) != 2 || len(preview.Organization) != 1 || preview.Organization[0].ID != preview.Items[1].ID ||
		preview.Organization[0].Reason != "duplicate" || preview.Organization[0].KeepID != preview.Items[0].ID {
		t.Fatalf("预览重复项错误 %+v", preview)
	}
	base := `"base_revision":"` + preview.Revision + `"`
	selection := `{"id":"` + string(preview.Items[1].ID) + `","reason":"duplicate","keep_id":"` + string(preview.Items[0].ID) + `"}`
	prefix := `{` + base + `,"action":"organize",`
	body := prefix + `"selections":[` + selection + `]}`
	call("POST", actions, body, "", 400, nil)
	call("POST", actions, `{"action":"organize","selections":[`+selection+`]}`, "missing", 428, nil)
	for _, field := range []string{`"id":""`, `"content":"其他操作"`, `"project_id":"p"`, `"channel_id":"c"`, `"candidate_id":"a"`, `"confirm_global":false`, `"expires_at":null`} {
		call("POST", actions, prefix+field+`,"selections":[`+selection+`]}`, "mixed", 400, nil)
	}
	for _, raw := range []string{
		prefix + `"selections":[]}`,
		prefix + `"selections":null}`,
		prefix + `"selections":[{"source":"伪造"}]}`,
		prefix + `"selections":[{"id":"a","ID":"b"}]}`,
		`{` + base + `,"action":"save","content":"旧操作","selections":null}`,
		`{` + base + `,"action":"undo","selections":[` + selection + `]}`,
	} {
		call("POST", actions, raw, "invalid", 400, nil)
	}
	call("POST", actions, body, "organize", 200, &saved)
	if !saved.CanUndo || !reflect.DeepEqual(saved.Items, preview.Items[:1]) || len(saved.Organization) != 0 {
		t.Fatalf("整理结果错误 %+v", saved)
	}
	closeServer()
	server, _ = accountServer(t, dir)
	call = memoryRequest(t, server)
	call("POST", actions, body, "organize", 200, &replay)
	if !reflect.DeepEqual(replay, saved) {
		t.Fatal("重启后重复整理")
	}
	call("POST", actions, body, "stale", 412, nil)
	call("POST", actions, `{"base_revision":"`+saved.Revision+`","action":"undo"}`, "undo", 200, &undo)
	if raw, err := os.ReadFile(doc.Path); err != nil || string(raw) != content || undo.CanUndo ||
		!reflect.DeepEqual(undo.Items, preview.Items) || !reflect.DeepEqual(undo.Organization, preview.Organization) {
		t.Fatalf("重启后撤销未恢复原文或预览 %+v %v", undo, err)
	}
}

func TestRESTBotMemoryOrganizeMaximumDocument(t *testing.T) {
	server, _ := accountServer(t, t.TempDir())
	call := memoryRequest(t, server)
	var bot domain.Bot
	call("POST", "/api/v1/bots", `{"name":"最大文件","role":"编辑","provider_id":"pi"}`, "bot", 201, &bot)
	root := "/api/v1/bots/" + string(bot.ID)
	path, actions := root+"/memory", root+"/memory/actions"
	var doc domain.BotDocument
	call("GET", root+"/documents/memory", "", "", 200, &doc)
	const copies = domain.MaxBotDocumentBytes / len("x\n\n")
	original := strings.Repeat("x\n\n", copies) + "x"
	if err := os.WriteFile(doc.Path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var preview, saved domain.BotMemory
	call("GET", path, "", "", 200, &preview)
	if len(original) != domain.MaxBotDocumentBytes || len(preview.Organization) != copies {
		t.Fatal("最大文档的重复建议不完整")
	}
	body, err := json.Marshal(domain.MemoryAction{Action: "organize", BaseRevision: preview.Revision, Selections: preview.Organization})
	if err != nil || len(body) <= MaxJSONBodyBytes || len(body) > maxOrganizeBodyBytes {
		t.Fatalf("未覆盖大批量整理 %d %v", len(body), err)
	}
	tooMany := `{"action":"organize","base_revision":"` + preview.Revision + `","selections":[` + strings.Repeat("{},", copies) + `{}]}`
	call("POST", actions, tooMany, "too-many", 400, nil)
	call("POST", actions, string(body)+strings.Repeat(" ", maxOrganizeBodyBytes-len(body)+1), "large", 413, nil)
	call("POST", actions, `{"action":"undo"}`+strings.Repeat(" ", MaxJSONBodyBytes), "other", 413, nil)
	call("POST", "/api/v1/bots", `{}`+strings.Repeat(" ", MaxJSONBodyBytes), "another-route", 413, nil)
	call("POST", actions, string(body), "all", 200, &saved)
	if !saved.CanUndo || !reflect.DeepEqual(saved.Items, preview.Items[:1]) {
		t.Fatal("最大文档无法一次整理")
	}
	if raw, err := os.ReadFile(doc.Path); err != nil || string(raw) != "x" {
		t.Fatalf("整理后残留重复段落的空行，共 %d 字节，错误 %v", len(raw), err)
	}
	call("POST", actions, `{"base_revision":"`+saved.Revision+`","action":"undo"}`, "undo", 200, nil)
	if raw, err := os.ReadFile(doc.Path); err != nil || string(raw) != original {
		t.Fatal("最大文档无法完整恢复")
	}
}
