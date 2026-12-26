package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBotDocumentsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_DOCUMENTS_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_DOCUMENTS_E2E=1 检查 Bot 文档的磁盘同步、合并与恢复")
	}
	f := newFixture(t)
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "林星", Role: "校对周报", ProviderID: "test"}, key("proofreader"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("join")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(f.serviceConfig.DataDir, "bots", string(bot.ID))
	memory := filepath.Join(dir, "MEMORY.md")
	soul := filepath.Join(dir, "SOUL.md")
	user := filepath.Join(f.serviceConfig.DataDir, "user", "USER.md")
	const original = "# 周报\n\n  保留原始页码。\n"
	const firstEdit = "复核引用日期。\n"
	const secondEdit = "对照最新目录。\n"
	const style = "标明所有引用的出处。\n"
	const preference = "先列出本周的变更。\n"
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for _, edit := range []struct{ path, saved, before, after string }{
			{soul, style, original, firstEdit},
			{user, preference, firstEdit, secondEdit},
		} {
			for {
				select {
				case <-t.Context().Done():
					return
				case <-tick.C:
				}
				content, err := os.ReadFile(edit.path)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Error(err)
					return
				}
				if string(content) == edit.saved {
					break
				}
			}
			content, err := os.ReadFile(memory)
			if err != nil || string(content) != edit.before {
				t.Errorf("磁盘编辑前的 MEMORY.md 不符，内容 %q，错误 %v", content, err)
				return
			}
			if err := os.WriteFile(memory+".tmp", []byte(edit.after), 0600); err != nil {
				t.Error(err)
				return
			}
			if err := os.Rename(memory+".tmp", memory); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	t.Cleanup(func() { <-done })
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_DOCUMENTS_EVIDENCE"), "bot-documents")
	for path, want := range map[string]string{user: preference, soul: style, memory: original} {
		if content, err := os.ReadFile(path); err != nil || string(content) != want {
			t.Errorf("恢复后 %s 的磁盘内容不符，内容 %q，错误 %v", filepath.Base(path), content, err)
		}
	}
}
