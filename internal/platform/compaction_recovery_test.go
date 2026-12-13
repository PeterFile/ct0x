package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

type compactionProvider struct {
	*testProvider
	compact func(context.Context) domain.CompactionReceipt
	err     error
}

func (p compactionProvider) Compact(ctx context.Context, _ domain.RunRequest) (domain.CompactionReceipt, error) {
	return p.compact(ctx), p.err
}

type crashableCompactionStore struct {
	domain.Store
	stopped atomic.Bool
}

func (s *crashableCompactionStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	if s.stopped.Load() {
		return domain.Unavailable
	}
	return s.Store.Update(ctx, fn)
}

func productPost(t *testing.T, service *platform.Service, path, key string) *httptest.ResponseRecorder {
	t.Helper()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, service, nil)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "http://"+server.Addr+path, nil)
	request.Header.Set("Idempotency-Key", key)
	server.Handler.ServeHTTP(response, request)
	return response
}

func TestUnknownCompactionCanResumeOriginalChannel(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			f := newFixture(t)
			worker := f.member(t, "协作成员", domain.Permanent)
			data := t.TempDir()
			started := make(chan struct{})
			var count atomic.Int32
			provider := compactionProvider{testProvider: f.p, compact: func(ctx context.Context) domain.CompactionReceipt {
				if count.Add(1) == 1 {
					return domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: "native"}
				}
				close(started)
				if restart {
					<-ctx.Done()
				}
				return domain.CompactionReceipt{State: domain.CompactionRequested, NativeSessionID: "native"}
			}}
			disk := &crashableCompactionStore{Store: f.db}
			boot := func() *platform.Service {
				service, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: data}, disk, provider)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = service.Close() })
				if err := service.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				return service
			}
			f.s = boot()
			first := f.message(t, domain.MessageInput{Content: "约束：只使用发布清册 ALPHA-92。", RecipientMemberIDs: []domain.ID{worker.ID}}, key("durable fact"))
			scope := first.Message.Scope
			runtimeFixtureContextFact(t, f, first.Message)
			nextRun(t, f.p)
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
			})
			facts := runtimeFixtureFacts(t, f, scope)
			if len(facts) != 1 {
				t.Fatalf("durable facts = %+v", facts)
			}
			current := func() domain.Session {
				t.Helper()
				sessions, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
				if err != nil || len(sessions.Items) != 1 {
					t.Fatalf("sessions %+v %v", sessions, err)
				}
				return sessions.Items[0]
			}
			session := current()
			if _, err := f.s.CompactSession(f.ctx, scope, session.ID, key("compaction completed")); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return current().CompactionState == domain.CompactionCompleted })
			anchor := current()
			if _, err := f.s.CompactSession(f.ctx, scope, session.ID, key("compaction unknown")); err != nil {
				t.Fatal(err)
			}
			<-started
			path := fmt.Sprintf("/api/v1/projects/%s/channels/%s/sessions/%s/recover-compaction", scope.ProjectID, scope.ChannelID, session.ID)
			if restart {
				if response := productPost(t, f.s, path, "still-in-progress"); response.Code != http.StatusPreconditionFailed {
					t.Errorf("in-progress recovery: %d %s", response.Code, response.Body.String())
				}
				disk.stopped.Store(true)
				if err := f.s.Close(); err != nil {
					t.Fatal(err)
				}
				if saved := current(); saved.CompactionState != domain.CompactionRequested || saved.CompactionError != "" {
					t.Fatalf("runtime persisted a result after crash boundary: %+v", saved)
				}
				disk.stopped.Store(false)
				f.s = boot()
			}
			waitFor(t, func() bool { return current().CompactionError != "" })
			if current().CompactionState != domain.CompactionRequested || current().CompactedThroughMessageID != anchor.CompactedThroughMessageID {
				t.Fatalf("unconfirmed compaction changed the prior anchor: %+v", current())
			}
			detail, err := f.s.SessionContext(f.ctx, scope, session.ID, domain.PageQuery{})
			if err != nil || len(detail.Items) != 2 || !detail.Items[0].Unknown || detail.Items[0].FinishedAt != nil || detail.Items[1].State != domain.CompactionCompleted {
				t.Fatalf("缺少待核对的压缩和上一条完成记录 %+v %v", detail, err)
			}
			for _, requestKey := range []string{"recover", "recover", "recover-again"} {
				response := productPost(t, f.s, path, requestKey)
				if response.Code != http.StatusOK {
					t.Fatalf("recover compaction %s: %d %s", requestKey, response.Code, response.Body.String())
				}
				var old domain.Session
				if err := json.Unmarshal(response.Body.Bytes(), &old); err != nil ||
					old.CompactionState != domain.CompactionReplaced || old.CompactedThroughMessageID != anchor.CompactedThroughMessageID ||
					old.CompactedThroughSequence != anchor.CompactedThroughSequence || old.NativeSessionID != anchor.NativeSessionID {
					t.Fatalf("original session %+v %v", old, err)
				}
			}
			recovered, err := f.s.SessionContext(f.ctx, scope, session.ID, domain.PageQuery{})
			if err != nil || len(recovered.Items) != 2 || recovered.Items[0].RequestID != detail.Items[0].RequestID ||
				recovered.Items[0].Unknown || recovered.Items[0].State != domain.CompactionReplaced || recovered.Items[0].FinishedAt == nil {
				t.Fatalf("建立替代会话应更新原请求的记录 %+v %v", recovered, err)
			}
			sessions, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
			if err != nil || len(sessions.Items) != 2 {
				t.Fatalf("recovery must create exactly one successor: %+v %v", sessions, err)
			}
			var successor domain.Session
			for _, s := range sessions.Items {
				if s.ResumedFromID == anchor.ID {
					successor = s
				}
			}
			if successor.ID == "" || successor.NativeSessionID != "" {
				t.Fatalf("successor %+v", successor)
			}
			after := runtimeFixtureFacts(t, f, scope)
			if !reflect.DeepEqual(facts, after) {
				t.Fatalf("durable facts changed %+v", after)
			}
			next := f.message(t, domain.MessageInput{Content: "请复述有效约束。", RecipientMemberIDs: []domain.ID{worker.ID}}, key("same channel"))
			r := nextRun(t, f.p)
			if r.SessionID != successor.ID || r.NativeSessionID != "" || !strings.Contains(r.Prompt, "ALPHA-92") ||
				!strings.Contains(r.Prompt, "请复述有效约束") {
				t.Fatal("successor did not receive facts and original-channel follow-up")
			}
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
				for _, run := range runs.Items {
					if run.Trigger != nil && run.Trigger.ID == next.Message.ID && run.State == domain.RunSucceeded {
						return err == nil && run.Reply != nil
					}
				}
				return false
			})
		})
	}
}

