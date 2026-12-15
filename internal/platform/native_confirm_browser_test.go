package platform_test

import (
	"errors"
	"os"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestNativeConfirmBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_CONFIRM_E2E") != "1" {
		t.Skip("设置 AW_RUN_CONFIRM_E2E=1 运行 CLI 操作确认浏览器验证")
	}
	f := collaborationSetupWithWait(t, false, "", time.Minute)
	owner := f.next(t)
	defer close(owner.release)
	q := nativeInput(t, f, owner)
	q.Permission = true
	q.Text = "执行 cp source.txt result.txt"
	p, d := nativePrompt(t, f, owner, q)
	defer p.Close()
	runChatBrowser(t, f.s, os.Getenv("AW_CONFIRM_EVIDENCE"), "native-confirm")
	awaitNative(t, p)
	if answer, err := p.Claim(f.ctx); err != nil || answer.Permission != domain.AllowOnce || answer.Text != "" {
		t.Fatal("原轮没收到单次许可", err)
	}
	if _, err := p.Claim(f.ctx); !errors.Is(err, domain.Conflict) {
		t.Fatal("同一操作被再次领取", err)
	}
	noNativeWake(t, f, answerFor(t, f.server, f.scope, d.ID))
}
