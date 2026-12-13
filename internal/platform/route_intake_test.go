package platform_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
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

const discussionRoute = `{"action":"discuss","task_ref":null,"speaker_ref":"S1","reason":"候选成员可接话","objective_ref":null,"supplemental_requirement":null,"goal_summary":"交流情况","workspace_need":"none","clarification":null,"workspace_target":{"kind":"none","root_ref":null},"directory_limit":"unchanged"}`

func routedFixture(t *testing.T, router platform.MessageRouter, wrap ...func(*store.Store) domain.Store) (fixture, string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "workspace.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	p := &testProvider{runs: make(chan domain.RunRequest, 20)}
	var executorStore domain.Store = db
	if len(wrap) != 0 {
		executorStore = wrap[0](db)
	}
	config := platform.Config{DataDir: dir, MaxActive: 2, MessageRouter: router}
	s, err := platform.New(config, executorStore, p)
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
	return fixture{ctx: ctx, s: s, db: db, p: p, scope: domain.Scope{ProjectID: pr.ID, ChannelID: ch.ID},
		databasePath: path, serviceConfig: config, executor: p}, path
}

func setChatDefault(t *testing.T, f fixture, member domain.ID, k string) {
	t.Helper()
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &member}, key(k)); err != nil {
		t.Fatal(err)
	}
}

func routeMessage(t *testing.T, f fixture, id domain.ID, status domain.MessageRouteStatus) domain.Message {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last domain.Message
	for time.Now().Before(deadline) {
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: id})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == 1 {
			last = page.Items[0]
			if last.Route != nil && last.Route.Status == status {
				return last
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("message %s did not reach route %s: %+v", id, status, last.Route)
	return domain.Message{}
}

func TestChannelDefaultRoutesDirectAndDeduplicatesMentionedQuote(t *testing.T) {
	var calls atomic.Int32
	f, _ := routedFixture(t, testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		return routeproposal.Proposal{}, domain.Unavailable
	}))
	a := f.member(t, "默认 A", domain.Permanent)
	b := f.member(t, "验收 B", domain.Permanent)
	setChatDefault(t, f, a.ID, "channel-chat-default")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	msg := f.message(t, domain.MessageInput{Content: "旧版 CSV 为什么列顺序错乱？"}, key("default CSV"))
	if msg.Message.Route == nil || msg.Message.Route.Status != domain.MessageRoutePending || len(msg.Deliveries) != 0 {
		t.Fatalf("send result %#v", msg)
	}
	last := routeMessage(t, f, msg.Message.ID, domain.MessageRouteResolved)
	if !reflect.DeepEqual(last.Route.RecipientMemberIDs, []domain.ID{a.ID}) {
		t.Fatalf("ordinary message route: %+v", last.Route)
	}
	target := f.message(t, domain.MessageInput{Content: "请核对旧版导出表头", RecipientMemberIDs: []domain.ID{b.ID}}, key("CSV to B"))
	routeMessage(t, f, target.Message.ID, domain.MessageRouteResolved)
	var reply domain.Message
	waitFor(t, func() bool {
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
		for _, m := range page.Items {
			if m.SenderID == b.ID && m.SourceKind == domain.SourceMember {
				reply = m
			}
		}
		return err == nil && reply.ID != ""
	})
	notify := f.message(t, domain.MessageInput{Content: "旧版列名你已确认了吗？", RecipientMemberIDs: []domain.ID{b.ID, b.ID},
		ReplyToMessageID: reply.ID}, key("CSV mention and quote"))
	got := routeMessage(t, f, notify.Message.ID, domain.MessageRouteResolved)
	if got.ReplyToMessageID != reply.ID || !reflect.DeepEqual(got.RecipientMemberIDs, []domain.ID{b.ID}) ||
		!reflect.DeepEqual(got.Route.RecipientMemberIDs, []domain.ID{b.ID}) || calls.Load() != 0 {
		t.Fatalf("deduplicated route: %+v, model calls=%d", got, calls.Load())
	}
}

