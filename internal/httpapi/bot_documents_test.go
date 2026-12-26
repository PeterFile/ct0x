package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRESTBotDocuments(t *testing.T) {
	dir := t.TempDir()
	s, closeServer := accountServer(t, dir)
	call := func(method, path, body, key string, want int, target any) {
		t.Helper()
		h := make(http.Header)
		if key != "" {
			h.Set("Idempotency-Key", key)
		}
		w := callHTTP(t, s, method, path, body, h)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s = %d, want %d and no-store: %s", method, path, w.Code, want, w.Body)
		}
		if target != nil {
			if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
	}
	var bot domain.Bot
	call("POST", "/api/v1/bots", `{"name":"星星","role":"编辑","provider_id":"pi"}`, "bot", 201, &bot)
	root := "/api/v1/bots/" + string(bot.ID) + "/documents/"
	path := root + "memory"
	var before, saved, disk, restored struct {
		Revision, Content, Origin, Path string
	}
	call("GET", path, "", "", 200, &before)
	abs, err := filepath.EvalSymlinks(dir)
	if err != nil || before.Path != filepath.Join(abs, "bots", string(bot.ID), "MEMORY.md") || before.Revision == "" || before.Origin != "initial" {
		t.Fatalf("初次读取 %+v %v", before, err)
	}
	put := `{"base_revision":"` + before.Revision + `","content":"界面原文  \r\n"}`
	call("PUT", path, put, "save", 200, &saved)
	if raw, err := os.ReadFile(before.Path); err != nil || string(raw) != "界面原文  \r\n" || saved.Content != string(raw) || saved.Origin != "editor" || saved.Revision == before.Revision {
		t.Fatalf("磁盘与回执不符 %q %+v %v", raw, saved, err)
	}
	call("PUT", path, put, "save", 200, nil)
	call("PUT", path, strings.Replace(put, "界面", "冲突", 1), "save", 409, nil)
	if err := os.WriteFile(before.Path, []byte("磁盘原文\n"), 0600); err != nil {
		t.Fatal(err)
	}
	call("PUT", path, `{"base_revision":"`+saved.Revision+`","content":"过时的草稿"}`, "stale", 412, nil)
	call("PUT", path, put, "save", 412, nil)
	call("GET", path, "", "", 200, &disk)
	if disk.Origin != "disk" || disk.Content != "磁盘原文\n" || disk.Revision == saved.Revision {
		t.Fatalf("磁盘修改被覆盖 %+v", disk)
	}
	closeServer()
	s, _ = accountServer(t, dir)
	call("PUT", path, `{"base_revision":"`+disk.Revision+`","restore_revision":"`+saved.Revision+`"}`, "restore", 200, &restored)
	if restored.Content != saved.Content || restored.Origin != "restore" || restored.Revision == saved.Revision {
		t.Fatalf("恢复旧版失败 %+v", restored)
	}
	var versions, next domain.Page[struct{ Revision string }]
	call("GET", path+"/versions?limit=1", "", "", 200, &versions)
	if len(versions.Items) != 1 || versions.Items[0].Revision != restored.Revision || versions.NextCursor == "" {
		t.Fatalf("历史首页 %+v", versions)
	}
	call("GET", path+"/versions?limit=1&before="+versions.NextCursor, "", "", 200, &next)
	if len(next.Items) != 1 || next.Items[0].Revision != disk.Revision {
		t.Fatalf("历史下一页 %+v", next)
	}
	for _, endpoint := range []string{path, path + "/versions"} {
		for _, h := range []http.Header{{"Authorization": {"Bearer member-key"}}, {"Sec-Fetch-Site": {"cross-site"}}, {"Origin": {"https://other.example"}}} {
			if w := callHTTP(t, s, "GET", endpoint, "", h); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "原文") {
				t.Fatalf("私密文档越权读取 %d", w.Code)
			}
		}
	}
	call("GET", root+"other", "", "", 400, nil)
	call("GET", "/api/v1/bots/unknown/documents/user", "", "", 404, nil)
	call("GET", path+"?path=OTHER.md", "", "", 400, nil)
	call("PUT", path, put, "", 400, nil)
	call("PUT", path, `{"content":"正文"}`, "empty-base", 428, nil)
	call("PUT", path, `{"base_revision":"`+restored.Revision+`","content":"","restore_revision":"`+before.Revision+`"}`, "both", 400, nil)
	call("PUT", path, `{"base_revision":"`+restored.Revision+`","content":"`+strings.Repeat("x", 65537)+`"}`, "long", 400, nil)
}
