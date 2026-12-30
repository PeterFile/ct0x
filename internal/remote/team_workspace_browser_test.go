package remote_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func TestTeamHostBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_TEAM_HOST_E2E") != "1" {
		t.Skip("设置 AW_RUN_TEAM_HOST_E2E=1 验证已配对设备打开团队 Bot 私聊")
	}
	service, handler := teamHost(t, true)
	_, device, _, _ := remote.PairTeamDevices(t, handler, string(service.DefaultExecutionNode()))
	root := "../../web/dist"
	index, err := os.ReadFile(filepath.Join(root, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	index = bytes.Replace(index, []byte("<head>"), []byte(`<head><meta name="ct0x-client" content="1">`), 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write(index)
	})
	mux.Handle("GET /assets/", http.FileServer(http.Dir(root)))
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("/_client/control/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"active":"fixture","hosts":[{"id":"fixture","name":"协作主机"}],"path":"lan"}`))
	})
	mux.HandleFunc("/_client/control/visibility", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("/_client/state", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte("{}"))
			return
		}
		w.WriteHeader(204)
	})
	mux.Handle("/api/v1/", &httputil.ReverseProxy{
		Transport: device.Transport, FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(&url.URL{Scheme: "https", Host: "ct0x.internal"})
			p.Out.Header = make(http.Header)
			for _, key := range []string{"Content-Type", "Idempotency-Key", "Last-Event-ID"} {
				if value := p.In.Header.Get(key); value != "" {
					p.Out.Header.Set(key, value)
				}
			}
		},
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	scripts, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(scripts, "live-chat.sh"), server.URL, scripts, "team-host")
	cmd.Dir = os.Getenv("AW_TEAM_HOST_EVIDENCE")
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	}
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("浏览器验收失败 %v，见 browser-receipt.txt", err)
	}
	chats, err := service.DirectChats(t.Context(), domain.PageQuery{Limit: 10})
	if err != nil || len(chats.Items) != 1 || chats.Items[0].BotID != "existing" || chats.Items[0].NodeID != service.DefaultExecutionNode() {
		t.Fatal("浏览器未能在本团队主机打开唯一主会话")
	}
}
