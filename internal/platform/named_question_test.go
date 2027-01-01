package platform_test

import (
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func checkDirectAnswerPrompt(t *testing.T, req domain.RunRequest) {
	t.Helper()
	if prompt := readTurn(t, req).Instructions; !strings.Contains(prompt, "original question yourself") || strings.Contains(prompt, "last point") || strings.Contains(prompt, "<opinion>") {
		t.Error("点名提问应由本人答复，不应视作队友讨论")
	}
}

func TestNamedQuestionOnlyWakesAddressee(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "天然", domain.Permanent)
	target := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, lead.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for i, question := range []string{
		"科技你觉得这个项目怎么样", "科技， 你觉得这个项目要换个名字的话换成什么比较好", "请让科技本人回答一下",
		"科技，你觉得内存管理可以怎么优化？", "科技，你能说说内存怎么降吗？", "科技，你准备怎么推广这个工具？",
		"请问科技：您会先查哪一项", "科技, 你遇到过这种情况吗", "科技，你会怎样理解“大家一起讨论”这条建议？",
	} {
		in := domain.MessageInput{Content: question}
		source := f.message(t, in, key(question)).Message
		got := routeMessage(t, f, source.ID, domain.MessageRouteResolved)
		if !slices.Equal(got.Route.RecipientMemberIDs, []domain.ID{target.ID}) {
			t.Fatalf("unexpected route for %q: %v, went to default: %t", question, got.Route, slices.Contains(got.Route.RecipientMemberIDs, lead.ID))
		}
		if replay := f.message(t, in, key(question)); replay.Message.ID != source.ID {
			t.Fatal("retry created another question")
		}
		reply := takeBudgetedDiscussionRuns(t, ready, f.scope, target)[target.ID]
		checkPromptTools(t, f, reply.id, reply.request)
		if !strings.Contains(reply.request.Prompt, question) {
			t.Fatal("original question missing from target's turn")
		}
		checkDirectAnswerPrompt(t, reply.request)
		reply.finish <- "我选页间。"
		waitFor(t, func() bool {
			history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
			if err != nil || len(history.Items) != 2*(i+1) {
				return false
			}
			return slices.ContainsFunc(history.Items, func(m domain.Message) bool {
				return m.SenderID == target.ID && m.Content == "我选页间。" && m.ReplyToMessageID == source.ID && m.QuoteExcerpt == question
			})
		})
	}
}

func TestNamedQuestionDoesNotGuessOrOverride(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "天然", domain.Permanent)
	target := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, lead.ID, "lead")
	check := func(in domain.MessageInput, want domain.ID) {
		t.Helper()
		result, err := f.completeFixtureRoute(f.ctx, f.message(t, in, key(in.Content)))
		if err != nil {
			t.Fatal(err)
		}
		route := result.Message.Route
		if want == "" {
			if route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 || route.Detail == "" {
				t.Fatalf("unexpected redirect %q: %+v", in.Content, route)
			}
		} else if !slices.Equal(route.RecipientMemberIDs, []domain.ID{want}) {
			t.Fatalf("unexpected recipient %q: %+v", in.Content, route)
		}
	}
	for _, text := range []string{
		"你们两个自己讨论一下确定一个比较合适的名字", "科技，你觉得你们两个可以一起讨论吗？", "科技行业的项目怎么样？",
		"科技你怎么看，天然你呢？", "请让科技回答，天然再补充", "“科技你觉得这个项目怎么样”是之前的问题", "让科技和天然一起商量一下",
		"科技，你们会怎么优化？", "科技，你能和天然一起讨论怎么处理吗？", "科技，你觉得内存够吗？天然，你会怎么测？",
		"科技，你先等我确认后再执行", "科技，你之前问过“要怎么优化？”", "上次说的‘科技，你能说说内存怎么降吗？’只是示例",
		"新同事，你准备怎么推广？", "科技，你能和天然探讨一下这个问题吗？",
	} {
		check(domain.MessageInput{Content: text}, lead.ID)
	}
	check(domain.MessageInput{Content: "科技你觉得这个项目怎么样", RecipientMemberIDs: []domain.ID{lead.ID}}, lead.ID)
	check(domain.MessageInput{Content: "科技，你会怎么选？", RecipientMemberIDs: []domain.ID{lead.ID}}, lead.ID)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{AllowedWorkerIDs: []domain.ID{lead.ID}}, key("restrict")); err != nil {
		t.Fatal(err)
	}
	check(domain.MessageInput{Content: "科技，你怎么看？"}, "")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{}, key("unrestrict")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveMember(f.ctx, f.scope, "", target.MemberInput, key("twin")); err != nil {
		t.Fatal(err)
	}
	check(domain.MessageInput{Content: "科技，你的看法呢？"}, "")
	check(domain.MessageInput{Content: "科技，你准备怎么推广这个工具？"}, "")
}

