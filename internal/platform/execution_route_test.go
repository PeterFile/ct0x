package platform_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type accountRunProvider struct {
	*testProvider
	accountTestCatalog
	compactions chan domain.RunRequest
}

type accountTestCatalog interface {
	domain.DriverCatalog
	AccountAuthPresent(context.Context, string, string) bool
}

func (p accountRunProvider) Probe(context.Context) ([]domain.ProviderStatus, error) {
	status := installedProvider
	status.DriverSpec, _ = p.Spec("codex")
	status.Account = domain.AccountUnknown
	return []domain.ProviderStatus{status}, nil
}

func (p accountRunProvider) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	p.compactions <- req
	return p.testProvider.Compact(ctx, req)
}

func TestDefaultAccountBindsTurnsAndCompactions(t *testing.T) {
	f := newFixture(t)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	adapter := accountRunProvider{testProvider: f.p, accountTestCatalog: testBuiltinRegistry(t, nil, t.TempDir()), compactions: make(chan domain.RunRequest, 2)}
	s, err := platform.New(f.serviceConfig, f.db, adapter)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f.s = s
	member, err := s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "甲", ProviderID: "codex", Role: "协作", Lifecycle: domain.Permanent, Model: "model"}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	choose := func(label string) domain.ProviderAccountStatus {
		t.Helper()
		a, err := s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: "codex", Label: label}, key("create "+label))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.serviceConfig.DataDir, "accounts", string(a.ID), "auth.json"), []byte(`{"fixture":true}`), 0600); err != nil {
			t.Fatal(err)
		}
		selected := true
		a, err = s.UpdateProviderAccount(f.ctx, a.ID, domain.ProviderAccountUpdate{Revision: a.Revision, Default: &selected}, key("choose "+label))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	send := func(message string, a domain.ProviderAccountStatus) (domain.RunRequest, domain.ID) {
		t.Helper()
		f.message(t, domain.MessageInput{Content: message, RecipientMemberIDs: []domain.ID{member.ID}}, key(message))
		req := nextRun(t, f.p)
		if req.AccountID != a.ID || req.AccountRevision != a.AuthRevision || req.Model != "model" ||
			req.AccountHome != filepath.Join(sDataDir(t, f.serviceConfig.DataDir), "accounts", string(a.ID)) {
			t.Fatalf("账号选择错误 %q %d %q %q", req.AccountID, req.AccountRevision, req.AccountHome, req.Model)
		}
		var turnID domain.ID
		waitFor(t, func() bool {
			runs, err := s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) == 0 || runs.Items[0].SessionID != req.SessionID || runs.Items[0].State != domain.RunSucceeded {
				return false
			}
			turnID = runs.Items[0].ID
			return true
		})
		return req, turnID
	}
	first := choose("工作")
	initial, turn := send("保留蓝色标签", first)
	if _, err := s.CompactSession(f.ctx, f.scope, initial.SessionID, key("compact")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		sessions, err := s.Sessions(f.ctx, f.scope, domain.PageQuery{})
		return err == nil && len(sessions.Items) == 1 && sessions.Items[0].CompactionState == domain.CompactionCompleted
	})
	select {
	case req := <-adapter.compactions:
		if req.AccountID != first.ID || req.AccountRevision != first.AuthRevision || req.AccountHome != initial.AccountHome || req.NativeSessionID != "native" {
			t.Fatal("压缩未使用原账号与会话")
		}
	default:
		t.Fatal("未调用原生压缩")
	}
	label := "新名称"
	first, err = s.UpdateProviderAccount(f.ctx, first.ID, domain.ProviderAccountUpdate{Revision: first.Revision, Label: &label}, key("rename"))
	if err != nil {
		t.Fatal(err)
	}
	resumed, _ := send("继续讨论颜色", first)
	if resumed.SessionID != initial.SessionID || resumed.NativeSessionID != "native" {
		t.Fatal("改名不应丢失原会话")
	}
	second := choose("备用")
	switched, _ := send("标签是什么颜色", second)
	if switched.SessionID == initial.SessionID || switched.NativeSessionID != "" || !strings.Contains(switched.Prompt, "保留蓝色标签") {
		t.Fatal("换号后必须重建会话并带上原消息")
	}
	second, err = s.UpdateProviderAccount(f.ctx, second.ID, domain.ProviderAccountUpdate{Revision: second.Revision, Reauth: true}, key("reauth"))
	if err != nil {
		t.Fatal(err)
	}
	reauth, _ := send("重新登录后继续", second)
	if reauth.SessionID == switched.SessionID || reauth.NativeSessionID != "" {
		t.Fatal("重新登录后复用了旧会话")
	}
	trace, err := s.AgentRunTrace(f.ctx, turn)
	if err != nil || len(trace.Runs) != 1 || trace.Runs[0].Model != "model" || trace.Stats.Usage.Aggregates != 1 {
		t.Fatalf("切换账号后追踪缺少原执行模型或用量 %+v %v", trace, err)
	}
	usage, err := s.Usage(f.ctx, domain.UsageQuery{AccountID: first.ID})
	if err != nil || len(usage.Items) != 2 || usage.Totals.Aggregates != 2 || usage.Items[0].AccountName != label ||
		usage.Items[0].Model != "model" || len(usage.Rankings["account"]) != 1 || usage.Rankings["account"][0].ID != string(first.ID) {
		t.Fatalf("原账号的用量归属错误 %+v %v", usage, err)
	}
	if _, err = s.RemoveProviderAccount(f.ctx, second.ID, second.Revision, key("remove")); err != nil {
		t.Fatal(err)
	}
	usage, err = s.Usage(f.ctx, domain.UsageQuery{AccountID: second.ID})
	if err != nil || len(usage.Items) != 2 || !strings.HasPrefix(usage.Items[0].AccountName, "已移除账号") || usage.Items[1].AccountID != second.ID {
		t.Fatalf("账号移除后丢失了历史记录 %+v %v", usage, err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		route, err := r.TurnRoute(turn)
		if err == nil && (route.AccountID != first.ID || route.AccountRevision != 1 || route.Model != "model" || route.ProviderID != "codex") {
			t.Errorf("历史路线错误 %+v", route)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func sDataDir(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}