func TestChannelRoutesPersistAndProceedAcrossChannelDuringModelWait(t *testing.T) {
	entered := make(chan string, 4)
	release := make(chan struct{})
	var calls atomic.Int32
	f, _ := routedFixture(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		entered <- req.Prompt()
		if calls.Add(1) == 1 {
			select {
			case <-ctx.Done():
				return routeproposal.Proposal{}, ctx.Err()
			case <-release:
			}
		}
		return req.Decode(strings.NewReader(discussionRoute))
	}))
	f.member(t, "CSV A", domain.Permanent)
	other := f
	other.scope = f.fixtureChannel(t, "另一个频道", "second-channel")
	member := other.member(t, "继续记录", domain.Permanent)
	setChatDefault(t, other, member.ID, "other default")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	input := domain.MessageInput{Content: "请问导出为什么多了一列？"}
	requestKey := key("CSV while routing waits")
	first := f.message(t, input, requestKey)
	select {
	case prompt := <-entered:
		if !strings.Contains(prompt, "导出为什么多了一列") {
			t.Fatalf("unexpected first candidate input: %s", prompt)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("routing did not reach provider")
	}
	routeMessage(t, f, first.Message.ID, domain.MessageRoutePending)
	retried := f.message(t, input, requestKey)
	if retried.Message.ID != first.Message.ID {
		t.Fatalf("resend created a new message: %s != %s", retried.Message.ID, first.Message.ID)
	}
	if _, err := f.s.SendMessage(f.ctx, f.scope, input, domain.Mutation{Key: requestKey.Key, PayloadSHA256: key("changed payload").PayloadSHA256}); !errors.Is(err, domain.Conflict) {
		t.Fatalf("reuse of key with a different payload: %v", err)
	}
	second := f.message(t, domain.MessageInput{Content: "在同群保存第二条普通消息"}, key("CSV after first"))
	routeMessage(t, f, second.Message.ID, domain.MessageRoutePending)
	independent := other.message(t, domain.MessageInput{Content: "独立频道可以立即安排。"}, key("other channel"))
	got := routeMessage(t, other, independent.Message.ID, domain.MessageRouteResolved)
	if calls.Load() != 1 || !reflect.DeepEqual(got.Route.RecipientMemberIDs, []domain.ID{member.ID}) {
		t.Fatalf("independent route=%+v, calls=%d", got.Route, calls.Load())
	}
	close(release)
	routeMessage(t, f, first.Message.ID, domain.MessageRouteResolved)
	routeMessage(t, f, second.Message.ID, domain.MessageRouteResolved)
	if calls.Load() != 2 {
		t.Fatalf("got %d model calls for two unresolved targets", calls.Load())
	}
	if _, err := other.s.SendMessage(f.ctx, other.scope, domain.MessageInput{Content: "跨频道引用", ReplyToMessageID: first.Message.ID},
		key("foreign CSV quote")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("foreign quote response: %v", err)
	}
}

func TestChannelRouteReroutesOriginalAndFallsBackToRecentResponder(t *testing.T) {
	var calls atomic.Int32
	f, _ := routedFixture(t, testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		return routeproposal.Proposal{}, domain.Unavailable
	}))
	a := f.member(t, "回应者 A", domain.Permanent)
	b := f.member(t, "失效成员 B", domain.Permanent)
	setChatDefault(t, f, b.ID, "invalid default before exit")
	if _, err := f.s.LeaveMember(f.ctx, f.scope, b.ID, key("leave B")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	original := f.message(t, domain.MessageInput{Content: "没有默认成员能接话。"}, key("unrouted"))
	routeMessage(t, f, original.Message.ID, domain.MessageRouteUnavailable)
	if calls.Load() != 1 {
		t.Fatalf("invalid default did not try the fallback: calls=%d", calls.Load())
	}
	change := key("arrange a")
	request := domain.RerouteMessageInput{RecipientMemberIDs: []domain.ID{a.ID}}
	retry, err := f.s.RerouteMessage(f.ctx, f.scope, original.Message.ID, request, change)
	if err != nil || retry.Message.ID != original.Message.ID || retry.Message.Route.Status != domain.MessageRoutePending {
		t.Fatalf("reroute: %+v %v", retry, err)
	}
	routeMessage(t, f, original.Message.ID, domain.MessageRouteResolved)
	if result, err := f.s.RerouteMessage(f.ctx, f.scope, original.Message.ID, request, change); err != nil || result.Message.ID != original.Message.ID {
		t.Fatalf("reroute replay: %+v %v", result, err)
	}
	waitFor(t, func() bool {
		page, _ := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
		for _, m := range page.Items {
			if m.SenderID == a.ID && m.SourceKind == domain.SourceMember {
				return true
			}
		}
		return false
	})
	second := f.message(t, domain.MessageInput{Content: "仍请回答一般问题。"}, key("recent response"))
	got := routeMessage(t, f, second.Message.ID, domain.MessageRouteResolved)
	if !reflect.DeepEqual(got.Route.RecipientMemberIDs, []domain.ID{a.ID}) || calls.Load() != 2 {
		t.Fatalf("fallback recipient=%+v, calls=%d", got.Route, calls.Load())
	}
	explicit := f.message(t, domain.MessageInput{Content: "定向给已退出成员", RecipientMemberIDs: []domain.ID{b.ID}}, key("invalid explicit"))
	got = routeMessage(t, f, explicit.Message.ID, domain.MessageRouteUnavailable)
	if len(got.Route.RecipientMemberIDs) != 0 || calls.Load() != 2 {
		t.Fatalf("invalid explicit received substitute: %+v, calls=%d", got.Route, calls.Load())
	}
}

