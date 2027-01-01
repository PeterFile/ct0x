package platform_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestLocalDirectReadReceipt(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	server := libraryAPI(t, f)
	bot := f.documentBot(t, "已读核对")
	chat := f.directChat(t, bot, "", "原对话")
	other := f.directChat(t, bot, "", "另一对话")
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, id := range []domain.ID{"first", "second"} {
			_, err := tx.InsertDirectMessage(domain.Message{ID: id, DirectChatID: chat.ID, SenderID: bot, SourceKind: domain.SourceMember, Content: "不返回的私聊内容", CreatedAt: time.Now().UTC()})
			if err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read := func(id domain.ID) string { return "/api/v1/direct-chats/" + string(id) + "/read" }
	path := read(chat.ID)
	first := domain.DirectReadInput{ThroughMessageID: "first"}
	second := domain.DirectReadInput{ThroughMessageID: "second"}
	check := func(route, key, actor string, body any, want int) {
		t.Helper()
		w := libraryRequest(t, server, http.MethodPost, route+"/receipt", key, actor, body)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "原对话") || strings.Contains(w.Body.String(), "私聊内容") {
			t.Errorf("核对已读回执，期望 %d，得到 %d", want, w.Code)
			return
		}
		if want == http.StatusOK {
			var result map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result) != 2 || result["id"] != string(chat.ID) || result["through_message_id"] != "first" {
				t.Error("未返回原私聊和原已读位置的最小回执")
			}
		}
	}
	check(path, "not-sent", "", first, http.StatusNotFound)
	libraryResponse[domain.DirectChat](t, libraryRequest(t, server, "POST", path, "seen", "", first), 200)
	check(path, "seen", "", first, http.StatusOK)
	libraryResponse[domain.DirectChat](t, libraryRequest(t, server, "POST", path, "later", "", second), 200)
	check(path, "seen", "", first, http.StatusOK)
	late := libraryResponse[domain.DirectChat](t, libraryRequest(t, server, "POST", path, "earlier", "", first), 200)
	if late.ThroughMessageID != second.ThroughMessageID {
		t.Fatal("较早的已读请求回退了当前读位")
	}
	check(path, "earlier", "", first, http.StatusOK)
	check(path, "not-sent", "", first, http.StatusNotFound)
	check(path, "", "", first, http.StatusBadRequest)
	check(read(other.ID), "seen", "", first, http.StatusNotFound)
	check(path, "seen", "", second, http.StatusConflict)
	check(path, "seen", "member", first, http.StatusForbidden)
	check(path, "seen", "", map[string]string{"through_message_id": "first", "extra": "value"}, http.StatusBadRequest)
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var records int
	if err := db.QueryRow("SELECT COUNT(*) FROM idempotency_keys WHERE operation='read_direct_chat'").Scan(&records); err != nil || records != 3 {
		t.Fatal("核对新增了已读写入", err, records)
	}
	if _, err := db.Exec("UPDATE idempotency_keys SET result_json=json_set(result_json,'$.id',?) WHERE operation='read_direct_chat' AND idempotency_key='earlier'", other.ID); err != nil {
		t.Fatal(err)
	}
	check(path, "earlier", "", first, http.StatusPreconditionFailed)
	if _, err := db.Exec("UPDATE direct_chats SET owner_id='previous-owner' WHERE id=?", chat.ID); err != nil {
		t.Fatal(err)
	}
	check(path, "seen", "", first, http.StatusNotFound)
	if len(f.p.runs) != 0 {
		t.Fatal("已读核对启动了模型执行")
	}
}
