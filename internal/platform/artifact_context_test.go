package platform_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type artifactContextProvider struct {
	*testProvider
	compactions chan domain.RunRequest
}

func (p artifactContextProvider) Compact(_ context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	p.compactions <- req
	return domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: req.NativeSessionID}, nil
}

func TestArtifactGrantRevocationDropsNativeContext(t *testing.T) {
	for _, tc := range []struct {
		name               string
		alreadyCompacted   bool
		compactAfterRevoke bool
		live               bool
		legacy             bool
	}{
		{name: "ordinary-chat"},
		{name: "resume-after-native-compaction", alreadyCompacted: true},
		{name: "native-compaction", alreadyCompacted: true, compactAfterRevoke: true},
		{name: "grant-created-and-revoked-in-one-turn", live: true},
		{name: "legacy-chat", legacy: true},
		{name: "legacy-native-compaction", alreadyCompacted: true, compactAfterRevoke: true, legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			p := artifactContextProvider{testProvider: f.p, compactions: make(chan domain.RunRequest, 2)}
			ready, release := make(chan struct{}, 1), make(chan struct{}, 1)
			var started atomic.Int32
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				native := req.NativeSessionID
				if native == "" {
					native = fmt.Sprintf("stub-native-%d", started.Add(1))
				}
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: native}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				ready <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
				}
				return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, NativeSessionID: native}, nil
			}
			s, err := platform.New(platform.Config{DataDir: t.TempDir(), MessageRouter: testMessageRouter(fixtureDiscussion),
				MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, SummaryGateway: summaryGatewayFunc(fixtureSummary)}, f.db, p)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			f.s = s
			h := sliceRoutes(t, f)
			worker := f.member(t, "接收成员", domain.Permanent)
			other := f.member(t, "其他成员", domain.Permanent)
			scope := f.message(t, domain.MessageInput{Content: "普通讨论", Routing: domain.RoutePublic}, key("thread")).Message.Scope
			source := sliceChannel(t, f, true).scope
			secret := "外部成果正文 FROST-72"
			v, err := s.PublishArtifact(f.ctx, source, domain.PublishInput{Name: "固定版本", Content: &secret}, key("publish"))
			if err != nil {
				t.Fatal(err)
			}
			ref := domain.ArtifactRef{ArtifactID: v.ArtifactID, VersionID: v.ID}
			grant := func(member domain.ID) domain.ID {
				t.Helper()
				in := domain.ArtifactReadGrantInput{SourceChannel: domain.SourceChannel{SourceProjectID: source.ProjectID, SourceChannelID: source.ChannelID},
					ThreadID: scope.ThreadID, RecipientMemberID: member, ArtifactID: ref.ArtifactID, VersionID: ref.VersionID}
				g, err := s.GrantArtifactRead(f.ctx, scope, in, key("grant:"+string(member)))
				if err != nil {
					t.Fatal(err)
				}
				return g.ID
			}
			revoke := func(id domain.ID) {
				t.Helper()
				g, err := s.RevokeArtifactRead(f.ctx, scope, id, key("revoke:"+string(id)))
				if err != nil || g.Status != domain.GrantRevoked {
					t.Fatalf("revoked grant status=%s err=%v", g.Status, err)
				}
			}
			var grantID domain.ID
			if !tc.live {
				grantID = grant(worker.ID)
			}
			otherGrant := grant(other.ID)
			if err := s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			turn := func(label string) (domain.RunRequest, domain.Message) {
				t.Helper()
				m := f.message(t, domain.MessageInput{ThreadID: scope.ThreadID, Content: label, Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{worker.ID}}, key(label)).Message
				req := nextRun(t, f.p)
				select {
				case <-ready:
				case <-time.After(4 * time.Second):
					t.Fatal("provider did not accept the chat turn")
				}
				id, err := s.AuthenticateMember(f.ctx, req.MCPToken)
				if err != nil || id.TaskID != "" || id.Scope != scope || id.MemberID != worker.ID {
					t.Fatalf("chat execution identity=%+v err=%v", id, err)
				}
				return req, m
			}
			finish := func(m domain.Message) domain.AgentRun {
				t.Helper()
				release <- struct{}{}
				return waitForContextRun(t, f, scope, worker.ID, m.ID)
			}
			first, message := turn("查看当前资料")
			if tc.live {
				grantID = grant(worker.ID)
			}
			args := domain.ToolReadArtifactInput{ArtifactRef: ref, ReadGrantID: grantID}
			if !strings.Contains(sliceMCP(t, h, first.MCPToken, args), secret) {
				t.Fatal("ordinary chat could not read the explicitly granted external version")
			}
			if tc.live {
				revoke(grantID)
			}
			original := finish(message)
			if original.Receipt == nil || original.Receipt.NativeSessionID == "" {
				t.Fatal("first run did not persist a native receipt")
			}
			native := original.Receipt.NativeSessionID
			saved := func() domain.Session {
				t.Helper()
				var session domain.Session
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					var err error
					session, err = r.Session(scope, first.SessionID)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return session
			}
			if !tc.live {
				revoke(otherGrant)
				next, m := turn("继续普通讨论")
				if next.NativeSessionID != native || !strings.Contains(next.Prompt, `"after_sequence":`) {
					t.Fatal("revoking another member's grant broke this member's continuation")
				}
				finish(m)
				if tc.alreadyCompacted {
					if _, err := s.CompactSession(f.ctx, scope, first.SessionID, key("compact authorized")); err != nil {
						t.Fatal(err)
					}
					waitFor(t, func() bool { return saved().CompactionState == domain.CompactionCompleted })
					if req := <-p.compactions; req.NativeSessionID != native {
						t.Fatalf("authorized compaction received native session %q", req.NativeSessionID)
					}
				}
				revoke(grantID)
			}
			if tc.legacy {
				old := saved()
				old.ContextRevision = old.ContextRevision[strings.LastIndexByte(old.ContextRevision, ':')+1:]
				if tc.alreadyCompacted {
					old.ContextRevision = "compacted:" + old.ContextRevision
				}
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveSession(old) }); err != nil {
					t.Fatal(err)
				}
			}
			if tc.compactAfterRevoke {
				if _, err := s.CompactSession(f.ctx, scope, first.SessionID, key("compact revoked")); err != nil {
					t.Fatal(err)
				}
				waitFor(t, func() bool { return saved().CompactionState != domain.CompactionRequested })
				select {
				case req := <-p.compactions:
					t.Errorf("revoked grant still allowed provider compaction of %q", req.NativeSessionID)
				default:
				}
				if old := saved(); old.CompactionState != domain.CompactionReplaced || old.NativeSessionID != native {
					t.Errorf("expected replacement with retained native evidence, got state=%s native=%q", old.CompactionState, old.NativeSessionID)
				}
			}
			next, nextMessage := turn("撤权后的普通讨论")
			if next.NativeSessionID != "" || strings.Contains(next.Prompt, `"after_sequence":`) || !strings.Contains(next.Prompt, `"responsibility":`) {
				t.Errorf("revoked grant still allowed continuation of %q instead of a fresh baseline", next.NativeSessionID)
			}
			if strings.Contains(next.Prompt, secret) || strings.Contains(sliceMCP(t, h, next.MCPToken, args), secret) {
				t.Error("the next chat turn could still read the revoked external version")
			}
			finish(nextMessage)
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				t, err := r.Turn(original.ID)
				if err != nil || t.Receipt == nil || t.Receipt.NativeSessionID != native {
					return fmt.Errorf("original native receipt was lost: %v", err)
				}
				retained, err := r.ArtifactVersion(source, ref)
				if err != nil || retained.BlobHash != v.BlobHash {
					return fmt.Errorf("source version was lost: %v", err)
				}
				g, err := r.ArtifactGrantRecord(scope, grantID)
				if err != nil || g.Status != domain.GrantRevoked || g.VersionID != ref.VersionID {
					return fmt.Errorf("revoked grant no longer points at the source version: %v", err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func waitForContextRun(t *testing.T, f fixture, scope domain.Scope, member, message domain.ID) (run domain.AgentRun) {
	t.Helper()
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, scope, member, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.Trigger != nil && item.Trigger.ID == message && item.State == domain.RunSucceeded {
				run = item
				return true
			}
		}
		return false
	})
	return run
}

