package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

type testMessageRouter func(context.Context, routeproposal.Request) (routeproposal.Proposal, error)

func (r testMessageRouter) ProposeMessageRoute(ctx context.Context, request routeproposal.Request) (routeproposal.Proposal, error) {
	return r(ctx, request)
}

const discussionRoute = `{"intent":"discuss","topic":{"kind":"timeline","candidate_ref":null,"new_title":null},"objective_ref":null,"acceptance_criterion":null,"goal_summary":"交流情况",
	"speaker_refs":[],"workspace_need":"none","clarification":null,"workspace_target":{"kind":"none","root_ref":null},"directory_limit":"unchanged"}`

func routedFixture(t *testing.T, router platform.MessageRouter, wrap ...func(*store.Store) domain.Store) (fixture, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "workspace.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	p := &testProvider{runs: make(chan domain.RunRequest, 4)}
	var executorStore domain.Store = db
	if len(wrap) != 0 {
		executorStore = wrap[0](db)
	}
	s, err := platform.New(platform.Config{DataDir: dir, MaxActive: 2, MessageRouter: router}, executorStore, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	pr, err := s.CreateProject(ctx, domain.ProjectInput{Name: "路由测试"}, key("route-project"))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := s.CreateChannel(ctx, pr.ID, domain.ChannelInput{Name: "路由"}, key("route-channel"))
	if err != nil {
		t.Fatal(err)
	}
	return fixture{ctx: ctx, s: s, db: db, p: p, scope: domain.Scope{ProjectID: pr.ID, ChannelID: ch.ID}}, path
}

func TestMessageRouteCallsProviderOnceAndCommitsScopedDelivery(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	router := testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-ctx.Done():
			return routeproposal.Proposal{}, ctx.Err()
		case <-release:
			return req.Decode(strings.NewReader(discussionRoute))
		}
	})
	f, _ := routedFixture(t, router)
	recipient := f.member(t, "指定成员", domain.Permanent)
	body := domain.MessageInput{Content: "可以看看这段吗？", RecipientMemberIDs: []domain.ID{recipient.ID, recipient.ID}}
	mutation := key("route-once")
	type sendResult struct {
		out domain.MessageResult
		err error
	}
	result := make(chan sendResult, 2)
	for range cap(result) {
		go func() {
			out, err := f.s.SendMessage(f.ctx, f.scope, body, mutation)
			result <- sendResult{out, err}
		}()
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("message route did not start")
	}
	pending, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("pending route wrote an incomplete message: %#v, %v", pending, err)
	}
	conflictCtx, stopConflict := context.WithTimeout(f.ctx, time.Second)
	defer stopConflict()
	if _, err := f.s.SendMessage(conflictCtx, f.scope, body, domain.Mutation{Key: mutation.Key, PayloadSHA256: key("pending-other").PayloadSHA256}); !errors.Is(err, domain.Conflict) {
		t.Fatalf("different payload for a pending key did not immediately conflict: %v", err)
	}
	close(release)
	first, second := <-result, <-result
	if first.err != nil || second.err != nil || calls.Load() != 1 {
		t.Fatalf("result errors %v %v; provider calls %d", first.err, second.err, calls.Load())
	}
	if first.out.Message.ID != second.out.Message.ID || len(first.out.Deliveries) != 1 || len(second.out.Deliveries) != 1 ||
		first.out.Deliveries[0].ID != second.out.Deliveries[0].ID || first.out.Deliveries[0].Scope != first.out.Message.Scope ||
		first.out.Deliveries[0].RecipientMemberID != recipient.ID {
		t.Fatalf("replay or atomic delivery mismatch: %#v %#v", first, second)
	}
	if _, err := f.s.SendMessage(f.ctx, f.scope, body, domain.Mutation{Key: mutation.Key, PayloadSHA256: key("other").PayloadSHA256}); !errors.Is(err, domain.Conflict) {
		t.Fatalf("changed key did not conflict: %v", err)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 1 || history.Items[0].Route == nil || history.Items[0].Route.Status != domain.MessageRouteResolved {
		t.Fatalf("route receipt missing from history: %#v, %v", history, err)
	}
	public := f.message(t, domain.MessageInput{Content: "请勿唤醒任何人", Routing: domain.RoutePublic, RecipientMemberIDs: []domain.ID{recipient.ID}}, key("route-public"))
	if public.Message.Route != nil || len(public.Deliveries) > 0 || calls.Load() != 1 {
		t.Fatalf("public message took the model path: %#v; calls %d", public, calls.Load())
	}
}

