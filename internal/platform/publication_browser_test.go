package platform_test

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestWorktreePublicationBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_PUBLICATION_E2E") != "1" {
		t.Skip("设置 AW_RUN_PUBLICATION_E2E=1 运行工作树发布检查")
	}
	f := newPublicationFixtureWithTitle(t, "修改 task-manager 的任务导出顺序")
	preview := f.preview(t, domain.PublicationPush)
	f.remote(t, preview)
	f.write(t, "lose-receipt", "")

	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", server.Handler)
	mux.HandleFunc("GET /__fixture/writes", func(w http.ResponseWriter, r *http.Request) {
		writes, err := os.ReadFile(filepath.Join(f.commands, "log"))
		if err != nil && !os.IsNotExist(err) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(writes)
	})
	mux.HandleFunc("POST /__fixture/reconnect", func(w http.ResponseWriter, r *http.Request) {
		if err := os.Remove(filepath.Join(f.commands, "fail")); err != nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /__fixture/approve", func(w http.ResponseWriter, r *http.Request) {
		threads := `{"data":{"node":{"id":"pr","headRefOid":"` + preview.Head + `","reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}`
		for name, value := range map[string]string{"threads2.json": threads, "open.json": publicationRepository(preview, "OPEN", "SUCCESS", true)} {
			if err := os.WriteFile(filepath.Join(f.commands, name), []byte(value), 0600); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	evidence := os.Getenv("AW_PUBLICATION_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	scripts, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(scripts, "live-chat.sh"), "http://"+listener.Addr().String(), scripts, "publication")
	cmd.Dir = evidence
	if output, err := cmd.CombinedOutput(); err != nil {
		receipt, _ := os.ReadFile(filepath.Join(evidence, "browser-receipt.txt"))
		t.Fatalf("工作树发布检查失败 %v\n%s\n%s", err, output, receipt)
	}
	f.expectWrites(t, "push create merge")
	if head := f.runGit(t, filepath.Join(f.commands, "remote"), "rev-parse", preview.Branch); head != preview.Head {
		t.Fatal("推送的提交与所确认的提交不符")
	}
	if published := f.preview(t, ""); published.PRState != "MERGED" || published.PullRequest != 42 || published.Head != preview.Head {
		t.Fatal("合并后的本地发布记录不符")
	}
	t.Logf("已核对任务分支和 PR，推送、创建、合并各一次，证据目录 %s", evidence)
}