func TestNamedQuestionKeepsIdentityUntilExplicitReroute(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "天然", domain.Permanent)
	target := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, lead.ID, "lead")
	source := f.message(t, domain.MessageInput{Content: "请问科技，你怎么看？"}, key("question"))
	if _, err := f.s.LeaveMember(f.ctx, f.scope, target.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	replacement, err := f.s.SaveMember(f.ctx, f.scope, "", target.MemberInput, key("replacement"))
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"", "retry", "choose"} {
		if change != "" {
			input := domain.RerouteMessageInput{}
			if change == "choose" {
				input.RecipientMemberIDs = []domain.ID{replacement.ID}
			}
			if _, err := f.s.RerouteMessage(f.ctx, f.scope, source.Message.ID, input, key(change)); err != nil {
				t.Fatal(err)
			}
		}
		result, err := f.completeFixtureRoute(f.ctx, source)
		if err != nil {
			t.Fatal(err)
		}
		route := result.Message.Route
		if change == "choose" {
			if !slices.Equal(route.RecipientMemberIDs, []domain.ID{replacement.ID}) {
				t.Fatalf("explicit reroute failed: %+v", route)
			}
		} else if route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 {
			t.Fatalf("redirected to another member: %+v", route)
		}
	}
}

func TestNamedQuestionAfterRecruitment(t *testing.T) {
	for _, scenario := range []string{"single", "multiple", "intervening", "explicit"} {
		t.Run(scenario, discussionWithClock(func(t *testing.T) {
			f := newFixture(t)
			lead := f.member(t, "王五", domain.Permanent)
			setChatDefault(t, f, lead.ID, "lead")
			ready := budgetedDiscussionProvider(f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			source := f.message(t, domain.MessageInput{Content: "现在创建一位前端成员"}, key("recruit")).Message
			run := takeDispatchedDiscussionRuns(t, f, ready, lead)[lead.ID]
			create := func(name string) domain.Member {
				in := domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: name}, Name: name, Role: name + "开发"}
				out, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: domain.ToolCreateMember, Input: in, PayloadSHA256: key(name).PayloadSHA256})
				if err != nil {
					t.Fatal(err)
				}
				return out.(domain.Member)
			}
			peer := create("前端")
			if scenario == "multiple" {
				create("后端")
			}
			run.finish <- "已创建。"
			waitForContextRun(t, f, f.scope, lead.ID, source.ID)
			in := domain.MessageInput{Content: "让它介绍一下自己"}
			if scenario == "explicit" {
				in.RecipientMemberIDs = []domain.ID{lead.ID}
			}
			if scenario == "intervening" {
				other := f.message(t, domain.MessageInput{Content: "现在聊聊新项目"}, key("other")).Message
				next := takeDispatchedDiscussionRuns(t, f, ready, lead)[lead.ID]
				next.finish <- "好的。"
				waitForContextRun(t, f, f.scope, lead.ID, other.ID)
			}
			question := f.message(t, in, key("intro")).Message
			got := routeMessage(t, f, question.ID, domain.MessageRouteResolved)
			want := lead
			if scenario == "single" {
				want = peer
			}
			if !slices.Equal(got.Route.RecipientMemberIDs, []domain.ID{want.ID}) {
				t.Fatalf("自我介绍投递错误 %+v", got.Route)
			}
			reply := takeDispatchedDiscussionRuns(t, f, ready, want)[want.ID]
			if scenario == "single" {
				checkDirectAnswerPrompt(t, reply.request)
			}
			reply.finish <- "我是" + want.Name
			waitForContextRun(t, f, f.scope, want.ID, question.ID)
		}))
	}
}