func TestFallbackCompactionPersistsScopedContext(t *testing.T) {
	for _, tc := range []struct {
		name   string
		native bool
	}{
		{name: "no-native-session"},
		{name: "confirmed-native-rejection", native: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			worker := f.member(t, "压缩成员", domain.Permanent)
			data := t.TempDir()
			var compactions atomic.Int32
			p := compactionProvider{testProvider: f.p, err: domain.Unavailable, compact: func(context.Context) domain.CompactionReceipt {
				compactions.Add(1)
				return domain.CompactionReceipt{State: domain.CompactionFailed, NativeSessionID: "native"}
			}}
			if !tc.native {
				f.p.run = func(_ context.Context, _ domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
					at := time.Now().UTC()
					if err := events(domain.ProviderEvent{AcceptedAt: &at}); err != nil {
						return domain.ExecutionReceipt{}, err
					}
					return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: "已收到", AcceptedAt: &at, FinishedAt: &at}, nil
				}
			}
			boot := func(db domain.Store) *platform.Service {
				s, err := platform.New(platform.Config{DataDir: data, MessageRouter: testMessageRouter(fixtureDiscussion),
					SummaryGateway: summaryGatewayFunc(fixtureSummary)}, db, p)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.Close() })
				if err := s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				return s
			}
			f.s = boot(f.db)
			scope := f.scope
			fact := runtimeFixtureTimelineNote(t, f, scope, "约束：使用当前清册 ACTIVE-92。")
			runtimeFixtureContextFact(t, f, fact)
			foreignScope := runtimeFixtureChannel(t, f, "其他频道")
			foreign := runtimeFixtureTimelineNote(t, f, foreignScope, "其他频道 SECRET-92")
			oldText := "历史调查 ARCHIVE-92 " + strings.Repeat("详细资料", 125)
			old := runtimeFixtureTimelineNote(t, f, scope, oldText)
			for i := range 7 {
				text := fmt.Sprintf("近期记录 RECENT-%d", i)
				runtimeFixtureTimelineNote(t, f, scope, text)
			}
			turn := func(text string) domain.RunRequest {
				t.Helper()
				message := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{worker.ID}}, key(text)).Message
				req := nextRun(t, f.p)
				waitFor(t, func() bool {
					runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
					return err == nil && len(runs.Items) != 0 && runs.Items[0].Trigger.ID == message.ID && runs.Items[0].State == domain.RunSucceeded
				})
				return req
			}
			before := turn("请查看本频道的记录")
			sessions := func() []domain.Session {
				t.Helper()
				page, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				return page.Items
			}
			initial := sessions()
			if len(initial) != 1 || initial[0].ID != before.SessionID || foreign.Scope == scope {
				t.Fatal("fixture did not establish one session and a separate channel")
			}
			m := key("compact fallback")
			if _, err := f.s.CompactSession(f.ctx, scope, before.SessionID, m); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return len(sessions()) == 2 })
			project, err := f.s.Project(f.ctx, scope.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
				t.Fatal(err)
			}
			reopened, err := store.Open(filepath.Join(project.RootPath, "workspace.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reopened.Close() })
			f.s = boot(reopened)
			finished, err := f.s.CompactSession(f.ctx, scope, before.SessionID, m)
			if err != nil || finished.CompactionState != domain.CompactionReplaced || finished.NativeSessionID != initial[0].NativeSessionID {
				t.Fatalf("retried compaction lost its replacement or native evidence: state=%s err=%v", finished.CompactionState, err)
			}
			all := sessions()
			if len(all) != 2 {
				t.Fatalf("retry created another session: count=%d", len(all))
			}
			var successor domain.Session
			for _, session := range all {
				if session.ResumedFromID == before.SessionID {
					successor = session
				}
			}
			if successor.ID == "" || successor.NativeSessionID != "" || successor.Scope != scope || successor.MemberID != worker.ID {
				t.Fatal("replacement is not bound to the original scope and member")
			}
			if successor.CompactedThroughMessageID != old.ID || successor.CompactedThroughSequence != old.Sequence {
				t.Errorf("replacement coverage matches the last summarized message=%v, sequence recorded=%v",
					successor.CompactedThroughMessageID == old.ID, successor.CompactedThroughSequence > 0)
			}
			history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: old.ID})
			if err != nil || len(history.Items) != 1 || history.Items[0].Content != oldText {
				t.Fatal("compaction changed the original message")
			}
			req := turn("请复述有效约束和近期记录")
			var packet struct {
				Summary *contextpack.Summary `json:"summary"`
				History []domain.Message     `json:"history"`
			}
			if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
				t.Fatal(err)
			}
			if req.SessionID != successor.ID || req.NativeSessionID != "" || req.PromptCacheKey != string(successor.ID) ||
				!strings.Contains(req.Prompt, `"kind":"constraint","content":"约束：使用当前清册 ACTIVE-92。"`) ||
				!strings.Contains(req.Prompt, "RECENT-0") || !strings.Contains(req.Prompt, "请复述有效约束和近期记录") ||
				strings.Contains(req.Prompt, "SECRET-92") {
				t.Fatal("replacement request lost scoping, recent messages, pending input or the active fact")
			}
			if packet.Summary == nil {
				t.Error("replacement first call has no persisted summary")
			} else {
				want := contextpack.Source{Scope: scope, ID: old.ID, Sequence: old.Sequence}
				if packet.Summary.Scope != scope || packet.Summary.CoverageAnchor != want || packet.Summary.Version <= 0 {
					t.Fatal("first-call summary does not match the persisted coverage anchor")
				}
				var found bool
				for _, statement := range packet.Summary.Statements {
					if strings.Contains(statement.Text, "ARCHIVE-92") {
						found = len(statement.Text) < len(oldText) && reflect.DeepEqual(statement.Sources, []contextpack.Source{want})
					}
				}
				if !found {
					t.Error("summary lacks a bounded excerpt with the original source reference")
				}
			}
			for _, msg := range packet.History {
				if msg.ID == old.ID {
					t.Error("replacement retransmitted the covered original in history")
				}
			}
			next := turn("检查压缩后的续接")
			if tc.native {
				if next.NativeSessionID == "" || !strings.Contains(next.Prompt, `"after_sequence":`) || strings.Contains(next.Prompt, `"summary":`) {
					t.Fatal("replacement did not resume with a delta after the first call")
				}
			} else {
				firstPrefix, _, ok := strings.Cut(req.Prompt, `,"history":`)
				secondPrefix, _, _ := strings.Cut(next.Prompt, `,"history":`)
				if !ok || firstPrefix != secondPrefix || req.SystemPrompt != next.SystemPrompt || req.PromptCacheKey != next.PromptCacheKey {
					t.Fatal("full first-call prefix changed between replacement-session turns")
				}
				if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Enabled: true}, key("change summary authority")); err != nil {
					t.Fatal(err)
				}
				corrected := turn("复核权限变更后的有效约束")
				var correctedPacket struct {
					Summary *contextpack.Summary `json:"summary"`
				}
				if err := json.Unmarshal([]byte(corrected.Prompt), &correctedPacket); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(corrected.Prompt, "ARCHIVE-92") || !strings.Contains(corrected.Prompt, "ACTIVE-92") || correctedPacket.Summary != nil {
					t.Fatal("authority change retained a stale summary or lost visible original evidence")
				}
			}
			statuses, err := f.s.Providers(f.ctx)
			var expectedCompactions int32
			if tc.native {
				expectedCompactions = 1
			}
			if err != nil || len(statuses) != 1 || statuses[0].Capabilities.Compact || compactions.Load() != expectedCompactions {
				t.Fatal("fallback claimed native capability or retried native compaction")
			}
			t.Logf("reopened session: scoped summary=%v, original preserved=true, native calls=%d", packet.Summary != nil, compactions.Load())
		})
	}
}

