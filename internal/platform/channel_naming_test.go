package platform_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type testNamer func(context.Context, domain.ChannelNamingRequest) (string, error)

func (name testNamer) NameChannel(ctx context.Context, req domain.ChannelNamingRequest) (string, error) {
	if err := req.Bind(domain.ProviderEvent{Selection: domain.ProviderSelection{ID: req.Route.ProviderID}}); err != nil {
		return "", err
	}
	return name(ctx, req)
}

func namingFixture(t *testing.T, name testNamer) fixture {
	t.Helper()
	f := newFixture(t)
	f.serviceConfig.ChannelNamer = name
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	return f
}

func quickDiscussion(t *testing.T, f fixture, id string) (fixture, domain.Channel) {
	t.Helper()
	c, err := f.s.CreateQuickChannel(f.ctx, domain.QuickChannelInput{ProjectID: f.scope.ProjectID}, key(id))
	if err != nil || c.DefaultChatMemberID == "" || c.Name != "新频道" {
		t.Fatalf("缺少新频道或管理员 %+v %v", c, err)
	}
	f.scope.ChannelID = c.ID
	return f, c
}

func TestChannelNamingAfterReplyDoesNotBlockChat(t *testing.T) {
	started := make(chan domain.ChannelNamingRequest, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	f := namingFixture(t, func(ctx context.Context, req domain.ChannelNamingRequest) (string, error) {
		calls.Add(1)
		select {
		case started <- req:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		select {
		case <-release:
			return "整理交付清单", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	_, _ = quickDiscussion(t, f, "same-name")
	f, c := quickDiscussion(t, f, "discussion")
	if c.LookupName == "" {
		t.Fatal("未覆盖同名频道")
	}
	first := domain.MessageInput{Content: "整理本周交付清单 https://example.invalid/test " + strings.Repeat("同", 800)}
	m := f.message(t, first, key("send"))
	if replay := f.message(t, first, key("send")); replay.Message.ID != m.Message.ID {
		t.Fatal("重复投递")
	}
	select {
	case req := <-started:
		if req.Scope != f.scope || req.AdministratorID != c.DefaultChatMemberID || req.Route.ProviderID != "test" ||
			!strings.HasPrefix(req.Question, "整理本周交付清单") || strings.Contains(req.Question, "example.invalid") ||
			len([]rune(req.Question)) > 601 || req.Reply != "已收到" {
			t.Fatalf("命名输入或身份错误 %+v", req.ChannelDiscussion)
		}
		waitForContextRun(t, f, f.scope, c.DefaultChatMemberID, m.Message.ID)
	case <-time.After(launchTestTimeout):
		t.Fatal("首轮回复后未命名")
	}

	second := f.message(t, domain.MessageInput{Content: "继续补充负责人"}, key("second"))
	waitForContextRun(t, f, f.scope, c.DefaultChatMemberID, second.Message.ID)
	desc := "保留说明"
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Description: &desc}, key("desc")); err != nil {
		t.Fatal(err)
	}
	stream, closeStream := openRunReceiptEvents(t, f, "")
	defer closeStream()
	close(release)
	if event := readRunReceiptEvent(t, stream, domain.EventChannel, c.ID); event.Scope != f.scope {
		t.Fatal("改名事件范围有误")
	}
	named, err := f.s.ChannelByName(f.ctx, c.ProjectID, "整理交付清单")
	if err != nil || named.ID != c.ID || named.LookupName != "" || named.Description != desc || named.DefaultChatMemberID != c.DefaultChatMemberID {
		t.Fatalf("自动改名回写错误 %+v %v", named, err)
	}
	usage, err := f.s.Usage(f.ctx, domain.UsageQuery{Scope: f.scope})
	if err != nil || len(usage.Items) != 2 || usage.Totals.Input != 42 || usage.Totals.CacheRead != 600 {
		t.Fatalf("命名改变常规用量 %+v %v", usage.Totals, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("重复命名 %d", calls.Load())
	}
}

func TestChannelNamingManualChangeFailureAndRestart(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	f := namingFixture(t, func(ctx context.Context, req domain.ChannelNamingRequest) (string, error) {
		calls.Add(1)
		switch req.Question {
		case "手改":
			close(entered)
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-release:
			}
			return "不应覆盖", nil
		case "失败":
			return "", domain.Unavailable
		case "格式":
			return "标题\n第二行", nil
		case "冲突":
			return "群", nil
		case "重启":
			return "重启后讨论", nil
		default:
			t.Error("错误来源", req.Question)
			return "", domain.Invalid
		}
	})
	active, c := quickDiscussion(t, f, "manual")
	active.message(t, domain.MessageInput{Content: "手改"}, key("manual-message"))
	select {
	case <-entered:
	case <-time.After(launchTestTimeout):
		t.Fatal("未开始改名")
	}
	for _, name := range []string{"我选的名字", "新频道"} {
		if _, err := active.s.UpdateChannel(f.ctx, active.scope, domain.ScopeUpdate{Name: &name}, key("rename-"+name)); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	scopes := []domain.Scope{active.scope}
	for _, question := range []string{"失败", "格式", "冲突"} {
		other, ch := quickDiscussion(t, f, question)
		msg := other.message(t, domain.MessageInput{Content: question}, key("send-"+question))
		waitForContextRun(t, other, other.scope, ch.DefaultChatMemberID, msg.Message.ID)
		scopes = append(scopes, other.scope)
	}
	waitForLaunchTest(t, func() bool { return calls.Load() == 4 })
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, scope := range scopes {
		channel, err := f.s.Channel(f.ctx, scope)
		if err != nil || channel.Name != "新频道" {
			t.Fatalf("手改或失败降级被覆盖 %+v %v", channel, err)
		}
		history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{})
		if err != nil || len(history.Items) != 3 {
			t.Fatalf("向会话写入了额外内容 %d %v", len(history.Items), err)
		}
	}
	f.scope.ChannelID = c.ID
	msg := f.message(t, domain.MessageInput{Content: "继续原频道"}, key("continue"))
	waitForContextRun(t, f, f.scope, c.DefaultChatMemberID, msg.Message.ID)
	other, _ := quickDiscussion(t, f, "after-restart")
	other.message(t, domain.MessageInput{Content: "重启"}, key("after-restart-message"))
	waitForLaunchTest(t, func() bool {
		channel, err := f.s.Channel(f.ctx, other.scope)
		return err == nil && channel.Name == "重启后讨论"
	})
	if calls.Load() != 5 {
		t.Fatalf("重启后命名重复 %d", calls.Load())
	}
}

func TestChannelNamingRecoversOnlyUnclaimedReplies(t *testing.T) {
	f := newFixture(t)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f, c := quickDiscussion(t, f, "interrupted")
	msg := f.message(t, domain.MessageInput{Content: "重启前的讨论"}, key("first-prompt"))
	waitForContextRun(t, f, f.scope, c.DefaultChatMemberID, msg.Message.ID)

	var calls atomic.Int32
	entered := make(chan struct{})
	f.serviceConfig.ChannelNamer = testNamer(func(ctx context.Context, req domain.ChannelNamingRequest) (string, error) {
		calls.Add(1)
		if req.Question == "完成" {
			return "新的讨论", nil
		}
		if calls.Load() == 1 {
			close(entered)
		}
		<-ctx.Done()
		return "", ctx.Err()
	})
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(launchTestTimeout):
		t.Fatal("未恢复可命名的首轮回复")
	}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	other, _ := quickDiscussion(t, f, "other")
	other.message(t, domain.MessageInput{Content: "完成"}, key("another"))
	waitForLaunchTest(t, func() bool {
		c, err := f.s.Channel(f.ctx, other.scope)
		return err == nil && c.Name == "新的讨论"
	})
	if calls.Load() != 2 {
		t.Fatalf("重复调用已领取的命名 %d", calls.Load())
	}
	if old, err := f.s.ChannelByName(f.ctx, c.ProjectID, "新频道"); err != nil || old.ID != c.ID {
		t.Fatalf("中断的命名修改了频道 %v", err)
	}
}

func TestChannelNamingDropsStaleAdministratorResults(t *testing.T) {
	started := make(chan domain.ChannelNamingRequest, 1)
	release := make(chan struct{})
	f := namingFixture(t, func(ctx context.Context, req domain.ChannelNamingRequest) (string, error) {
		if req.Question == "结束" {
			return "结束核对", nil
		}
		select {
		case started <- req:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		select {
		case <-release:
			return "旧结果" + req.Question, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	for _, change := range []string{"改选", "归档", "删除"} {
		other, c := quickDiscussion(t, f, change)
		other.message(t, domain.MessageInput{Content: change}, key("send-"+change))
		var req domain.ChannelNamingRequest
		select {
		case req = <-started:
		case <-time.After(launchTestTimeout):
			t.Fatal("命名未开始")
		}
		if req.Scope != other.scope || req.AdministratorID != c.DefaultChatMemberID {
			t.Fatal("命名请求身份错误")
		}
		var err error
		switch change {
		case "改选":
			member := other.member(t, "新管理员", domain.Permanent)
			_, err = f.s.UpdateChannel(f.ctx, other.scope, domain.ScopeUpdate{DefaultChatMemberID: &member.ID}, key("change"))
		case "归档":
			archived := true
			_, err = f.s.UpdateChannel(f.ctx, other.scope, domain.ScopeUpdate{Archived: &archived}, key("archive"))
		case "删除":
			_, err = f.s.DeleteScope(f.ctx, other.scope, domain.ScopeDeleteInput{ConfirmName: "新频道"}, key("delete"))
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := req.Bind(domain.ProviderEvent{Selection: domain.ProviderSelection{ID: "test"}}); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("发送前未复核 %s %v", change, err)
		}
		select {
		case release <- struct{}{}:
		case <-time.After(launchTestTimeout):
			t.Fatal("命名未响应")
		}
	}
	last, _ := quickDiscussion(t, f, "last")
	last.message(t, domain.MessageInput{Content: "结束"}, key("last-send"))
	waitForLaunchTest(t, func() bool {
		c, err := f.s.Channel(f.ctx, last.scope)
		return err == nil && c.Name == "结束核对"
	})
	channels, err := f.s.Channels(f.ctx, f.scope.ProjectID, domain.PageQuery{})
	if err != nil || len(channels.Items) != 4 {
		t.Fatalf("删除或回写频道错误 %v", err)
	}
	for _, c := range channels.Items {
		if strings.HasPrefix(c.Name, "旧结果") {
			t.Fatal("过期改名结果被写入", c.Name)
		}
	}
}
