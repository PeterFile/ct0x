package platform

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectLookupOnlyCompleteQuestion(t *testing.T) {
	bots := []domain.BotRosterEntry{
		{ID: "leader", Name: "总管"}, {ID: "round", Name: "小圆"}, {ID: "prefix", Name: "小圆助理"},
		{ID: "upper", Name: "QA Lead"}, {ID: "lower", Name: "qa Lead"}, {ID: "suffix", Name: "向导吗"},
		{ID: "plain", Name: "小王"}, {ID: "tail", Name: "零零九十九"}, {ID: "whole", Name: "和平"},
	}
	for _, tt := range []struct{ text, want string }{
		{"我能找到小圆吗", "round"},
		{"你可以找到小圆吗？", "round"},
		{"可以找到小圆助理吗", "prefix"},
		{"能找到小圆工作室吗", "missing"},
		{"可以找到秘密专员吗", "missing"},
		{"我能找到总管吗", "leader"},
		{"能找到没这个人吗", "missing"},
		{"能找到 @小圆 吗？", "round"},
		{"能找到 QA Lead 吗？", "upper"},
		{"我能找到 qa lead 吗", "ambiguous"},
		{"你能找到 qa Lead 吗", "lower"},
		{"我能找到零零九十九吗", "tail"},
		{"能找到财务审批人吗", "missing"},
		{"转述一下“你能找到小圆吗”", ""},
		{"你能找到小圆吗？把我的资料交给她", ""},
		{"让小圆帮我审校", ""},
		{"发给小圆：我能找到小圆吗", ""},
		{"我能找到向导吗吗？", "suffix"},
		{"我可以找到小王吗", "plain"},
		{"能找到小圆和小王吗", ""},
		{"我能找到和平吗", "whole"},
		{"我能找到和平和小王吗", ""},
		{"我能找到小和吗", "missing"},
		{"我能找到和美吗", "missing"},
		{"我能找到与君吗", "missing"},
		{"我能找到\x60小圆\x60吗", ""},
		{"你能找到“小圆”吗", ""},
		{"你可以找到小圆吗\n我能找到小王吗", ""},
		{"> 我能找到小圆吗", ""},
		{"能找到[小圆](https://example.org)吗", ""},
	} {
		got := ""
		if name := directLookupName(tt.text); name != "" {
			match := matchDirectBot(name, bots)
			got = string(match.State)
			if match.State == domain.LookupFound {
				got = string(match.BotID)
			}
		}
		if got != tt.want {
			t.Errorf("%q 得到 %q，应为 %q", tt.text, got, tt.want)
		}
	}
}

func TestDirectLookupRejectsDerivedInput(t *testing.T) {
	s := new(Service)
	chat := domain.DirectChat{ID: "chat", OwnerID: domain.LocalUser}
	original := domain.Message{Content: "你可以找到小圆吗？", SenderID: domain.LocalUser, SourceKind: domain.SourceUser, DirectChatID: chat.ID}
	for _, tt := range []struct {
		origin domain.DirectInputOrigin
		branch *domain.ChatBranch
		reply  domain.ID
		files  []domain.ID
		denied bool
	}{
		{origin: domain.DirectRemoteInput, denied: true},
		{origin: domain.DirectScheduledInput},
		{origin: domain.DirectUnverifiedInput, denied: true},
		{origin: domain.DirectLocalInput, branch: &domain.ChatBranch{}, denied: true},
		{origin: domain.DirectLocalInput, reply: "quoted"},
		{origin: domain.DirectLocalInput, files: []domain.ID{"file"}},
	} {
		chat.Branch = tt.branch
		in := domain.DirectMessageInput{Content: original.Content, LocalInput: true, ReplyToMessageID: tt.reply, AttachmentIDs: tt.files}
		if handled, err := s.recordDirectLookup(nil, chat, original, tt.origin, in); handled || (err != nil) != tt.denied {
			t.Fatal("非独立本机输入误开查询或改变已有执行路径", tt.origin, err)
		}
	}
}
