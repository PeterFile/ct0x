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
	"slices"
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

func TestUnknownCompactionCanResumeOriginalThread(t *testing.T) {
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
			f.seedThreadFact(t, first.Message, domain.ThreadConstraint, 4)
			nextRun(t, f.p)
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
			})
			facts, err := f.s.ThreadState(f.ctx, scope)
			if err != nil || len(facts) < 1 {
				t.Fatalf("durable facts %+v %v", facts, err)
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
			if current().CompactionState != domain.CompactionRequested || current().CompactedThroughMessageID != first.Message.ID {
				t.Fatalf("unconfirmed compaction changed the prior anchor: %+v", current())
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
			after, err := f.s.ThreadState(f.ctx, scope)
			if err != nil || !reflect.DeepEqual(facts, after) {
				t.Fatalf("durable facts changed %+v %v", after, err)
			}
			next := f.message(t, domain.MessageInput{Content: "请复述有效约束。", ThreadID: scope.ThreadID, RecipientMemberIDs: []domain.ID{worker.ID}}, key("same thread"))
			r := nextRun(t, f.p)
			if r.SessionID != successor.ID || r.NativeSessionID != "" || !strings.Contains(r.Prompt, "ALPHA-92") ||
				!strings.Contains(r.Prompt, "请复述有效约束") {
				t.Fatal("successor did not receive facts and original-thread follow-up")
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
				s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: data}, db, p)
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
			fact := f.message(t, domain.MessageInput{Content: "约束：使用当前清册 ACTIVE-92。", Routing: domain.RoutePublic}, key("active fact")).Message
			f.seedThreadFact(t, fact, domain.ThreadConstraint, 4)
			scope := fact.Scope
			foreign := f.publicTopicMessage(t, "新话题：其他话题 SECRET-92", "其他话题 SECRET-92", "other thread").Message
			oldText := "历史调查 ARCHIVE-92 " + strings.Repeat("详细资料", 125)
			old := f.message(t, domain.MessageInput{Content: oldText, ThreadID: scope.ThreadID, Routing: domain.RoutePublic}, key("covered original")).Message
			for i := range 7 {
				text := fmt.Sprintf("近期记录 RECENT-%d", i)
				f.message(t, domain.MessageInput{Content: text, ThreadID: scope.ThreadID, Routing: domain.RoutePublic}, key(text))
			}
			turn := func(text string) domain.RunRequest {
				t.Helper()
				message := f.message(t, domain.MessageInput{Content: text, ThreadID: scope.ThreadID, RecipientMemberIDs: []domain.ID{worker.ID}}, key(text)).Message
				req := nextRun(t, f.p)
				waitFor(t, func() bool {
					runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
					return err == nil && len(runs.Items) != 0 && runs.Items[0].Trigger.ID == message.ID && runs.Items[0].State == domain.RunSucceeded
				})
				return req
			}
			before := turn("请查看同话题的记录")
			sessions := func() []domain.Session {
				t.Helper()
				page, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				return page.Items
			}
			initial := sessions()
			if len(initial) != 1 || initial[0].ID != before.SessionID || foreign.ThreadID == scope.ThreadID {
				t.Fatal("fixture did not establish one session and a separate thread")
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
				if _, err := f.s.CorrectThread(f.ctx, scope, domain.ThreadCorrectionInput{MessageID: old.ID, ThreadID: foreign.ThreadID}, key("move summarized source")); err != nil {
					t.Fatal(err)
				}
				corrected := turn("复核迁出后的有效约束")
				var correctedPacket struct {
					Summary *contextpack.Summary `json:"summary"`
				}
				if err := json.Unmarshal([]byte(corrected.Prompt), &correctedPacket); err != nil {
					t.Fatal(err)
				}
				correctedAnchor := contextpack.Source{Scope: scope, ID: fact.ID, Sequence: fact.Sequence}
				if strings.Contains(corrected.Prompt, "ARCHIVE-92") || !strings.Contains(corrected.Prompt, "ACTIVE-92") ||
					correctedPacket.Summary == nil || correctedPacket.Summary.CoverageAnchor != correctedAnchor {
					t.Fatal("a moved source leaked or its independently scoped predecessor was lost")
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

func TestFallbackCompactionPreservesHistoryOutsideSummarySources(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "压缩成员", domain.Permanent)
	f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var messages []domain.Message
	var scope domain.Scope
	for i := range 30 {
		label := fmt.Sprintf("讨论记录-%02d", i+1)
		in := domain.MessageInput{ThreadID: scope.ThreadID, Content: label, Routing: domain.RoutePublic}
		if i < 15 {
			in.Content += " " + strings.Repeat("详", 1600)
		}
		if i == 29 {
			in.Routing, in.RecipientMemberIDs = domain.RouteDirect, []domain.ID{worker.ID}
		}
		m := f.message(t, in, key(label)).Message
		scope = m.Scope
		messages = append(messages, m)
		if i == 16 {
			f.publicTopicMessage(t, "新话题：压缩范围外的消息 FOREIGN-73", "压缩范围外的消息 FOREIGN-73", "foreign")
		}
	}
	prev := nextRun(t, f.p)
	last := messages[len(messages)-1]
	waitForContextRun(t, f, scope, worker.ID, last.ID)
	var successor domain.Session
	if _, err := f.s.CompactSession(f.ctx, scope, prev.SessionID, key("replace long history")); err != nil {
		t.Fatal(err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		current, err := r.Session(scope, prev.SessionID)
		if err != nil {
			return err
		}
		if current.DeliveredThroughSequence != last.Sequence || current.CompactionState != domain.CompactionReplaced {
			return fmt.Errorf("fixture did not compact through the delivered chat: sequence=%d state=%s", current.DeliveredThroughSequence, current.CompactionState)
		}
		successor, err = r.MemberSession(scope, worker.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var summary contextpack.Summary
	if err := json.Unmarshal([]byte(successor.CompactionSummaryJSON), &summary); err != nil || successor.ResumedFromID != prev.SessionID {
		t.Fatalf("replacement did not persist a scoped summary: %v", err)
	}
	anchor := contextpack.Source{Scope: scope, ID: successor.CompactedThroughMessageID, Sequence: successor.CompactedThroughSequence}
	if summary.CoverageAnchor != anchor || len(summary.Statements) == 0 {
		t.Fatalf("persisted coverage anchor=%+v summary=%+v", anchor, summary)
	}
	covered := make(map[domain.ID]bool)
	var first int64
	for _, statement := range summary.Statements {
		for _, src := range statement.Sources {
			if src.Scope != scope || src.Sequence > anchor.Sequence || covered[src.ID] {
				t.Fatalf("invalid summary source %+v", src)
			}
			if first == 0 {
				first = src.Sequence
			}
			covered[src.ID] = true
			found := false
			for i, m := range messages {
				if src.ID == m.ID && src.Sequence == m.Sequence && strings.Contains(statement.Text, fmt.Sprintf("讨论记录-%02d", i+1)) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("summary source %+v does not support its excerpt", src)
			}
		}
	}
	if !covered[anchor.ID] {
		t.Fatal("anchor does not have a summary source")
	}
	next := f.message(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: "复核讨论记录", Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{worker.ID}}, key("after fallback")).Message
	req := nextRun(t, f.p)
	var packet struct {
		Summary  *contextpack.Summary `json:"summary"`
		History  []domain.Message     `json:"history"`
		Overflow []contextpack.Source `json:"overflow"`
		Pending  []domain.Message     `json:"pending"`
	}
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if req.SessionID != successor.ID || !reflect.DeepEqual(packet.Summary, &summary) || len(req.Prompt) > 64<<10 ||
		len(packet.Pending) != 1 || packet.Pending[0].ID != next.ID || strings.Contains(req.Prompt, "FOREIGN-73") {
		t.Fatal("replacement input lost its persisted summary, budget, conversation scope or pending message")
	}
	history := make(map[domain.ID]string)
	for _, m := range packet.History {
		history[m.ID] = m.Content
	}
	overflow := make(map[domain.ID]contextpack.Source)
	for _, src := range packet.Overflow {
		overflow[src.ID] = src
	}
	var missing []int64
	for i, m := range messages {
		inRange := m.Sequence >= first && m.Sequence <= anchor.Sequence
		if covered[m.ID] != inRange || (covered[m.ID] && history[m.ID] != "") {
			t.Errorf("message %d did not match its summary coverage", i+1)
		}
		if !covered[m.ID] && history[m.ID] != m.Content && overflow[m.ID] != (contextpack.Source{Scope: scope, ID: m.ID, Sequence: m.Sequence}) {
			missing = append(missing, m.Sequence)
		}
		if i >= len(messages)-8 && history[m.ID] != m.Content {
			t.Errorf("recent message %d lost its full text", i+1)
		}
	}
	if len(missing) != 0 {
		t.Errorf("unrepresented message sequences missing from history and overflow: %v, summary anchor: %d", missing, anchor.Sequence)
	}
}

func TestRepeatedFallbackCompactionCarriesScopedSources(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "压缩成员", domain.Permanent)
	f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{AcceptedAt: &at}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	scope := f.scope
	messages := make([]domain.Message, 0, 94)
	post := func(n int, direct bool) domain.Message {
		t.Helper()
		label := fmt.Sprintf("讨论档案-%02d", n)
		in := domain.MessageInput{Content: label, ThreadID: scope.ThreadID, Routing: domain.RoutePublic}
		if n == 15 {
			in.Content += " " + strings.Repeat("详情", 150) + "仅在原文结尾"
		}
		if n == 93 {
			in.Content += strings.Repeat("x", 63<<10)
		}
		if direct {
			in.Routing, in.RecipientMemberIDs = domain.RouteDirect, []domain.ID{worker.ID}
		}
		m := f.message(t, in, key(label)).Message
		scope = m.Scope
		messages = append(messages, m)
		return m
	}
	foreign := f.publicTopicMessage(t, "新话题：独立材料 FOREIGN-92", "独立材料 FOREIGN-92", "standalone topic").Message
	for n := 1; n < 30; n++ {
		post(n, false)
	}
	if foreign.ThreadID == scope.ThreadID {
		t.Fatal("fixture did not create a separate topic")
	}
	run := func(n int) domain.RunRequest {
		t.Helper()
		m := post(n, true)
		req := nextRun(t, f.p)
		receipt := waitForContextRun(t, f, scope, worker.ID, m.ID).Receipt
		if receipt == nil || receipt.State != domain.RunSucceeded || receipt.AcceptedAt == nil {
			t.Fatalf("message %d has no accepted success receipt: %+v", n, receipt)
		}
		return req
	}
	replace := func(req domain.RunRequest, through, anchorIndex int) domain.Session {
		t.Helper()
		m := key(fmt.Sprintf("replace through %d", through))
		old, err := f.s.CompactSession(f.ctx, scope, req.SessionID, m)
		if err != nil || old.CompactionState != domain.CompactionReplaced || old.CompactionCompletedAt == nil ||
			old.DeliveredThroughSequence != messages[through-1].Sequence {
			t.Fatalf("compaction through %d: %+v, %v", through, old, err)
		}
		page, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		anchor := messages[anchorIndex-1]
		for _, session := range page.Items {
			if session.ResumedFromID == req.SessionID {
				if session.Scope != scope || session.MemberID != worker.ID || session.NativeSessionID != "" ||
					session.CompactedThroughMessageID != anchor.ID || session.CompactedThroughSequence != anchor.Sequence {
					t.Fatalf("successor through message %d (sequence %d): %+v", anchorIndex, anchor.Sequence, session)
				}
				return session
			}
		}
		t.Fatal("replacement session is missing")
		return domain.Session{}
	}
	first := replace(run(30), 30, 22)
	for n := 31; n < 90; n++ {
		post(n, false)
	}
	secondRun := run(90)
	if secondRun.SessionID != first.ID || secondRun.NativeSessionID != "" || !strings.Contains(secondRun.Prompt, "讨论档案-15") {
		t.Fatal("the first successor did not receive the first summary after its sources left the recent window")
	}
	second := replace(secondRun, 90, 82)
	if second.CompactionSummaryJSON == first.CompactionSummaryJSON {
		t.Fatal("successor did not advance the summary")
	}
	req := run(91)
	type contextPacket struct {
		Summary *contextpack.Summary `json:"summary"`
		History []domain.Message     `json:"history"`
		Pending []domain.Message     `json:"pending"`
	}
	decode := func(req domain.RunRequest) (packet contextPacket) {
		t.Helper()
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		return packet
	}
	packet := decode(req)
	if req.SessionID != second.ID || len(req.Prompt) > 64<<10 || packet.Summary == nil ||
		len(packet.Pending) != 1 || packet.Pending[0].ID != messages[90].ID || strings.Contains(req.Prompt, "FOREIGN-92") {
		t.Fatal("the second successor did not receive a bounded, scoped summary and pending message")
	}
	prior := decode(secondRun).Summary
	if prior == nil || len(packet.Summary.Statements) < len(prior.Statements) ||
		!reflect.DeepEqual(packet.Summary.Statements[:len(prior.Statements)], prior.Statements) {
		t.Error("the second successor changed prior observations or their source references")
	}
	anchor := contextpack.Source{Scope: scope, ID: messages[81].ID, Sequence: messages[81].Sequence}
	if packet.Summary.CoverageAnchor != anchor {
		t.Fatalf("summary anchor %+v, want %+v", packet.Summary.CoverageAnchor, anchor)
	}
	var sources, want []contextpack.Source
	for _, statement := range packet.Summary.Statements {
		if statement.Kind != "observation" || len(statement.Sources) != 1 || strings.Contains(statement.Text, "仅在原文结尾") {
			t.Fatalf("historical detail changed in the successor: %+v", statement)
		}
		sources = append(sources, statement.Sources[0])
	}
	for _, m := range append(append([]domain.Message{}, messages[14:22]...), messages[74:82]...) {
		want = append(want, contextpack.Source{Scope: scope, ID: m.ID, Sequence: m.Sequence})
	}
	if !reflect.DeepEqual(sources, want) {
		var sequences []int64
		for _, source := range sources {
			sequences = append(sequences, source.Sequence)
		}
		t.Errorf("summary sources %v, want both ordered windows %d–%d and %d–%d", sequences,
			want[0].Sequence, want[7].Sequence, want[8].Sequence, want[15].Sequence)
	}
	ordinary := make(map[domain.ID]bool)
	for _, m := range packet.History {
		ordinary[m.ID] = true
	}
	for i, m := range messages[41:90] {
		n := i + 42
		if covered := n >= 75 && n <= 82; ordinary[m.ID] == covered {
			t.Errorf("message %d ordinary history presence=%t, summarized=%t", n, ordinary[m.ID], covered)
		}
	}
	page, err := f.s.Sessions(f.ctx, scope, domain.PageQuery{})
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("session chain: count=%d err=%v", len(page.Items), err)
	}
	for _, session := range page.Items {
		if session.ID == first.ID && (session.CompactedThroughMessageID != first.CompactedThroughMessageID ||
			session.CompactionSummaryJSON != first.CompactionSummaryJSON || session.CompactionState != domain.CompactionReplaced) {
			t.Fatal("replacement changed the previous summary audit")
		}
	}
	old := messages[14]
	history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: old.ID})
	if err != nil || len(history.Items) != 1 || history.Items[0].Content != old.Content {
		t.Fatal("old source could not be retrieved in full from its original topic")
	}
	moved := messages[21]
	if _, err := f.s.CorrectThread(f.ctx, scope, domain.ThreadCorrectionInput{MessageID: moved.ID, ThreadID: foreign.ThreadID}, key("move older summary source")); err != nil {
		t.Fatal(err)
	}
	third := replace(req, 91, 83)
	corrected := run(92)
	correctedPacket := decode(corrected)
	latest := messages[82]
	latestSource := contextpack.Source{Scope: scope, ID: latest.ID, Sequence: latest.Sequence}
	if corrected.SessionID != third.ID || correctedPacket.Summary == nil || correctedPacket.Summary.CoverageAnchor != latestSource ||
		strings.Contains(corrected.Prompt, string(moved.ID)) {
		t.Fatal("replacement retained a reclassified source or lost its new coverage anchor")
	}
	want = append(slices.DeleteFunc(want, func(s contextpack.Source) bool { return s.ID == moved.ID }), latestSource)
	sources = sources[:0]
	for _, statement := range correctedPacket.Summary.Statements {
		sources = append(sources, statement.Sources...)
	}
	if !reflect.DeepEqual(sources, want) {
		t.Error("replacement after a correction lost valid sources or duplicated the overlapping window")
	}
	large := run(93)
	largePacket := decode(large)
	if len(large.Prompt) > 64<<10 || len(largePacket.Pending) != 1 || largePacket.Pending[0].Content != messages[92].Content {
		t.Fatal("the historical summary displaced the current request or exceeded its budget")
	}
	if following := decode(run(94)); !reflect.DeepEqual(following.Summary, correctedPacket.Summary) {
		t.Fatal("a large request changed the durable summary")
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
			pending := f.message(t, domain.MessageInput{Content: "继续核对", ThreadID: trigger.ThreadID, RecipientMemberIDs: []domain.ID{worker.ID}}, key("queued")).Message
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
