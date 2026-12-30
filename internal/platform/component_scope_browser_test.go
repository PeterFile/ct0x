package platform_test

import (
	"os"
	"testing"
)

func TestComponentScopeBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_COMPONENT_SCOPE_E2E") != "1" {
		t.Skip("设置 AW_RUN_COMPONENT_SCOPE_E2E=1 检查组件样式隔离与键盘焦点")
	}
	f := newFixture(t)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_COMPONENT_SCOPE_EVIDENCE"), "component-scope")
}
