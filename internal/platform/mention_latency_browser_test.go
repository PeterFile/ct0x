package platform_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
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

type timedMentionService struct {
	domain.Service
	t *testing.T
}

func (m timedMentionService) SendMessage(ctx context.Context, scope domain.Scope, in domain.MessageInput, mutation domain.Mutation) (domain.MessageResult, error) {
	start := time.Now()
	result, err := m.Service.SendMessage(ctx, scope, in, mutation)
	m.t.Logf("SendMessage message=%s start_us=%d end_us=%d error=%v", result.Message.ID, start.UnixMicro(), time.Now().UnixMicro(), err)
	return result, err
}

type mentionPresentation struct {
	Message   domain.ID
	Turn      domain.ID
	Reply     domain.ID
	SentMS    float64
	EventMS   float64
	VisibleMS float64
}

func (p mentionPresentation) report(t *testing.T, f fixture, started, first time.Time, resumed bool) error {
	return f.db.View(f.ctx, func(r domain.Reader) error {
		route, err := r.LatestMessageDispatch(f.scope, p.Message)
		if err != nil {
			return err
		}
		turn, err := r.Turn(p.Turn)
		if err != nil {
			return err
		}
		delivery, err := r.Delivery(f.scope, turn.DeliveryID)
		if err != nil {
			return err
		}
		if route.Input == nil || route.CompletedAt == nil || route.State != "routed" || route.Attempts != 0 {
			return domain.Conflict
		}
		if delivery.MessageID != p.Message {
			invitation, err := r.Message(f.scope, delivery.MessageID)
			if err != nil {
				return err
			}
			if invitation.ReplyToMessageID != p.Message || invitation.SenderID != route.MemberID || route.RouteKind != "channel_default" ||
				p.Reply == "" || turn.ReplyMessageID != p.Reply || turn.State != domain.RunSucceeded {
				return domain.Conflict
			}
		} else if route.RouteKind != "explicit" || route.DeliveryID != delivery.ID || p.Reply != "" {
			return domain.Conflict
		}
		elapsed := func(at time.Time) float64 { return float64(at.UnixMicro())/1000 - p.SentMS }
		t.Logf("sample route=%s quoted=%t message=%s turn=%s resumed=%t sent_ms=%.3f routed_ms=%.3f queued_ms=%.3f claimed_ms=%.3f runner_ms=%.3f first_ms=%.3f event_ms=%.3f visible_ms=%.3f",
			route.RouteKind, route.Input.ReplyToMessageID != "", p.Message, p.Turn, resumed, p.SentMS, elapsed(*route.CompletedAt),
			elapsed(delivery.CreatedAt), elapsed(turn.CreatedAt), elapsed(started), elapsed(first), p.EventMS-p.SentMS, p.VisibleMS-p.SentMS)
		return nil
	})
}

func TestMentionLatencyBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_MENTION_LATENCY") != "1" {
		t.Skip("设置 AW_RUN_MENTION_LATENCY=1 测量 Chromium 中的首段正文")
	}
	var routes atomic.Int32
	f := newFixtureWithRouter(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		routes.Add(1)
		return fixtureDiscussion(ctx, req)
	}), "")
	admin := f.member(t, "Yangjian", domain.Permanent)
	target := f.member(t, "codex", domain.Permanent)
	setChatDefault(t, f, admin.ID, "choose-admin")
	if _, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "离线成员", Role: "协作", ProviderID: "offline", Lifecycle: domain.Permanent}, key("offline")); err != nil {
		t.Fatal(err)
	}

	visible := make(chan mentionPresentation, 1)
	var forwarding atomic.Bool
	type relaySample struct {
		turn           domain.ID
		started, first time.Time
		resumed        bool
	}
	relay := make(chan relaySample, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		result := domain.ExecutionReceipt{Process: process, NativeSessionID: "fixed", AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: result.NativeSessionID}); err != nil {
			return result, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return result, err
		}
		switch id.MemberID {
		case admin.ID:
			forwarding.Store(true)
			invitation, err := budgetedDiscussionPost(f, id, "relay", "请你自己回答", target.ID)
			if err != nil || len(invitation.Deliveries) != 1 || invitation.Deliveries[0].RecipientMemberID != target.ID {
				t.Errorf("管理员转问失败 %v", err)
				return result, domain.Unavailable
			}
			t.Logf("relay turn=%s runner_us=%d invitation=%s", id.TurnID, at.UnixMicro(), invitation.Message.ID)
		case target.ID:
			result.Text = "我是codex"
			event := domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: result.Text, Phase: domain.LiveResponding}}
			first := time.Now()
			if err := emit(event); err != nil {
				return result, err
			}
			if forwarding.Swap(false) {
				relay <- relaySample{id.TurnID, at, first, req.NativeSessionID != ""}
				break
			}
			select {
			case screen := <-visible:
				if screen.Turn != id.TurnID || screen.Message == "" || screen.SentMS <= 0 || screen.EventMS <= screen.SentMS || screen.VisibleMS < screen.EventMS {
					t.Error("首段正文与当前运行不符")
				} else if err := screen.report(t, f, at, first, req.NativeSessionID != ""); err != nil {
					t.Errorf("无法核对消息投递 %v", err)
				}
			case <-ctx.Done():
				return result, ctx.Err()
			}
		default:
			t.Error("唤醒了其他成员")
			return result, domain.Forbidden
		}
		end := time.Now().UTC()
		result.State, result.FinishedAt = domain.RunSucceeded, &end
		return result, nil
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
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, timedMentionService{f.s, t}, assets)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", server.Handler)
	mux.HandleFunc("POST /__fixture/visible", func(w http.ResponseWriter, r *http.Request) {
		var sample mentionPresentation
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&sample); err != nil {
			http.Error(w, "无效的绘制记录", http.StatusBadRequest)
			return
		}
		if sample.Reply != "" {
			select {
			case step := <-relay:
				sample.Turn = step.turn
				if sample.Message == "" || sample.SentMS <= 0 || sample.EventMS <= sample.SentMS || sample.VisibleMS < sample.EventMS ||
					sample.report(t, f, step.started, step.first, step.resumed) != nil {
					http.Error(w, "转问和正式回复的绘制记录不符", http.StatusConflict)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			default:
				http.Error(w, "没有待核对的转问", http.StatusConflict)
			}
			return
		}
		select {
		case visible <- sample:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "重复的绘制记录", http.StatusConflict)
		}
	})
	server.Handler = mux
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "mention-latency")
	command.Dir = os.Getenv("AW_MENTION_E2E_EVIDENCE")
	if command.Dir == "" {
		command.Dir = t.TempDir()
	}
	if err := os.MkdirAll(command.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := command.CombinedOutput(); err != nil {
		receipt, _ := os.ReadFile(filepath.Join(command.Dir, "browser-receipt.txt"))
		t.Fatalf("浏览器验收失败 %v\n%s\n%.800s", err, output, receipt)
	}

	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var deliveries, wakes, succeeded, replies, quotes, tasks int
	err = db.QueryRow(`SELECT (SELECT count(*) FROM deliveries), (SELECT count(*) FROM wakeups WHERE state='settled'),
 (SELECT count(*) FROM turns WHERE state='succeeded'), count(*) FILTER(WHERE m.sender_id=? AND m.content='我是codex'),
 count(*) FILTER(WHERE m.sender_id=? AND q.sender_id=?), (SELECT count(*) FROM tasks)
 FROM messages m LEFT JOIN messages q ON q.id=m.reply_to_message_id`, target.ID, domain.LocalUser, target.ID).Scan(
		&deliveries, &wakes, &succeeded, &replies, &quotes, &tasks)
	if err != nil {
		t.Fatal(err)
	}
	if deliveries != 5 || wakes != 5 || succeeded != 5 || replies != 4 || quotes != 1 || tasks != 0 || routes.Load() != 0 {
		t.Fatalf("投递 %d，已结算唤醒 %d，成功运行 %d，目标答复 %d，用户引用 %d，任务 %d，模型路由 %d",
			deliveries, wakes, succeeded, replies, quotes, tasks, routes.Load())
	}
}
