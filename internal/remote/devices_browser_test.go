package remote_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/remote"
	"agentworkspace/internal/webassets"
)

func TestDeviceSettingsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DEVICES_E2E") != "1" {
		t.Skip("设置 AW_RUN_DEVICES_E2E=1 验证设备授权")
	}
	service, _ := teamHost(t, false)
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
	manager, verify := remote.PendingBrowserDevice(t)
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String(), Remote: manager}, service, assets)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve(listener)
	defer server.Close()
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String()+"/#aw?page=remote", root, "devices")
	cmd.Dir = os.Getenv("AW_DEVICES_EVIDENCE")
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	}
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("设备与访问浏览器验收失败 %v，见 %s\n%s", err, cmd.Dir, output)
	}
	verify()
}