func TestAmbiguousCompactionRequiresExplicitRecovery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		receipt domain.CompactionReceipt
		err     error
	}{
		{name: "missing-receipt", err: domain.Unavailable},
		{name: "other-native-session", receipt: domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: "other"}},
		{name: "contradictory-receipt", receipt: domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: "native"}, err: domain.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			worker := f.member(t, "压缩成员", domain.Permanent)
			p := compactionProvider{testProvider: f.p, err: tc.err, compact: func(context.Context) domain.CompactionReceipt { return tc.receipt }}
			s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: t.TempDir()}, f.db, p)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			f.s = s
			if err := s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			trigger := f.message(t, domain.MessageInput{Content: "核对原始记录", RecipientMemberIDs: []domain.ID{worker.ID}}, key("trigger")).Message
			req := nextRun(t, f.p)
			waitFor(t, func() bool {
				runs, err := s.AgentRuns(f.ctx, trigger.Scope, worker.ID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
			})
			if _, err := s.CompactSession(f.ctx, trigger.Scope, req.SessionID, key("uncertain")); err != nil {
				t.Fatal(err)
			}
			var state domain.Session
			var count int
			waitFor(t, func() bool {
				page, err := s.Sessions(f.ctx, trigger.Scope, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				count = len(page.Items)
				for _, session := range page.Items {
					if session.ID == req.SessionID {
						state = session
					}
				}
				return state.CompactionState != domain.CompactionRequested || state.CompactionError != ""
			})
			if state.CompactionState != domain.CompactionRequested || state.CompactionCompletedAt != nil || count != 1 {
				t.Fatalf("ambiguous native result produced state=%s sessions=%d, want requested and one session", state.CompactionState, count)
			}
			if _, err := s.CompactSession(f.ctx, trigger.Scope, req.SessionID, key("retry uncertain as new request")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("unconfirmed compaction accepted another request: %v", err)
			}
			pending := f.message(t, domain.MessageInput{Content: "继续核对", RecipientMemberIDs: []domain.ID{worker.ID}}, key("queued")).Message
			if _, err := s.RecoverCompaction(f.ctx, trigger.Scope, req.SessionID, key("recover explicitly")); err != nil {
				t.Fatal(err)
			}
			after := nextRun(t, f.p)
			if after.SessionID == req.SessionID || after.NativeSessionID != "" || !strings.Contains(after.Prompt, string(pending.ID)) {
				t.Fatal("queued input did not proceed on the explicitly replaced session")
			}
			t.Log("ambiguous native result retained one requested session until explicit recovery")
		})
	}
}
