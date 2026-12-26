package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBotMemoryBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_MEMORY_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_MEMORY_E2E=1 检查 Bot 记忆的范围、过期、撤销与磁盘冲突")
	}
	f := newFixture(t)
	id := f.documentBot(t, "林星")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.serviceConfig.DataDir, "bots", string(id))
	memory := filepath.Join(dir, "MEMORY.md")
	soul := filepath.Join(dir, "SOUL.md")
	const note = "周报保留原始页码。"
	const external = "周报保留修订后的页码。"
	const untouched = "\n\n  每周五汇总。  \n"
	if err := os.WriteFile(memory, []byte(note+untouched), 0600); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-t.Context().Done():
				return
			case <-tick.C:
			}
			content, err := os.ReadFile(soul)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Error(err)
				return
			}
			if string(content) == "校对引用和页码。" {
				break
			}
		}
		before, err := os.ReadFile(memory)
		if err != nil || strings.Count(string(before), note) != 1 || !strings.HasSuffix(string(before), untouched) {
			t.Errorf("外部修改前的 MEMORY.md 不符，内容 %q，错误 %v", before, err)
			return
		}
		after := strings.Replace(string(before), note, external, 1)
		if err := os.WriteFile(memory+".tmp", []byte(after), 0600); err != nil {
			t.Error(err)
			return
		}
		if err := os.Rename(memory+".tmp", memory); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { <-done })
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_MEMORY_EVIDENCE"), "bot-memory")
	content, err := os.ReadFile(memory)
	if err != nil || strings.Count(string(content), external+"附上引用日期。") != 1 || !strings.HasSuffix(string(content), untouched) {
		t.Errorf("核对后的 MEMORY.md 丢失合并内容或改动了其他段落，内容 %q，错误 %v", content, err)
	}
}
