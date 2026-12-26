package httpapi

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRESTBotMemoryPromotion(t *testing.T) {
	dir := t.TempDir()
	server, closeServer := accountServer(t, dir)
	origin := "http://" + server.Addr
	request := func(method, path, key string, body any, code int, result any) {
		t.Helper()
		headers := http.Header{"Origin": {origin}}
		if key != "" {
			headers.Set("Idempotency-Key", key)
		}
		var raw []byte
		if body != nil {
			var err error
			raw, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		w := callHTTP(t, server, method, path, string(raw), headers)
		if w.Code != code {
			t.Fatalf("%s %s 返回 %d，预期 %d。%s", method, path, w.Code, code, w.Body)
		}
		if strings.Contains(path, "/promotions") || strings.Contains(path, "/project-experiences") {
			if w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "私有正文") {
				t.Fatal("提升或回查接口允许缓存或泄露私有正文")
			}
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	var project domain.Project
	var bot domain.Bot
	request("POST", "/api/v1/projects", "project", domain.ProjectInput{Name: "汇总", CreateDefaultChannel: true}, 201, &project)
	request("POST", "/api/v1/bots", "bot", domain.BotInput{Name: "核对", Role: "编辑", ProviderID: "pi"}, 201, &bot)
	memory := "/api/v1/bots/" + string(bot.ID) + "/memory"
	promote := memory + "/promotions"
	preview := promote + "/preview"
	list := "/api/v1/projects/" + string(project.ID) + "/project-experiences"
	var current domain.BotMemory
	request("GET", memory, "", nil, 200, &current)
	request("POST", memory+"/actions", "save", domain.MemoryAction{Action: "save", BaseRevision: current.Revision, Content: "私有正文"}, 200, &current)
	draft := map[string]any{
		"base_revision": current.Revision, "id": current.Items[0].ID, "project_id": project.ID, "channel_id": project.DefaultChannelID,
		"problem": " 缺页 ", "decision": " 核对页码 ", "component": " 报表 ", "applicable_version": " v2 ", "conditions": " 导出 ",
	}
	for _, path := range []string{preview, promote} {
		for _, headers := range []http.Header{
			{}, {"Authorization": {"Bearer fixture"}, "Origin": {origin}}, {"Origin": {"https://other.example"}},
		} {
			headers.Set("Idempotency-Key", "unauthorized")
			if w := callHTTP(t, server, "POST", path, "{}", headers); w.Code != 403 {
				t.Fatalf("非本机界面访问 %s 返回 %d", path, w.Code)
			}
		}
	}
	for _, field := range []string{"original_message_id", "confirmation_message_id", "source_revision", "source", "approved", "candidate_id", "bot_id", "confirm"} {
		draft[field] = "伪造"
		request("POST", preview, "invalid", draft, 400, nil)
		delete(draft, field)
	}
	var page domain.Page[domain.ProjectExperience]
	var reviewed map[string]any
	request("POST", preview, "preview", draft, 200, &reviewed)
	if reviewed["project_name"] != "汇总" || reviewed["channel_name"] != "日常" || reviewed["bot_id"] != string(bot.ID) ||
		reviewed["notice"] != "已确认一条来自 Bot 记忆的项目经验。" || reviewed["original_message_id"] != nil ||
		reviewed["source_revision"] != current.Revision || reviewed["preview_id"] == nil || reviewed["decision"] != "核对页码" {
		t.Fatal("预览缺少目标、规范化内容、来源或系统确认记录")
	}
	request("POST", promote, "confirm", reviewed, 400, nil)
	reviewed["confirm"] = true
	request("POST", promote, "", reviewed, 400, nil)
	reviewed["status"] = "approved"
	request("POST", promote, "confirm", reviewed, 400, nil)
	delete(reviewed, "status")
	for _, field := range []string{"bot_id", "project_name", "channel_name", "source_revision", "notice", "preview_id",
		"component", "problem", "decision", "applicable_version", "conditions", "original_message_id"} {
		before, exists := reviewed[field]
		reviewed[field] = "伪造"
		request("POST", promote, "confirm", reviewed, 412, nil)
		if exists {
			reviewed[field] = before
		} else {
			delete(reviewed, field)
		}
	}
	request("GET", list, "", nil, 200, &page)
	if len(page.Items) != 0 {
		t.Fatal("预览或无效确认写入了项目经验")
	}
	var first, replay domain.ProjectExperience
	request("POST", promote, "confirm", reviewed, 201, &first)
	if first.ID == "" || first.OriginalMessageID == "" || first.ConfirmationMessageID != "" || first.MemorySource == nil ||
		!first.MemorySource.SystemReceipt || first.MemorySource.BotID != bot.ID || first.MemorySource.SourceMemoryID != current.Items[0].ID ||
		first.MemorySource.SourceRevision != current.Revision || first.Problem != "缺页" || first.Component != "报表" ||
		first.Decision != "核对页码" || first.Conditions != "导出" || first.ApplicableVersion != "v2" {
		t.Fatal("经验收录内容与预览不一致")
	}
	closeServer()
	server, _ = accountServer(t, dir)
	request("POST", promote, "confirm", reviewed, 201, &replay)
	request("POST", promote, "fresh", reviewed, 412, nil)
	request("GET", list+"?q=v2&channel_id="+string(project.DefaultChannelID), "", nil, 200, &page)
	if len(page.Items) != 1 || !reflect.DeepEqual(first, page.Items[0]) || !reflect.DeepEqual(first, replay) {
		t.Fatal("重启后的确认回放或搜索丢失记忆来源")
	}
	reviewed["decision"] = "另一结论"
	request("POST", promote, "confirm", reviewed, 409, nil)
	other := http.Header{"Authorization": {"Bearer fixture"}, "Idempotency-Key": {"member"}}
	if callHTTP(t, server, "GET", list, "", other).Code != 403 ||
		callHTTP(t, server, "POST", list+"/"+string(first.ID)+"/retire", "{}", other).Code != 403 {
		t.Fatal("成员请求可读取经验的私有来源")
	}
}
