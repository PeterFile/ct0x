package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
)

type compactionProvider struct {
	*testProvider
	compact func(context.Context) domain.CompactionReceipt
}

func (p compactionProvider) Compact(ctx context.Context, _ domain.RunRequest) (domain.CompactionReceipt, error) {
	return p.compact(ctx), nil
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
				service, err := platform.New(platform.Config{DataDir: data}, disk, provider)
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
