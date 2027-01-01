package platform_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func TestDirectBotPartHistory(t *testing.T) {
	f := newDirectFixture(t, true, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string {
		t.Error("资料入口或失效审批启动了执行")
		return ""
	})
	c := f.directChat(t, f.documentBot(t, "星🌙"), "", "身份历史")
	peer := saveLookupBot(t, f, "", "星🌙助理", "核对文稿", "peer")
	const instruction = "联系其他 Bot 前先问我"
	localHandoff(t, f, c.ID, instruction, "ask")
	input := localHandoff(t, f, c.ID, "发给星🌙助理：校对星🌙助理写的旧稿和星🌙的清单", "single")
	var previous domain.ID
	const start = "等待你确认是否发给 "
	check := func(who domain.ID) {
		t.Helper()
		items, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, m := range items.Items {
			if m.SourceKind == domain.SourceUser && len(m.DirectBotParts) != 0 {
				t.Fatal("用户正文生成平台身份")
			}
			if m.Content != start+"星🌙助理" {
				continue
			}
			found = true
			if previous != "" && m.ID != previous {
				t.Fatal("历史消息已替换")
			}
			previous = m.ID
			want := []domain.DirectBotSpan{{Start: utf8.RuneCountInString(start), Length: 4, BotID: who}}
			if m.SourceKind != domain.SourcePlatform || !reflect.DeepEqual(m.DirectBotParts, want) {
				t.Fatalf("平台身份错位 %+v", m.DirectBotParts)
			}
		}
		if !found {
			t.Fatal("未找到平台确认")
		}
	}
	check(peer)
	saveLookupBot(t, f, peer, "月亮", "校对", "rename")
	if next := saveLookupBot(t, f, "", "星🌙助理", "校对", "new"); next == peer {
		t.Fatal("旧身份被复用")
	}
	f = restartDirectFixture(t, f)
	check("")
	if _, err := f.s.DecideHandoff(f.ctx, c.ID, input.ID, domain.HandoffDecision{Action: "dismiss"}, key("cancel")); err != nil {
		t.Fatal("改名后仍须允许取消", err)
	}
	check("")
	a, err := f.s.DirectActivity(f.ctx, c.ID)
	if err != nil || len(a.Handoffs) != 0 || len(f.p.runs) != 0 {
		t.Fatal("旧身份触发了新交接", err)
	}
}

func TestDirectBotPartBoundaries(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	c := f.directChat(t, f.documentBot(t, "总管"), "", "身份范围")
	target := f.documentBot(t, "小圆")
	localHandoff(t, f, c.ID, "联系其他 Bot 前先问我", "ask")
	m := localHandoff(t, f, c.ID, "发给小圆：请核对小圆的旧稿", "pending")
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		input, err := tx.DirectMessage(c.ID, m.ID)
		if err != nil {
			return err
		}
		return tx.RecordDirectBotParts(input, []domain.DirectBotSpan{{Start: 2, Length: 2, BotID: target}})
	}); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("用户正文不应接受平台身份", err)
	}
	page, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var note domain.Message
	for _, item := range page.Items {
		if item.SourceKind == domain.SourcePlatform && strings.HasPrefix(item.Content, "等待你确认") {
			note = item
		}
	}
	if len(note.DirectBotParts) != 1 {
		t.Fatal("缺少已保存的单人身份")
	}
	for _, bad := range []domain.DirectBotSpan{
		{Start: -1, Length: 2, BotID: target},
		{Start: len(note.Content), Length: 2, BotID: target},
		{Start: 0, Length: 0, BotID: target},
		{Start: 0, Length: 2, BotID: target},
		note.DirectBotParts[0],
	} {
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.RecordDirectBotParts(note, []domain.DirectBotSpan{bad})
		}); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("无效位置写入 %+v %v", bad, err)
		}
	}
}
