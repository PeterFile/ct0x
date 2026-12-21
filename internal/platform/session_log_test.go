package platform_test

import (
	"net/http"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSessionLogsHTTP(t *testing.T) {
	f, member := contextSampleFixture(t)
	first, req := postCompactionHistory(t, f, f.scope, member.ID, "需要导出表格", 1, false)
	last, _ := postCompactionHistory(t, f, f.scope, member.ID, "增加表头", 1, false)
	server := libraryAPI(t, f)
	path := "/api/v1/me/session-logs?limit=1&session_id=" + string(req.SessionID)
	read := func(query string) domain.Page[domain.SessionLog] {
		t.Helper()
		resp := libraryRequest(t, server, http.MethodGet, path+query, "", "", nil)
		for _, key := range []string{"native_session_id", "claim_token", "receipt_json", "usage_calls", "\"receipt\""} {
			if strings.Contains(resp.Body.String(), key) {
				t.Fatalf("摘要包含单轮内部数据 %s", key)
			}
		}
		return libraryResponse[domain.Page[domain.SessionLog]](t, resp, http.StatusOK)
	}
	page := read("&member_id=" + string(member.ID))
	if len(page.Items) != 1 || page.NextCursor != "" {
		t.Fatalf("分组分页错误 %+v", page)
	}
	log := page.Items[0]
	if !log.Native || log.Rounds != 2 || log.MemberName != member.Name || log.MessageID != first[0].ID || log.Preview != first[0].Content || log.Usage.Calls != 3 || log.Usage.Aggregates != 1 || log.Usage.EstimatedUSD != 0.0045 || log.Model != "model-c" {
		t.Fatalf("摘要未反映完整会话 %+v", log)
	}
	rounds := read("&anchor_run_id=" + string(log.FirstRunID))
	if len(rounds.Items) != 1 || rounds.Items[0].ID != log.ID || rounds.Items[0].MessageID != last[0].ID || rounds.NextCursor == "" {
		t.Fatalf("会话内分页错误 %+v", rounds)
	}
	if len(read("&member_id=other").Items) != 0 || len(read("&project_id=other").Items) != 0 {
		t.Fatal("筛选范围外的日志可见")
	}
}
