package platform_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestConversationPinRESTAndEvents(t *testing.T) {
	f := newFixture(t)
	api := libraryAPI(t, f)
	bot := f.documentBot(t, "助手")
	model := "gpt-5"
	detailed, err := f.s.SaveBot(f.ctx, "", domain.BotInput{
		Name: "小云", Role: "前端架构", ProviderID: "test", Model: &model,
		Avatar: domain.BotAvatar{Shape: "cloud", Tint: "red"},
	}, key("detailed-bot"))
	if err != nil {
		t.Fatal(err)
	}
	direct := f.directChat(t, bot, "", "私聊")
	other := sliceChannel(t, f, true)
	latest := storedSourceMessage(t, other, domain.MessageInput{Content: "最近发言"}, key("last"))
	global := f
	global.scope = domain.Scope{}
	stream, closeStream := openRunReceiptEvents(t, global, "")
	defer closeStream()
	const path = "/api/v1/conversations"
	list := func() domain.Conversations {
		t.Helper()
		return libraryResponse[domain.Conversations](t, libraryRequest(t, api, "GET", path, "", "", nil), 200)
	}
	for _, req := range []struct{ method, path string }{{"GET", path}, {"PUT", path + "/pin"}, {"POST", "/api/v1/bots/" + string(bot) + "/primary-chat"}} {
		res := libraryRequest(t, api, req.method, req.path, "denied", "agent", nil)
		if res.Code != 403 || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("非本地用户访问会话 %s %d", req.path, res.Code)
		}
	}
	for _, in := range []map[string]any{
		{"direct_chat_id": direct.ID}, {"direct_chat_id": direct.ID, "channel_id": f.scope.ChannelID, "pinned": true},
		{"channel_id": f.scope.ChannelID, "pinned": true}, {"pinned": false},
	} {
		if res := libraryRequest(t, api, "PUT", path+"/pin", "bad", "", in); res.Code != 400 {
			t.Fatalf("接受了无效置顶 %v %d", in, res.Code)
		}
	}
	before := list()
	var found bool
	for _, item := range before.Bots {
		if item.ID == detailed.ID {
			found = true
			if item.Role != "前端架构" || item.ProviderID != "test" || item.Model != model {
				t.Fatalf("本地会话索引缺少 Bot 摘要字段 %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("本地会话索引缺少新建 Bot %+v", before.Bots)
	}
	if len(before.Items) != 3 || before.Items[0].Channel == nil || before.Items[0].Channel.ID != other.scope.ChannelID ||
		before.Items[0].LastUserMessageAt == nil || !before.Items[0].LastUserMessageAt.Equal(latest.CreatedAt) || before.Items[1].DirectChatID != direct.ID {
		t.Fatalf("混排或上次发言有误 %+v", before.Items)
	}
	for _, pinned := range []bool{true, false} {
		for _, pin := range []domain.ConversationPin{{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, Pinned: &pinned}, {DirectChatID: direct.ID, Pinned: &pinned}} {
			id, kind := pin.ChannelID, domain.EventChannel
			if pin.DirectChatID != "" {
				id, kind = pin.DirectChatID, domain.EventDirectChat
			}
			for range 2 {
				got := libraryResponse[domain.ConversationPin](t, libraryRequest(t, api, "PUT", path+"/pin", string(id)+strconv.FormatBool(pinned), "", pin), 200)
				if got.Pinned == nil || *got.Pinned != pinned {
					t.Fatalf("置顶回执有误 %+v", got)
				}
			}
			event := readRunReceiptEvent(t, stream, kind, id)
			if event.ProjectID != pin.ProjectID || event.ChannelID != pin.ChannelID {
				t.Fatalf("置顶事件范围有误 %+v", event)
			}
		}
		items := list().Items
		if len(items) != 3 || items[0].Pinned || items[1].Pinned != pinned || items[2].Pinned != pinned || items[1].DirectChatID != direct.ID ||
			items[2].Channel == nil || items[2].Channel.ID != f.scope.ChannelID {
			t.Fatalf("置顶改变排序或状态错误 %+v", items)
		}
	}
}

func TestConversationPrimaryChatConcurrentOpenAndBranches(t *testing.T) {
	f := newDirectFixture(t, false, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if strings.Contains(req.Prompt, "主聊问题") {
			return "主会话的答复"
		}
		return "支线的答复"
	})
	bot := f.documentBot(t, "助手")
	src := f.documentBot(t, "来源")
	source := f.directChat(t, src, "", "原会话")
	msg := f.directSend(t, source.ID, "原会话内容")
	f.directState(t, source.ID, domain.RunSucceeded)
	branch := createChatBranch(t, f, bot, domain.BranchSource{DirectChatID: source.ID, MessageID: msg.ID}, "先开的分支")
	summary := func() domain.BotConversation {
		t.Helper()
		list, err := f.s.Conversations(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range list.Bots {
			if b.ID == bot {
				return b
			}
		}
		t.Fatal("未返回工作区助手")
		return domain.BotConversation{}
	}
	if b := summary(); b.PrimaryChatID != "" || b.LastMessage != "" || b.PrimaryUnavailable {
		t.Fatalf("分支占用了主会话 %+v", b)
	}
	var wg sync.WaitGroup
	var ids [8]domain.ID
	for i := range ids {
		wg.Go(func() {
			c, err := f.s.OpenPrimaryChat(f.ctx, bot, key("open-"+strconv.Itoa(i)))
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = c.ID
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id == branch.ID || id != ids[0] {
			t.Fatalf("并发创建了多个主会话 %v", ids)
		}
	}
	api := libraryAPI(t, f)
	path := "/api/v1/bots/" + string(bot) + "/primary-chat"
	f.directSend(t, ids[0], "主聊问题")
	f.directState(t, ids[0], domain.RunSucceeded)
	other := f.directChat(t, bot, "", "另一段")
	f.directSend(t, other.ID, "不应显示")
	f.directState(t, other.ID, domain.RunSucceeded)
	createChatBranch(t, f, bot, domain.BranchSource{DirectChatID: source.ID, MessageID: msg.ID}, "后开的分支")
	if b := summary(); b.PrimaryChatID != ids[0] || b.LastMessage != "主会话的答复" {
		t.Fatalf("主会话或最近正文有误 %+v", b)
	}
	for range 2 {
		got := libraryResponse[domain.DirectChat](t, libraryRequest(t, api, "POST", path, "open", "", struct{}{}), 200)
		if got.ID != ids[0] {
			t.Fatalf("未打开首条私聊 %+v", got)
		}
	}
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 5 {
		t.Fatalf("并发或重复打开新增会话 %d %v", len(chats.Items), err)
	}
}

func TestConversationArchivedPrimaryNeverReplaced(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "助手")
	first := f.directChat(t, bot, f.scope.ProjectID, "项目主聊")
	f.directChat(t, bot, "", "支线")
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertDirectMessage(domain.Message{ID: "msg", DirectChatID: first.ID, SenderID: bot, SourceKind: domain.SourceMember, Content: "原项目的回复", CreatedAt: time.Now().UTC()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.OpenPrimaryChat(f.ctx, bot, key("open")); err != nil {
		t.Fatal(err)
	}
	for _, archived := range []bool{true, false} {
		if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key(strconv.FormatBool(archived))); err != nil {
			t.Fatal(err)
		}
		list, err := f.s.Conversations(f.ctx)
		if err != nil || len(list.Bots) != 1 {
			t.Fatalf("读取项目主聊失败 %+v %v", list, err)
		}
		b := list.Bots[0]
		if archived && (!b.PrimaryUnavailable || b.PrimaryChatID != "" || b.LastMessage != "" || len(list.Items) != 2) {
			t.Fatalf("泄露归档主聊或丢失归档频道 %+v", list)
		}
		for _, idem := range []string{"open", "another"} {
			chat, err := f.s.OpenPrimaryChat(f.ctx, bot, key(idem))
			if archived && !errors.Is(err, domain.NotFound) || !archived && (err != nil || b.PrimaryChatID != first.ID || b.LastMessage != "原项目的回复" || chat.ID != first.ID) {
				t.Fatalf("主聊被替换或重放绕过权限 %+v %v", chat, err)
			}
		}
	}
}