type routeFailureStore struct {
	domain.Store
	failed atomic.Bool
}

type routeFailureTx struct {
	domain.Transaction
	failed *atomic.Bool
}

func (s *routeFailureStore) Update(ctx context.Context, apply func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return apply(routeFailureTx{Transaction: tx, failed: &s.failed})
	})
}

func (tx routeFailureTx) SaveDispatch(d domain.DispatchIntent) error {
	if d.Input != nil && d.State == "routed" && tx.failed.CompareAndSwap(false, true) {
		return errors.New("模拟分派事务未提交")
	}
	return tx.Transaction.SaveDispatch(d)
}

func TestChannelRouteRecoveredAfterCommitFailureKeepsModelProposalAndMessage(t *testing.T) {
	var calls atomic.Int32
	var failure *routeFailureStore
	router := testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		return req.Decode(strings.NewReader(discussionRoute))
	})
	f, _ := routedFixture(t, router, func(db *store.Store) domain.Store {
		failure = &routeFailureStore{Store: db}
		return failure
	})
	a := f.member(t, "接话 A", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	res := f.message(t, domain.MessageInput{Content: "修复方案要遵循什么规则？"}, key("route commit retry"))
	got := routeMessage(t, f, res.Message.ID, domain.MessageRouteResolved)
	if !failure.failed.Load() || calls.Load() != 1 || !reflect.DeepEqual(got.Route.RecipientMemberIDs, []domain.ID{a.ID}) {
		t.Fatalf("saved proposal not reused: route=%+v, injected=%t model=%d", got.Route, failure.failed.Load(), calls.Load())
	}
}

func TestChannelRouteRestartsWithMessageAndIntentOnDisk(t *testing.T) {
	var calls atomic.Int32
	f, path := routedFixture(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (domainProposal routeproposal.Proposal, err error) {
		calls.Add(1)
		return req.Decode(strings.NewReader(discussionRoute))
	}))
	a := f.member(t, "重启后接话", domain.Permanent)
	in := domain.MessageInput{Content: "服务器还未运行时先保存原消息。"}
	change := key("persisted message")
	sent := f.message(t, in, change)
	routeMessage(t, f, sent.Message.ID, domain.MessageRoutePending)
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
	t.Cleanup(func() { _ = db.Close() })
	resumed, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resumed.Close() })
	f.s, f.db = resumed, db
	if err := resumed.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	res := routeMessage(t, f, sent.Message.ID, domain.MessageRouteResolved)
	replayed := f.message(t, in, change)
	if replayed.Message.ID != sent.Message.ID || calls.Load() != 1 || !reflect.DeepEqual(res.Route.RecipientMemberIDs, []domain.ID{a.ID}) {
		t.Fatalf("reopen message=%+v, replay=%+v, calls=%d", res, replayed, calls.Load())
	}
}

func TestChannelRouteZeroMemberUsesAuthorizedPresetOrCreatesOne(t *testing.T) {
	for _, preset := range []bool{true, false} {
		name := "create"
		if preset {
			name = "preset"
		}
		t.Run(name, func(t *testing.T) {
			f, _ := routedFixture(t, nil)
			p := domain.PolicyInput{Enabled: true, MaxMembers: 1, AllowZeroMemberPreset: preset,
				AllowZeroMemberCreate: !preset, DefaultProviderID: "test", DefaultModel: "approved"}
			want := domain.CreatedJoin
			if preset {
				want = domain.PresetJoin
				profile, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "导出顾问", Role: "兼容旧版 CSV", ProviderID: "test", Model: "approved"}, key("approved preset"))
				if err != nil {
					t.Fatal(err)
				}
				p.PreferredProfileID = profile.ID
			}
			if _, err := f.s.SavePolicy(f.ctx, f.scope, p, key("automatic first member")); err != nil {
				t.Fatal(err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			msg := f.message(t, domain.MessageInput{Content: "导出列顺序错乱，先讨论原因。"}, key("first message"))
			result := routeMessage(t, f, msg.Message.ID, domain.MessageRouteResolved)
			members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(members.Items) != 1 || members.Items[0].JoinKind != want ||
				!reflect.DeepEqual(result.Route.RecipientMemberIDs, []domain.ID{members.Items[0].ID}) {
				t.Fatalf("first chat: route=%+v members=%+v err=%v", result.Route, members, err)
			}
			run := nextRun(t, f.p)
			if run.Model != "approved" || !strings.Contains(run.Prompt, msg.Message.Content) {
				t.Fatalf("approved first member did not get the source: model=%s", run.Model)
			}
			task, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(task.Items) != 0 {
				t.Fatalf("ordinary discussion created tasks: %+v %v", task, err)
			}
		})
	}
}
