package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRoutingLocalOnly(t *testing.T) {
	server, _ := accountServer(t, t.TempDir())
	const path = "/api/v1/me/routing"
	read := callHTTP(t, server, "GET", path, "", nil)
	var report domain.RoutingReport
	if read.Code != http.StatusOK || json.Unmarshal(read.Body.Bytes(), &report) != nil || report.Items == nil || len(report.Items) != 0 {
		t.Fatalf("新工作区备用顺序有误：%d %s", read.Code, read.Body)
	}
	for _, method := range []string{"GET", "PUT"} {
		if w := callHTTP(t, server, method, path, "", http.Header{"Authorization": {"Bearer member"}}); w.Code != http.StatusForbidden {
			t.Fatalf("成员可以访问本地设置：%d", w.Code)
		}
	}
	if w := callHTTP(t, server, "PUT", path, `{"member_id":"missing","auto_provider":true,"providers":[]}`, http.Header{"Idempotency-Key": {"invalid"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("无备用路线的策略被接受：%d %s", w.Code, w.Body)
	}
}
