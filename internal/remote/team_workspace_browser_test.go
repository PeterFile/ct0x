package remote_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	runTeamBrowser(t, "team-host", device)
	chats, err := service.DirectChats(t.Context(), domain.PageQuery{Limit: 10})
	if err != nil || len(chats.Items) != 1 || chats.Items[0].BotID != "existing" || chats.Items[0].NodeID != service.DefaultExecutionNode() {
		t.Fatal("浏览器未能在本团队主机打开唯一主会话")
	}
}

func TestTeamGroupBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_TEAM_GROUP_E2E") != "1" {
		t.Skip("设置 AW_RUN_TEAM_GROUP_E2E=1 验证已配对设备在团队主机建群")
	}
	f := newGroupHost(t, true)
	other, personal := newGroupHost(t, true), newGroupHost(t, false)
	runTeamBrowser(t, "team-group", f.writer, other.writer, personal.writer)
	if other.driver.calls.Load() != 0 || personal.driver.calls.Load() != 0 {
		t.Fatal("其他主机收到了原团队的执行请求")
	}
	if f.driver.calls.Load() != 7 {
		t.Fatalf("团队主机执行 %d 次，预期 7 次", f.driver.calls.Load())
	}
}

func runTeamBrowser(t *testing.T, flow string, devices ...*http.Client) {
	t.Helper()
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
	var active, switches, creates, receipts atomic.Int32
	var stateMu sync.Mutex
	states := make([]map[string]string, len(devices))
	hosts := make([]map[string]string, len(devices))
	proxies := make([]*httputil.ReverseProxy, len(devices))
	for i, device := range devices {
		name := []string{"协作主机", "第二团队", "个人主机"}[i]
		hosts[i] = map[string]string{"id": name, "name": name}
		states[i] = map[string]string{}
		proxies[i] = &httputil.ReverseProxy{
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
			ModifyResponse: func(res *http.Response) error {
				if i != 0 || res.StatusCode >= 300 {
					return nil
				}
				switch res.Request.URL.Path {
				case "/api/v1/bot-groups":
					if creates.Add(1) != 2 {
						return nil
					}
				case "/api/v1/bot-groups/receipt":
					receipts.Add(1)
					if switches.Load() > 0 {
						return nil
					}
				default:
					return nil
				}
				res.Body.Close()
				res.Body = io.NopCloser(strings.NewReader("{}"))
				res.ContentLength = 2
				res.Header.Set("Content-Length", "2")
				return nil
			},
		}
	}
	mux.HandleFunc("/_client/control/status", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"active": hosts[active.Load()]["id"], "hosts": hosts, "path": "lan"})
	})
	mux.HandleFunc("POST /_client/control/switch", func(w http.ResponseWriter, r *http.Request) {
		var next struct {
			ID string `json:"id"`
		}
		if json.NewDecoder(r.Body).Decode(&next) == nil {
			for i, host := range hosts {
				if next.ID == host["id"] {
					active.Store(int32(i))
					switches.Add(1)
					w.WriteHeader(204)
					return
				}
			}
		}
		w.WriteHeader(400)
	})
	mux.HandleFunc("/_client/control/visibility", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("/_client/state", func(w http.ResponseWriter, r *http.Request) {
		stateMu.Lock()
		defer stateMu.Unlock()
		state := states[active.Load()]
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(state)
			return
		}
		var in struct {
			Key   string
			Value *string
		}
		if r.Method != http.MethodPut || json.NewDecoder(r.Body).Decode(&in) != nil || in.Key == "" {
			w.WriteHeader(400)
			return
		}
		if in.Value == nil {
			delete(state, in.Key)
		} else {
			state[in.Key] = *in.Value
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		proxies[active.Load()].ServeHTTP(w, r)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	scripts, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(scripts, "live-chat.sh"), server.URL, scripts, flow)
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
	if flow == "team-group" && (active.Load() != 0 || switches.Load() != 3 || creates.Load() != 2 || receipts.Load() < 2) {
		t.Fatalf("主机切换 %d 次，原团队建群请求 %d 次，核对 %d 次", switches.Load(), creates.Load(), receipts.Load())
	}
}