func TestMessageRouteRejectsStalePolicyAndForeignQuoteBeforeDispatch(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	f, _ := routedFixture(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-ctx.Done():
			return routeproposal.Proposal{}, ctx.Err()
		case <-release:
			return req.Decode(strings.NewReader(discussionRoute))
		}
	}))
	member := f.member(t, "待接收成员", domain.Permanent)
	ch, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "其他群"}, key("foreign-channel"))
	if err != nil {
		t.Fatal(err)
	}
	other := f.scope
	other.ChannelID = ch.ID
	quote, err := f.s.SendMessage(f.ctx, other, domain.MessageInput{Content: "其他频道的原文", Routing: domain.RoutePublic}, key("foreign-quote"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{Content: "这句引用", ReplyToMessageID: quote.Message.ID}, key("bad-quote")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("foreign quote returned %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("foreign quote reached the model")
	}
	type response struct {
		out domain.MessageResult
		err error
	}
	done := make(chan response, 1)
	go func() {
		out, err := f.s.SendMessage(f.ctx, f.scope, domain.MessageInput{Content: "看看这里", RecipientMemberIDs: []domain.ID{member.ID}}, key("stale-model"))
		done <- response{out, err}
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("model did not start")
	}
	change, cancel := context.WithTimeout(f.ctx, 2*time.Second)
	defer cancel()
	if _, err := f.s.SavePolicy(change, f.scope, domain.PolicyInput{Tier: domain.ChatOnly, Enabled: true}, key("changed-while-routing")); err != nil {
		t.Fatalf("model call held the write boundary: %v", err)
	}
	close(release)
	got := <-done
	if got.err != nil || got.out.Message.ID == "" || got.out.Message.Route == nil || got.out.Message.Route.Status != domain.MessageRouteUnavailable ||
		len(got.out.Deliveries) > 0 || got.out.Task != nil || got.out.Decision != nil {
		t.Fatalf("stale policy dispatched instead of saving the raw message: %#v", got)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		queue, err := r.DispatchQueue(10, 0)
		if err == nil && len(queue) != 0 {
			t.Errorf("stale result enqueued generic dispatch: %#v", queue)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMessageRouteRecoveryDoesNotCallProviderAgain(t *testing.T) {
	var calls atomic.Int32
	f, path := routedFixture(t, testMessageRouter(func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		return req.Decode(strings.NewReader(discussionRoute))
	}))
	mutation := key("lost-outbound")
	reserved := domain.IdempotencyRecord{Operation: "send_message", ActorID: domain.LocalUser, ScopeID: f.scope.ChannelID, Key: mutation.Key,
		PayloadSHA256: mutation.PayloadSHA256, RecordID: "stable-message-id", CreatedAt: time.Now().UTC()}
	input := domain.MessageInput{Content: "原样保存的路由请求"}
	raw, err := json.Marshal(map[string]any{"Scope": f.scope, "Input": input, "PayloadSHA256": mutation.PayloadSHA256})
	if err != nil {
		t.Fatal(err)
	}
	err = f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if _, err := tx.ReserveIdempotency(reserved); err != nil {
			return err
		}
		for _, e := range []struct{ kind, payload string }{{"chat_route_reserved", string(raw)}, {"chat_route_started", "{}"}} {
			if err := tx.InsertAudit(domain.AuditEvent{ID: domain.ID(e.kind), Scope: f.scope, ActorID: domain.Platform,
				Type: e.kind, EntityType: "message_route", EntityID: reserved.RecordID, Payload: json.RawMessage(e.payload), CreatedAt: reserved.CreatedAt}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s, err := platform.New(platform.Config{DataDir: filepath.Dir(path), MessageRouter: testMessageRouter(func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		return req.Decode(strings.NewReader(discussionRoute))
	})}, reopened, f.p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		h, err := s.History(f.ctx, f.scope, domain.HistoryQuery{})
		return err == nil && len(h.Items) == 1 && h.Items[0].ID == reserved.RecordID && h.Items[0].Content == input.Content &&
			h.Items[0].Route != nil && h.Items[0].Route.Status == domain.MessageRouteUnavailable
	})
	replay, err := s.SendMessage(f.ctx, f.scope, input, mutation)
	if err != nil || replay.Message.ID != reserved.RecordID || len(replay.Deliveries) != 0 || calls.Load() != 0 {
		t.Fatalf("restart repeated external work: %#v, %v, calls=%d", replay, err, calls.Load())
	}
}

type routeFailureStore struct {
	*store.Store
	fail *atomic.Bool
}

type routeFailureTx struct {
	domain.Transaction
	fail *atomic.Bool
}

func (s routeFailureStore) Update(ctx context.Context, apply func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return apply(routeFailureTx{Transaction: tx, fail: s.fail})
	})
}

func (tx routeFailureTx) CompleteIdempotency(record domain.IdempotencyRecord) error {
	if record.Operation == "send_message" && tx.fail.CompareAndSwap(true, false) {
		return domain.Internal
	}
	return tx.Transaction.CompleteIdempotency(record)
}

func TestMessageRouteRecoveryReusesDurablyStoredProposal(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	newTopic := strings.ReplaceAll(discussionRoute, `"kind":"timeline","candidate_ref":null,"new_title":null`,
		`"kind":"new","candidate_ref":null,"new_title":"清点记录"`)
	router := testMessageRouter(func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		return req.Decode(strings.NewReader(newTopic))
	})
	f, path := routedFixture(t, router, func(db *store.Store) domain.Store {
		return routeFailureStore{Store: db, fail: &fail}
	})
	member := f.member(t, "恢复前后的成员", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	input := domain.MessageInput{Content: "另开话题清点记录", RecipientMemberIDs: []domain.ID{member.ID}}
	mutation := key("record-proposal-before-crash")
	fail.Store(true)
	if _, err := f.s.SendMessage(f.ctx, f.scope, input, mutation); !errors.Is(err, domain.Internal) {
		t.Fatalf("expected atomic finalization rollback, got %v", err)
	}
	var pending domain.IdempotencyRecord
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		rows, err := r.PendingMessageRoutes(f.scope, 10)
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			t.Fatalf("durable routes %d", len(rows))
		}
		pending = rows[0].Record
		events, err := r.MessageRouteEvents(f.scope, pending.RecordID)
		if err != nil {
			return err
		}
		if len(events) != 3 || events[2].Type != "chat_route_proposal" {
			t.Fatalf("stored state before crash: %#v", events)
		}
		if _, err := r.Message(f.scope, pending.RecordID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("failed finalization leaked message: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := platform.New(platform.Config{DataDir: filepath.Dir(path), MessageRouter: router}, db, f.p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		found, err := s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: pending.RecordID})
		return err == nil && len(found.Items) == 1
	})
	got, err := s.SendMessage(f.ctx, f.scope, input, mutation)
	if err != nil || got.Message.ID != pending.RecordID || got.Message.Route == nil || got.Message.Route.Status != domain.MessageRouteResolved ||
		len(got.Deliveries) != 1 || got.Message.Scope != got.Deliveries[0].Scope || calls.Load() != 1 {
		t.Fatalf("reopened route=%#v err=%v model calls=%d", got, err, calls.Load())
	}
	if err := db.View(f.ctx, func(r domain.Reader) error {
		thread, err := r.Thread(f.scope, got.Message.ThreadID)
		if err == nil && thread.Title != "清点记录" {
			t.Errorf("routed thread=%#v", thread)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMessageRouteUnavailableAndOutsideRootNeverDispatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		route testMessageRouter
		want  domain.MessageRouteStatus
	}{
		{"模型超时", func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
			return routeproposal.Proposal{}, context.DeadlineExceeded
		}, domain.MessageRouteUnavailable},
		{"模型格式错误", func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
			return routeproposal.Proposal{}, routeproposal.ErrInvalidProposal
		}, domain.MessageRouteUnavailable},
		{"请求外部目录", func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
			return req.Decode(strings.NewReader(`{"intent":"request_work","topic":{"kind":"timeline","candidate_ref":null,"new_title":null},"objective_ref":null,"acceptance_criterion":null,"goal_summary":"修改其他目录",
                "speaker_refs":["S1"],"workspace_need":"write","clarification":null,
                "workspace_target":{"kind":"outside","root_ref":null},"directory_limit":"unchanged"}`))
		}, domain.MessageRouteClarification},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := routedFixture(t, tc.route)
			member := f.member(t, "有同群授权的成员", domain.Permanent)
			if _, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: member.ID, Root: t.TempDir(), Scope: domain.ReadWrite}, key("unrelated-grant")); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowWorkspaceChanges: true}, key("unrelated-policy")); err != nil {
				t.Fatal(err)
			}
			out := f.message(t, domain.MessageInput{Content: "这个请求应保留原样", RecipientMemberIDs: []domain.ID{member.ID}}, key("missing-execution"))
			if out.Message.Route == nil || out.Message.Route.Status != tc.want || out.Message.Route.Detail == "" ||
				out.Message.Content != "这个请求应保留原样" || len(out.Deliveries) != 0 || out.Task != nil || out.Decision != nil {
				t.Fatalf("receipt=%#v", out)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				q, err := r.DispatchQueue(10, 0)
				if len(q) != 0 {
					t.Errorf("dispatch=%#v", q)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMessageRouteKeepsSameChannelComparisonQuoteInExplicitTopic(t *testing.T) {
	const unquoted = "来源话题中未明确引用的正文"
	var calls atomic.Int32
	f, _ := routedFixture(t, testMessageRouter(func(_ context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		if !strings.Contains(req.Prompt(), "引用正文只供对照") || !strings.Contains(req.Prompt(), "引用目的") {
			t.Error("permitted source or explicit destination missing from route snapshot")
		}
		if strings.Contains(req.Prompt(), unquoted) {
			t.Error("explicit cross-topic quote introduced unrelated source history")
		}
		return req.Decode(strings.NewReader(discussionRoute))
	}))
	source := f.publicTopicMessage(t, "引用正文只供对照", "引用来源", "reference source")
	f.message(t, domain.MessageInput{ThreadID: source.Message.ThreadID, Content: unquoted, Routing: domain.RoutePublic}, key("unquoted comparison text"))
	destination := f.publicTopicMessage(t, "目标话题讨论", "引用目的", "reference destination")
	in := domain.MessageInput{Content: "附上对照引用", ThreadID: destination.Message.ThreadID, ReplyToMessageID: source.Message.ID}
	result := f.message(t, in, key("cross thread routed"))
	if result.Message.ThreadID != destination.Message.ThreadID || result.Message.ReplyToMessageID != source.Message.ID ||
		result.Message.QuoteExcerpt != source.Message.Content || result.Message.Route == nil || result.Message.Route.Status != domain.MessageRouteResolved {
		t.Fatalf("authorized comparison quote lost source or destination: %+v", result)
	}
	in.Routing = domain.RoutePublic
	published := f.message(t, in, key("cross thread public"))
	if published.Message.ThreadID != destination.Message.ThreadID || published.Message.ReplyToMessageID != source.Message.ID ||
		published.Message.QuoteExcerpt != source.Message.Content || calls.Load() != 1 {
		t.Fatalf("explicit public comparison quote changed scope or called the model: %+v", published)
	}
	for _, mode := range []domain.Routing{domain.RoutePublic, domain.RouteDirect, domain.RouteDefault} {
		in.Routing = mode
		if _, err := f.s.SendMessage(f.ctx, destination.Message.Scope, in, key("narrow comparison "+string(mode))); !errors.Is(err, domain.NotFound) {
			t.Fatalf("thread-bound caller expanded to same-channel history with %s: %v", mode, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("thread-bound rejected quote called model, total calls=%d", calls.Load())
	}
}

func TestMessageRouteExplicitDirectWorksOfflineWithoutWorkAuthority(t *testing.T) {
	var calls atomic.Int32
	f, _ := routedFixture(t, testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		return routeproposal.Proposal{}, domain.Unavailable
	}))
	member := f.member(t, "离线直接投递的收件人", domain.Permanent)
	if _, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: member.ID, Root: t.TempDir(), Scope: domain.ReadWrite}, key("direct grants")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true, AllowAutoText: true, AllowWorkspaceChanges: true},
		key("direct broad policy")); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: "现在开始修改文件并跑完测试。", RecipientMemberIDs: []domain.ID{member.ID, member.ID}, Routing: domain.RouteDirect}
	first := f.message(t, in, key("offline direct"))
	retry := f.message(t, in, key("offline direct"))
	if calls.Load() != 0 || first.Message.ID != retry.Message.ID || first.Message.Content != in.Content || first.Task != nil || first.Decision != nil ||
		first.Message.Route != nil || len(first.Deliveries) != 1 || len(retry.Deliveries) != 1 ||
		first.Deliveries[0] != retry.Deliveries[0] || first.Deliveries[0].RecipientMemberID != member.ID {
		t.Fatalf("direct conversation routed or authorized work: first=%+v retry=%+v calls=%d", first, retry, calls.Load())
	}
	var quote domain.Message
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		var err error
		quote, err = tx.InsertMessage(domain.Message{ID: "member-source-for-offline-direct", Scope: first.Message.Scope, SenderID: member.ID,
			SourceKind: domain.SourceMember, Content: "请回复我的这条消息。", CreatedAt: time.Now().UTC()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	reply := f.message(t, domain.MessageInput{Content: "同话题直接回复", Routing: domain.RouteDirect, ReplyToMessageID: quote.ID}, key("offline quote reply"))
	if reply.Message.Scope != quote.Scope || reply.Message.ReplyToMessageID != quote.ID || len(reply.Deliveries) != 1 ||
		reply.Deliveries[0].RecipientMemberID != member.ID || calls.Load() != 0 {
		t.Fatalf("direct quoted reply was not delivered to its author: %+v", reply)
	}
	unknown := domain.MessageInput{Content: "未选择收件人", Routing: domain.RouteDirect, ReplyToMessageID: first.Message.ID}
	if _, err := f.s.SendMessage(f.ctx, f.scope, unknown, key("offline invalid direct")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("direct route accepted a quote without a member recipient: %v", err)
	}
	in.Routing = domain.RouteDefault
	defaulted := f.message(t, in, key("default still requires model"))
	if calls.Load() != 1 || defaulted.Message.Route == nil || defaulted.Message.Route.Status != domain.MessageRouteUnavailable ||
		len(defaulted.Deliveries) != 0 || defaulted.Task != nil || defaulted.Decision != nil {
		t.Fatalf("default member-targeted chat bypassed model or routed after failure: %+v", defaulted)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		tasks, err := r.ThreadTasks(first.Message.Scope)
		if err != nil {
			return err
		}
		if len(tasks) != 0 {
			t.Errorf("direct text created work despite typed message mode: %+v", tasks)
		}
		intents, err := r.DispatchQueue(10, 0)
		if len(intents) != 0 {
			t.Errorf("direct text created background dispatch: %+v", intents)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMessageRouteRejectsAnOutAndBackQuoteCorrection(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	f, _ := routedFixture(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return routeproposal.Proposal{}, ctx.Err()
		case <-release:
			return req.Decode(strings.NewReader(discussionRoute))
		}
	}))
	first := f.publicTopicMessage(t, "待引用文字", "最初话题", "correction source")
	target := f.publicTopicMessage(t, "目的文本", "指明的接收话题", "correction destination")
	worker := f.member(t, "接收引用的成员", domain.Permanent)
	in := domain.MessageInput{Content: "请对照引文", ThreadID: target.Message.ThreadID, ReplyToMessageID: first.Message.ID,
		RecipientMemberIDs: []domain.ID{worker.ID}}
	type response struct {
		result domain.MessageResult
		err    error
	}
	done := make(chan response, 1)
	go func() {
		result, err := f.s.SendMessage(f.ctx, f.scope, in, key("pending comparison"))
		done <- response{result, err}
	}()
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		t.Fatal("model was not called for the explicit destination and same-channel reference")
	}
	for i, thread := range []domain.ID{target.Message.ThreadID, first.Message.ThreadID} {
		if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: first.Message.ID, ThreadID: thread},
			key(fmt.Sprintf("move referenced message-%d", i))); err != nil {
			close(release)
			t.Fatal(err)
		}
	}
	close(release)
	got := <-done
	if got.err != nil || got.result.Message.Route == nil || got.result.Message.Route.Status != domain.MessageRouteUnavailable ||
		!strings.Contains(got.result.Message.Route.Detail, "范围已变化") ||
		got.result.Message.ThreadID != target.Message.ThreadID || got.result.Message.ReplyToMessageID != first.Message.ID ||
		len(got.result.Deliveries) != 0 || got.result.Task != nil || got.result.Decision != nil {
		t.Fatalf("returned quote was treated as the original proposal generation: %+v", got)
	}
}
