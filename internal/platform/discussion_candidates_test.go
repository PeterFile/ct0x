package platform_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestDiscussionCandidatesInCurrentAndResumedChat(t *testing.T) {
	f := newFixtureWithRouter(t, testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
		t.Error("有默认接话人时不应再调用路由模型")
		return routeproposal.Proposal{}, domain.Unavailable
	}), "")
	add := func(name, role, provider string, skills ...string) domain.Member {
		t.Helper()
		m, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
			Name: name, Role: role, ProviderID: provider, Skills: skills,
		}, key(name))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	lead := add("小林", "技术负责人", "test")
	tech := add("云", "后端，负责内存管理", "test", "Go", "性能分析")
	design := add("简", "系统架构", "test", "进程隔离")
	marketing := add("汀", "品牌营销", "test", "活动推广")
	offline := add("岚", "测试", "absent", "负载测试")
	setChatDefault(t, f, lead.ID, "default")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	ask := func(text string, member domain.Member, targets ...domain.ID) (domain.RunRequest, domain.AgentRun) {
		t.Helper()
		m := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: targets}, key(text))
		req := nextRun(t, f.p)
		return req, waitForContextRun(t, f, f.scope, member.ID, m.Message.ID)
	}
	type card struct {
		ID         domain.ID
		Name       string
		Role       string
		Discussion *struct {
			Available  *bool
			Skills     []string
			LatestPost *struct {
				ID      domain.ID
				At      time.Time
				Excerpt string
			} `json:"latest_post"`
		}
	}
	cards := func(req domain.RunRequest) map[domain.ID]card {
		t.Helper()
		var packet struct {
			Teammates []card
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		out := make(map[domain.ID]card)
		for _, item := range packet.Teammates {
			out[item.ID] = item
		}
		for _, member := range []domain.Member{tech, design, marketing, offline} {
			got := out[member.ID]
			if got.Name != member.Name || got.Role != member.Role || got.Discussion == nil ||
				got.Discussion.Available == nil || *got.Discussion.Available != (member.ID != offline.ID) || !slices.Equal(got.Discussion.Skills, member.Skills) {
				t.Fatalf("讨论候选人资料不符 %s %+v", member.Name, got)
			}
		}
		if len(packet.Teammates) != 4 {
			t.Fatalf("接话人应看到其余四名成员，得到 %d 人", len(packet.Teammates))
		}
		return out
	}
	_, latest := ask("品牌推广准备做什么？", marketing, marketing.ID)
	first, _ := ask("你们讨论一下当前项目的技术栈", lead)
	if prompt := readTurn(t, first).Instructions; !strings.Contains(prompt, "expertise over recent activity") || !strings.Contains(prompt, "five people counting yourself") {
		t.Error("按专业相关性优先选人，自动讨论含发起人最多五人")
	}
	initial := cards(first)
	post := initial[marketing.ID].Discussion.LatestPost
	if post == nil || latest.Reply == nil || post.ID != latest.Reply.ID || !post.At.Equal(latest.Reply.CreatedAt) || post.Excerpt != latest.Reply.Content ||
		initial[tech.ID].Discussion.LatestPost != nil {
		t.Fatal("接话人应能区分近期发言与尚未发言的成员")
	}
	_, recent := ask("内存管理的主要问题是什么？", tech, tech.ID)
	design.Skills = []string{"性能剖析"}
	if _, err := f.s.SaveMember(f.ctx, f.scope, design.ID, design.MemberInput, key("edit")); err != nil {
		t.Fatal(err)
	}
	second, _ := ask("大家一起讨论一下进程管理", lead)
	updated := cards(second)
	post = updated[tech.ID].Discussion.LatestPost
	if post == nil || recent.Reply == nil || post.ID != recent.Reply.ID || updated[marketing.ID].Discussion.LatestPost == nil ||
		first.NativeSessionID != "" || second.NativeSessionID == "" || second.SessionID != first.SessionID {
		t.Fatal("续接会话时未刷新候选资料或丢失上次已送达的公开参与记录")
	}
	ordinary, _ := ask("今天有什么进展？", lead)
	if strings.Contains(ordinary.Prompt, `"discussion":`) {
		t.Fatal("普通聊天不应重复携带讨论候选资料")
	}
}
