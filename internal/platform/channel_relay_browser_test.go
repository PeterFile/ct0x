package platform_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestChannelRelayBrowser(t *testing.T) {
	evidence := os.Getenv("AW_CHANNEL_E2E_EVIDENCE")
	if os.Getenv("AW_RUN_LIVE_CHAT_E2E") != "1" {
		t.Skip("set AW_RUN_LIVE_CHAT_E2E=1 to run the local Chromium flow")
	}
	if evidence == "" {
		evidence = t.TempDir()
	}
	var routed atomic.Int32
	f := newFixtureWithRouter(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		routed.Add(1)
		return fixtureDiscussion(ctx, req)
	}), "")
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		result, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolListMembers, Input: domain.ToolPage{}})
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		var input struct {
			Pending []domain.Message `json:"pending"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &input); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if len(input.Pending) != 1 {
			return domain.ExecutionReceipt{}, domain.Invalid
		}
		prompt := input.Pending[0].Content
		target := "codex"
		if prompt == "请联系离线成员" {
			target = "离线成员"
		}
		var recipient domain.ID
		for _, m := range result.(domain.Page[domain.Member]).Items {
			if m.Name == target {
				recipient = m.ID
			}
		}
		if recipient == "" {
			return domain.ExecutionReceipt{}, domain.NotFound
		}
		text := ""
		if prompt == "你们讨论一下当前项目的技术栈" {
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveResponding, Text: "我去问问队友。"}}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			if _, err := budgetedDiscussionPost(f, id, "opinion", "我建议保持轻量，你怎么看？", recipient); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			text = "我已经发给队友了，等他补充。"
		} else if prompt == "我建议保持轻量，你怎么看？" {
			text = "我来回应。<opinion>我倾向保留框架，先验证兼容性。</opinion>"
		} else if prompt == "你们私下讨论一下存储方案，只告诉我最终结论" {
			if _, err := budgetedDiscussionPost(f, id, "private", "独立进程能隔离故障。", recipient); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			text = "已邀请成员。"
		} else if prompt == "独立进程能隔离故障。" {
			text = "额外进程会增加本机开销。"
		} else if prompt == "额外进程会增加本机开销。" {
			text = "建议继续使用 SQLite，减少跨进程开销。"
		} else if id.MemberID == recipient {
			text = "我能帮助团队编写和检查代码。"
			if prompt == "现在谁接话" {
				text = "接话人已变更。"
			}
		} else {
			invitation, err := budgetedDiscussionPost(f, id, "relay", "请你本人回答这个问题。", recipient)
			if err != nil {
				if !errors.Is(err, domain.Forbidden) || target != "离线成员" {
					t.Errorf("意外拒绝 %v", err)
				}
				text = "联系未成功。"
			} else {
				if len(invitation.Deliveries) != 1 || invitation.Deliveries[0].RecipientMemberID != recipient {
					t.Error("定向投递不唯一")
				}
				repeat, err := budgetedDiscussionPost(f, id, "relay", "请你本人回答这个问题。", recipient)
				if err != nil || repeat.Message.ID != invitation.Message.ID {
					t.Errorf("重试创建了新消息 %v", err)
				}
			}
		}
		end := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: text, Process: process, AcceptedAt: &at, FinishedAt: &end}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "channel-relay")
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("浏览器验收失败 %v\n%s", err, output)
	}
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var messages, deliveries, wakes, tasks, policies, quotes int
	err = db.QueryRow(`SELECT count(*), (SELECT count(*) FROM deliveries), (SELECT count(*) FROM wakeups),
   (SELECT count(*) FROM tasks), (SELECT count(*) FROM channel_policies),
   count(*) FILTER(WHERE m.content='我能帮助团队编写和检查代码。' AND u.content='让 codex 自己介绍一下' AND a.name='codex')
   FROM messages m LEFT JOIN messages u ON u.id=m.reply_to_message_id LEFT JOIN channel_members a ON m.sender_id=a.id`).Scan(&messages, &deliveries, &wakes, &tasks, &policies, &quotes)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("messages=%d deliveries=%d wakes=%d tasks=%d policies=%d repliesWithRootQuote=%d router=%d", messages, deliveries, wakes, tasks, policies, quotes, routed.Load())
	if messages != 14 || deliveries != 8 || wakes != 8 || tasks != 0 || policies != 0 || quotes != 1 || routed.Load() != 0 {
		t.Fatal("定向讨论记录不符")
	}
}
