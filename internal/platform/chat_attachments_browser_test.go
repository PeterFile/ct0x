package platform_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestChatAttachmentsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_CHAT_ATTACHMENTS_E2E") != "1" {
		t.Skip("set AW_RUN_CHAT_ATTACHMENTS_E2E=1 to run the local Chromium flow")
	}
	f := newFixture(t)
	if _, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "另一个频道"}, key("second chat")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	evidence := os.Getenv("AW_CHAT_ATTACHMENTS_E2E_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "chat-attachments")
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("聊天附件浏览器验收失败：%v\n%s", err, output)
	}
	t.Logf("聊天附件浏览器验收通过，证据目录 %s", evidence)
}
