package platform_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestForwardQuestionPublishesOnlyTheRequestedAnswer(t *testing.T) {
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), directProjectRoot(t))
	api := libraryAPI(t, f)
	lead := f.member(t, "天然", domain.Permanent)
	peer := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, lead.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	const text = "这两个名字里，我想听听科技本人的选择。"
	source := f.message(t, domain.MessageInput{Content: text}, key("topic")).Message
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
	var packet struct{ Teammates []contextpack.Teammate }
	if err := json.Unmarshal([]byte(run.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if len(packet.Teammates) != 1 || packet.Teammates[0].Name != peer.Name || packet.Teammates[0].ID != peer.ID {
		t.Fatal("接话人无法从本轮 teammates 确定收件人")
	}
	tools := checkPromptTools(t, f, run.id, run.request)
	turn := readTurn(t, run.request)
	if !turn.CanForward {
		t.Fatal("单条未指定收件人的原话没有开放静默转交")
	}
	instructions := run.request.SystemPrompt + turn.Instructions
	for _, name := range []domain.ToolName{domain.ToolListMembers, domain.ToolSendMessage, domain.ToolReadHistory, domain.ToolChannelTodos, domain.ToolCoordinateTask, domain.ToolCreateMember, domain.ToolCreateTask} {
		if !slices.Contains(tools, name) || strings.Contains(instructions, string(name)) || strings.Count(run.request.Prompt, string(name)) != 1 {
			t.Errorf("聊天工具 %s 应只在本轮名单出现一次", name)
		}
	}
	for _, hint := range []string{
		"unique match in teammates", "only for missing details", "@mention",
		"can_forward is true", "silently forward", "stop on delivery", "joint discussion",
	} {
		if !strings.Contains(instructions, hint) {
			t.Errorf("接话人缺少转交规则 %q", hint)
		}
	}
	for _, param := range []string{"forward_question", "recipient_member_ids", "as_reply", "content=", "source_message_id", "handoff_files"} {
		if strings.Contains(instructions, param) {
			t.Errorf("系统提示重复携带工具参数 %q", param)
		}
	}
	in := map[string]any{"idempotency_key": "forward", "forward_question": true, "content": "", "recipient_member_ids": []domain.ID{packet.Teammates[0].ID}}
	sent, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, in)
	if err != nil {
		t.Fatal(err)
	}
	if sent.Message.ID != source.ID || sent.Message.Content != text || len(sent.Deliveries) != 1 || sent.Deliveries[0].MessageID != source.ID || sent.Deliveries[0].RecipientMemberID != peer.ID {
		t.Fatalf("转交未绑定原问题和指定成员 %+v", sent)
	}
	retry, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, in)
	if err != nil || len(retry.Deliveries) != 1 || retry.Deliveries[0].ID != sent.Deliveries[0].ID {
		t.Fatalf("重试未返回原投递 %v", err)
	}
	if _, err := budgetedDiscussionPost(f, run.id, "post", "已送达"); err == nil {
		t.Fatal("转交后又发了一条消息")
	}
	const recap = "我已经把问题定向转给科技了。"
	bus := f.s.Events().(*coordination.Events)
	bus.PublishLiveActivity(f.scope, run.id.TurnID, lead.ID, domain.ProviderActivity{Phase: domain.LiveResponding, Text: recap})
	for _, frame := range bus.LiveActivityFrames(f.scope, nil) {
		if frame.TurnID == run.id.TurnID && frame.Text != "" {
			t.Fatalf("转述出现在实时消息 %q", frame.Text)
		}
	}
	run.finish <- recap
	recipient := takeBudgetedDiscussionRuns(t, ready, f.scope, peer)[peer.ID]
	if !strings.Contains(recipient.request.Prompt, text) || strings.Contains(recipient.request.Prompt, recap) {
		t.Fatal("目标未收到用户原话或收到了转述")
	}
	checkDirectAnswerPrompt(t, recipient.request)
	recipient.finish <- "我选页间。"
	first := waitForContextRun(t, f, f.scope, lead.ID, source.ID)
	if first.Reply != nil || first.ReplyMessageID != "" || first.Receipt == nil || first.Receipt.Text != "" {
		t.Fatal("将原话或转述误记为接话人答复")
	}
	answer := waitForContextRun(t, f, f.scope, peer.ID, source.ID)
	if answer.Reply == nil || answer.Reply.ReplyToMessageID != source.ID || answer.Reply.QuoteExcerpt != text {
		t.Fatal("没有引用用户原话")
	}
	inbox, err := f.s.InboxMessages(f.ctx, f.scope, "", false, domain.PageQuery{})
	if err != nil || len(inbox.Items) != 1 || inbox.Items[0].ID != answer.ReplyMessageID {
		t.Fatalf("转交产生了额外未读消息 %+v %v", inbox, err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		delivered, err := r.TurnPassedToPeer(first.Turn)
		if err != nil {
			return err
		}
		usage, err := r.RootBudgetUsage(f.scope, source.ID, domain.LocalUser, peer.ID, time.Now())
		if !delivered || usage.DirectedWakeups != 1 {
			t.Errorf("缺少转交记录或重复计入预算 %+v", usage)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 2 || history.Items[0].ID != answer.ReplyMessageID || history.Items[1].ID != source.ID {
		t.Fatalf("出现额外发言 %+v %v", history, err)
	}
}

func TestForwardQuestionRejectsIneligibleTransfersWithoutSilencingReplies(t *testing.T) {
	for _, scenario := range []string{"explicit", "discussion", "with peer", "not named", "same name", "excluded", "replaced", "batch", "steer", "already spoke", "invalid arguments"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			var driver *steerFixtureProvider
			if scenario == "steer" {
				driver = &steerFixtureProvider{testProvider: f.p, inbox: make(chan domain.SteerRequest, 1),
					receipt: domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: fixtureSteerTarget.NativeTurnID}}
				service, err := platform.New(f.serviceConfig, f.db, driver)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = service.Close() })
				f.s = service
			}
			api := libraryAPI(t, f)
			lead := f.member(t, "天然", domain.Permanent)
			peer := f.member(t, "科技", domain.Permanent)
			setChatDefault(t, f, lead.ID, "lead")
			ready := budgetedDiscussionProvider(f)
			in := domain.MessageInput{Content: "这个问题还是想听听科技的看法"}
			switch scenario {
			case "explicit":
				in.RecipientMemberIDs = []domain.ID{lead.ID}
			case "discussion":
				in.Content = "你们两个和科技一起讨论"
			case "with peer":
				in.Content = "你和科技讨论一下，定个名字"
			case "not named":
				in.Content = "这个问题你怎么看？"
			case "same name":
				if _, err := f.s.SaveMember(f.ctx, f.scope, "", peer.MemberInput, key("duplicate")); err != nil {
					t.Fatal(err)
				}
			case "excluded":
				if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{AllowedWorkerIDs: []domain.ID{lead.ID}}, key("restrict")); err != nil {
					t.Fatal(err)
				}
			}
			source := f.message(t, in, key("topic"))
			if scenario == "batch" {
				second := f.message(t, domain.MessageInput{Content: "还有一个细节也请你确认。"}, key("extra"))
				for _, msg := range []domain.MessageResult{source, second} {
					if _, err := f.completeFixtureRoute(f.ctx, msg); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			run := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
			switch scenario {
			case "steer":
				driver.active.Store(&run.request)
				msg := f.message(t, domain.MessageInput{Content: "你自己也补充一下。", SteerTurnID: run.id.TurnID}, key("steer"))
				waitFor(t, func() bool {
					history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: msg.Message.ID})
					return err == nil && len(history.Items) == 1 && history.Items[0].Route != nil && history.Items[0].Route.SteerState == domain.SteerStateAccepted
				})
			case "replaced":
				setChatDefault(t, f, peer.ID, "replace")
			case "already spoke":
				mustBudgetedDiscussionPost(t, f, run, "public", "我喜欢页间。")
			case "batch":
				if !strings.Contains(run.request.Prompt, "还有一个细节") {
					t.Fatal("未合并两条输入")
				}
			}
			reject := func(args map[string]any) {
				t.Helper()
				input := map[string]any{"idempotency_key": "forward", "forward_question": true, "content": "", "recipient_member_ids": []domain.ID{peer.ID}}
				for k, v := range args {
					input[k] = v
				}
				res := libraryRequest(t, api, http.MethodPost, domain.MemberMCPPath, "", run.request.MCPToken, map[string]any{
					"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": domain.ToolSendMessage, "arguments": input},
				})
				wire := libraryResponse[struct {
					Error  struct{ Code int }     `json:"error"`
					Result struct{ IsError bool } `json:"result"`
				}](t, res, http.StatusOK)
				if wire.Error.Code != -32602 && !wire.Result.IsError {
					t.Fatal("误转交")
				}
			}
			if scenario == "invalid arguments" {
				reject(map[string]any{"as_reply": true})
				reject(map[string]any{"content": "这是一条发言"})
				reject(map[string]any{"reply_to_message_id": "other"})
				reject(map[string]any{"recipient_member_ids": []domain.ID{lead.ID, peer.ID}})
			} else {
				reject(nil)
			}
			const answer = "请明确选一位成员。"
			run.finish <- answer
			got := waitForContextRun(t, f, f.scope, lead.ID, source.Message.ID)
			if got.Reply == nil || got.Reply.Content != answer {
				t.Fatal("失败后丢失了正常答复")
			}
			original := routeMessage(t, f, source.Message.ID, domain.MessageRouteResolved)
			if len(original.Route.RecipientMemberIDs) != 1 || original.Route.RecipientMemberIDs[0] != lead.ID {
				t.Fatal("拒绝转交后仍然投递")
			}
		})
	}
}