func TestCompactionPassesMemberModelAndThinkingLevel(t *testing.T) {
	f := newFixture(t)
	p := artifactContextProvider{testProvider: f.p, compactions: make(chan domain.RunRequest, 1)}
	s, err := platform.New(platform.Config{DataDir: t.TempDir(), MessageRouter: testMessageRouter(fixtureDiscussion)}, f.db, p)
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	member, err := s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
		Name:          "自定义模型成员",
		Role:          "讨论",
		ProviderID:    "test",
		Model:         "offline-other/custom-model",
		ThinkingLevel: "high",
		Lifecycle:     domain.Permanent,
	}, key("custom-model-member"))
	if err != nil {
		t.Fatal(err)
	}
	first := f.message(t, domain.MessageInput{Content: "压缩前对话", RecipientMemberIDs: []domain.ID{member.ID}}, key("before-compact"))
	runReq := nextRun(t, f.p)
	if runReq.Model != member.Model || runReq.ThinkingLevel != member.ThinkingLevel {
		t.Fatalf("initial run model/thinking = %q/%q, want %q/%q", runReq.Model, runReq.ThinkingLevel, member.Model, member.ThinkingLevel)
	}
	waitForContextRun(t, f, first.Message.Scope, member.ID, first.Message.ID)
	sessions, err := s.Sessions(f.ctx, first.Message.Scope, domain.PageQuery{})
	if err != nil || len(sessions.Items) != 1 {
		t.Fatalf("sessions = %+v (%v)", sessions, err)
	}
	if _, err := s.CompactSession(f.ctx, first.Message.Scope, sessions.Items[0].ID, key("compact-custom-model")); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-p.compactions:
		if req.Model != member.Model || req.ThinkingLevel != member.ThinkingLevel {
			t.Fatalf("compact request model/thinking = %q/%q, want %q/%q", req.Model, req.ThinkingLevel, member.Model, member.ThinkingLevel)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for provider.Compact")
	}
}
