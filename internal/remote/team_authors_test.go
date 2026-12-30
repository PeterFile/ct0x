package remote_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func (f groupHost) authorReply(t *testing.T, group domain.TeamGroupReceipt, path string, member domain.ID, key, content string, quote domain.ID, discussion bool) domain.Message {
	t.Helper()
	body := groupJSON(t, map[string]any{"team_host_id": f.host, "content": content, "recipient_member_ids": []domain.ID{member}, "reply_to_message_id": quote})
	var sent struct {
		Host    domain.ExecutionNodeID `json:"team_host_id"`
		Message domain.Message         `json:"message"`
	}
	raw := teamCallWithKey(t, f.writer, path+"/messages", body, key, 201)
	if json.Unmarshal([]byte(raw), &sent) != nil || sent.Host != f.host || sent.Message.ID == "" || sent.Message.Scope != group.Scope ||
		sent.Message.SenderID != domain.LocalUser || sent.Message.ReplyToMessageID != quote || len(sent.Message.RecipientMemberIDs) != 1 || sent.Message.RecipientMemberIDs[0] != member {
		t.Fatal("未确认群内原消息、收件人或引用")
	}
	var replyTo domain.ID
	if discussion {
		replyTo = sent.Message.ID
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		history, err := f.service.History(t.Context(), group.Scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 50}})
		if err != nil {
			t.Fatal(err)
		}
		for _, msg := range history.Items {
			if msg.SourceKind == domain.SourceMember && msg.Sequence > sent.Message.Sequence {
				if msg.SenderID != member || msg.Scope != group.Scope {
					t.Fatalf("%s 群内回复的作者或范围错误", key)
				}
				if msg.ReplyToMessageID != replyTo {
					t.Fatalf("%s 群内回复的引用错误", key)
				}
				runs, err := f.service.AgentRuns(t.Context(), group.Scope, member, domain.PageQuery{Limit: 5})
				if err != nil {
					t.Fatal(err)
				}
				for _, run := range runs.Items {
					if run.MemberID == member && run.State == domain.RunSucceeded && run.Trigger != nil && run.Trigger.ID == sent.Message.ID &&
						run.Reply != nil && run.Reply.ID == msg.ID && run.Reply.SenderID == member && run.Reply.ReplyToMessageID == replyTo {
						t.Logf("%s 发言人、投递与运行回执匹配，用户引用=%t，自动回复引用=%t", key, quote != "", msg.ReplyToMessageID != "")
						return msg
					}
				}
				t.Fatalf("%s 缺少原消息和自动回复对应的运行回执", key)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("未收到所选群成员的回复")
	return domain.Message{}
}

func (f groupHost) rejoinAuthor(t *testing.T) (domain.TeamGroupReceipt, string, domain.ID, domain.ID) {
	t.Helper()
	group, path := f.create(t, 3, "authors")
	team, err := f.service.Members(t.Context(), group.Scope, domain.PageQuery{})
	if err != nil || len(team.Items) != 3 {
		t.Fatal("初始名单错误")
	}
	var prior domain.ID
	for _, m := range team.Items {
		if m.BotID == f.bots[0].BotID {
			prior = m.ID
		}
	}
	if prior == "" {
		t.Fatal("初始名单没有编辑")
	}
	reply := f.authorReply(t, group, path, prior, "before", "请研究员核对原稿", "", false)
	f.authorReply(t, group, path, prior, "discussion", "请讨论一下原稿的修改意见", "", true)
	if _, err := f.service.LeaveMember(t.Context(), group.Scope, prior, domain.Mutation{Key: "leave", PayloadSHA256: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	raw := teamCall(t, f.writer, path+"/bot-group/members", groupJSON(t, f.bots[0]), 201)
	var joined domain.TeamGroupReceipt
	if json.Unmarshal([]byte(raw), &joined) != nil || joined.MemberID == "" || joined.MemberID == prior {
		t.Fatal("重入后未建立新成员身份")
	}
	f.authorReply(t, group, path, joined.MemberID, "after", "请讨论一下，请编辑接着核对，研究员可以补充", reply.ID, true)
	return group, path, prior, joined.MemberID
}

func TestTeamGroupHistoricalAuthors(t *testing.T) {
	f := newGroupHost(t, true)
	group, path, prior, current := f.rejoinAuthor(t)
	route := path + "/bot-group/members"
	teamCall(t, f.reader, route, "", 404)
	teamCall(t, f.writer, "projects/elsewhere/channels/ordinary/bot-group/members", "", 403)
	if !strings.Contains(teamCall(t, f.writer, "remote-access", "", 200), `"team_group_authors":true`) || strings.Contains(teamCall(t, f.reader, "remote-access", "", 200), "team_group_authors") {
		t.Fatal("历史作者能力越过设备授权")
	}
	visible := teamCall(t, f.writer, path+"/members", "", 200)
	if strings.Contains(visible, string(prior)) || !strings.Contains(visible, string(current)) {
		t.Fatal("活跃成员名单有误")
	}
	raw := teamCall(t, f.writer, route, "", 200)
	var history domain.Page[struct {
		domain.Scope
		TeamHostID domain.ExecutionNodeID `json:"team_host_id"`
		ID         domain.ID              `json:"id"`
		BotID      domain.ID              `json:"bot_id"`
		Name       string                 `json:"name"`
		Status     domain.MemberStatus    `json:"status"`
	}]
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&history) != nil || len(history.Items) != 4 {
		t.Fatal("作者目录缺失或包含权限配置")
	}
	found := map[domain.ID]domain.MemberStatus{}
	for _, m := range history.Items {
		if m.Scope != group.Scope || m.TeamHostID != f.host {
			t.Fatal("历史成员的来源不符")
		}
		if m.BotID == f.bots[0].BotID && m.Name == f.bots[0].Name {
			found[m.ID] = m.Status
		}
	}
	if found[prior] != domain.MemberLeft || found[current] != domain.MemberActive {
		t.Fatal("退群重入后丢失成员身份")
	}
	runs := "me/agent-runs?project_id=" + string(group.ProjectID) + "&channel_id=" + string(group.ChannelID) + "&limit=5"
	summary := teamCall(t, f.writer, runs, "", 200)
	if !strings.Contains(summary, `"member_id":"`+string(prior)+`"`) || !strings.Contains(summary, `"member_id":"`+string(current)+`"`) || !strings.Contains(summary, string(f.host)) {
		t.Fatal("运行状态未绑定原成员和主机")
	}
	if reader := teamCall(t, f.reader, runs, "", 200); strings.Contains(reader, "member_id") || strings.Contains(reader, "team_host_id") {
		t.Fatal("只读设备得到额外运行身份")
	}
	teamCall(t, f.writer, path+"/messages", groupJSON(t, map[string]any{"team_host_id": f.host, "content": "旧身份", "recipient_member_ids": []domain.ID{prior}}), 403)
	archived := true
	if _, err := f.service.UpdateChannel(t.Context(), group.Scope, domain.ScopeUpdate{Archived: &archived}, domain.Mutation{Key: "archive", PayloadSHA256: strings.Repeat("b", 64)}); err != nil {
		t.Fatal(err)
	}
	teamCall(t, f.writer, route, "", 403)
	f.revoke()
	teamCall(t, f.pairReadOnly(), route, "", 404)
}

func TestRemoteAuthorsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_REMOTE_AUTHORS_E2E") != "1" {
		t.Skip("设置 AW_RUN_REMOTE_AUTHORS_E2E=1 验证团队作者点击和切换")
	}
	f, other := newGroupHost(t, true), newGroupHost(t, true)
	f.rejoinAuthor(t)
	other.create(t, 2, "second-host")
	runTeamBrowser(t, "remote-authors", f.writer, other.writer)
	if f.driver.calls.Load() != 3 || other.driver.calls.Load() != 0 {
		t.Fatal("查看团队作者不应触发新的执行")
	}
}
