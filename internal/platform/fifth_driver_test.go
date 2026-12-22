package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
)

type seabirdDriver struct {
	provider.AgentDriver
	provider.AccountAuthChecker
	provider.SessionCompactor
	catalog string
	mu      sync.Mutex
	model   domain.ConnectionModel
}

func (d *seabirdDriver) Spec() domain.DriverSpec {
	spec := d.AgentDriver.Spec()
	spec.Capabilities.Quota, spec.Capabilities.SubscriptionModels, spec.Capabilities.ConnectionConfig = true, true, true
	return spec
}

func (d *seabirdDriver) ReadQuota(ctx context.Context, home string) (domain.AccountQuota, error) {
	if !d.AccountAuthPresent(ctx, home) {
		return domain.AccountQuota{Status: "unknown"}, nil
	}
	data, err := os.ReadFile(filepath.Join(home, "ticket"))
	if err != nil || string(data) != "seabird-fixture" {
		return domain.AccountQuota{}, domain.PreconditionFailed
	}
	return domain.AccountQuota{Status: "ok", Windows: []domain.QuotaWindow{{Key: "five_hour", Minutes: 300, UsedPercent: 32}}}, nil
}

func (d *seabirdDriver) ConfigureConnection(model domain.ConnectionModel) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.model = model
}

func (*seabirdDriver) ConnectionObservation(domain.ProviderStatus) *domain.RouteObservation {
	return nil
}

func (d *seabirdDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	s, err := d.AgentDriver.Probe(ctx)
	if err != nil {
		return s, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.catalog, nil)
	if err != nil {
		return s, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return s, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&s.Models) != nil || len(s.Models) != 2 {
		return s, domain.Unavailable
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s.DriverSpec = d.Spec()
	s.Connection.DefaultModel = domain.ConnectionModel{Provider: "lab", Model: "fast"}
	s.Connection.SelectedModel = d.model
	s.Connection.ResolvedModel = d.model
	if !d.model.Valid() {
		s.Connection.ResolvedModel = s.Connection.DefaultModel
	}
	s.Connection.AccountProvider = "lab"
	s.Connection.ConfigRevision = "local-v1"
	for _, model := range s.Models {
		vendor, name, _ := strings.Cut(model.ID, "/")
		s.Connection.Candidates = append(s.Connection.Candidates, domain.ModelCandidate{ConnectionModel: domain.ConnectionModel{Provider: vendor, Model: name}})
	}
	return s, nil
}

type seabirdFixture struct {
	s        *platform.Service
	registry *provider.DriverRegistry
	account  domain.ProviderAccountStatus
	home     string
}

func openSeabird(t *testing.T) seabirdFixture {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	t.Setenv("HOME", root)
	skills := filepath.Join(root, ".seabird", "skills", "navigation")
	if err := os.MkdirAll(skills, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skills, "SKILL.md"), []byte("---\nname: navigation\ndescription: 海图检查\n---\n# 复核航向\n"), 0600); err != nil {
		t.Fatal(err)
	}
	models := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/models" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode([]domain.ProviderModel{{ID: "lab/fast", Name: "快速", IsDefault: true}, {ID: "lab/reason", Name: "推理"}})
	}))
	t.Cleanup(models.Close)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	driver, err := provider.NewAdapterDriver(provider.AdapterDescriptor{
		ID: "seabird", DisplayName: "海燕", Transport: provider.TransportACP, Path: program, Version: "1.0", NoAccount: true, Timeout: 30 * time.Second,
		Args: []string{"-test.run=^TestSeabirdACPProcess$"}, Env: []string{"AW_SEABIRD_FIXTURE=1", "GORACE=atexit_sleep_ms=0"},
		RuntimeDir: filepath.Join(root, "driver"), NativeSkillDir: ".seabird/skills",
		AccountSpec:  &domain.AccountSpec{HomeEnvVar: "SEABIRD_HOME", CredentialFile: "ticket", LoginCommandTemplate: "SEABIRD_HOME=\"$PWD\" seabird login"},
		Capabilities: domain.DriverCapabilities{Accounts: true, Resume: true, Compact: true, MCPToolRoute: true, Workspace: true, Direct: true},
		ACP:          provider.ACPSpec{CompactMethod: "_seabird/compact"},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := provider.NewDriverRegistry()
	t.Cleanup(func() { _ = registry.Close() })
	if err := registry.Register(&seabirdDriver{AgentDriver: driver, AccountAuthChecker: driver.(provider.AccountAuthChecker), SessionCompactor: driver.(provider.SessionCompactor), catalog: models.URL + "/models"}); err != nil {
		t.Fatal(err)
	}
	s, _ := openGenericEvidenceService(t, root, registry)
	status := readProviderStatus(t, s)
	if len(registry.Specs()) != 1 || status.ID != "seabird" || status.Transport != "acp" || status.Install != domain.InstallPresent ||
		!status.MCPToolRoute || !status.Capabilities.Resume || !status.Capabilities.Compact || !status.Capabilities.Accounts || status.AccountSpec == nil || !status.Capabilities.Quota ||
		len(status.Models) != 2 || status.Models[1].ID != "lab/reason" || !slices.Contains(status.ProtectedHomeEnvVars, "SEABIRD_HOME") {
		t.Fatalf("未取得唯一驱动的完整声明和模型列表: %s %s %+v", status.ID, status.Install, status.Capabilities)
	}
	if _, err := s.SetQuotaSettings(ctx, domain.QuotaSettings{Monitoring: false, Threshold: 80}, key("seabird-manual-quota")); err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateProviderAccount(ctx, domain.ProviderAccountInput{ProviderID: status.ID, Label: "验收账号"}, key("seabird-account"))
	if err != nil || a.AuthPresent || !strings.Contains(a.LoginCommand, status.AccountSpec.LoginCommandTemplate) || !strings.Contains(a.LoginCommand, string(a.ID)) {
		t.Fatalf("账号登录命令或初始凭据状态不符: %v", err)
	}
	home := domain.AccountHome(filepath.Join(root, "data"), a.ID)
	if err := os.WriteFile(filepath.Join(home, "ticket"), []byte("seabird-fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	selected := true
	a, err = s.UpdateProviderAccount(ctx, a.ID, domain.ProviderAccountUpdate{Revision: a.Revision, Default: &selected}, key("seabird-default"))
	if err != nil || !a.AuthPresent || !a.Default {
		t.Fatalf("未识别独立账号: %v", err)
	}
	target := domain.QuotaTarget{ProviderID: status.ID, AccountID: a.ID}
	report, err := s.RefreshQuota(ctx, target)
	if err != nil || !slices.ContainsFunc(report.Items, func(item domain.QuotaItem) bool {
		return item.QuotaTarget == target && item.AuthRevision == a.AuthRevision && item.Status == "ok" && !item.Stale && len(item.Windows) == 1 && item.Windows[0].UsedPercent == 32
	}) {
		t.Fatalf("账号额度未绑定当前凭据版本: %+v %v", report, err)
	}
	return seabirdFixture{s: s, registry: registry, account: a, home: home}
}

func TestFifthDriverBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_FIFTH_DRIVER_E2E") != "1" {
		t.Skip("设置 AW_RUN_FIFTH_DRIVER_E2E=1 运行第五个驱动的浏览器验收")
	}
	env := openSeabird(t)
	runChatBrowser(t, env.s, os.Getenv("AW_FIFTH_DRIVER_EVIDENCE"), "fifth-driver")
	want := domain.ConnectionModel{Provider: "lab", Model: "reason"}
	if s := readProviderStatus(t, env.s); s.Connection.SelectedModel != want || s.Connection.ResolvedModel != want {
		t.Fatal("浏览器选择未保存到当前驱动")
	}
	accounts, err := env.s.ProviderAccounts(t.Context())
	if err != nil || len(accounts) != 2 || !slices.ContainsFunc(accounts, func(a domain.ProviderAccountStatus) bool {
		return a.Label == "浏览器新增" && a.ProviderID == "seabird" && !a.AuthPresent && a.ID != env.account.ID
	}) {
		t.Fatalf("浏览器新增账号未按驱动保存: %v", err)
	}
}

func TestFifthDriverEndToEnd(t *testing.T) {
	env := openSeabird(t)
	ctx, s := t.Context(), env.s
	waitFor(t, func() bool {
		page, err := s.Skills(ctx, domain.Scope{}, "navigation", domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, skill := range page.Items {
			if skill.Source != domain.NativeSkill || skill.SourceURI != "seabird/navigation/SKILL.md" || skill.SourceMissing {
				continue
			}
			detail, err := s.Skill(ctx, domain.Scope{}, skill.ID)
			if err != nil || !strings.Contains(detail.Content, "复核航向") {
				t.Fatalf("原生技能内容不符: %v", err)
			}
			return true
		}
		return false
	})
	f, member := genericEvidenceMember(t, s, "seabird")
	input := member.MemberInput
	input.AccountPolicy = &domain.AccountPolicy{AccountID: env.account.ID}
	input.Model = "lab/reason"
	member, err := s.SaveMember(ctx, f.scope, member.ID, input, key("seabird-model"))
	if err != nil || member.Model != input.Model {
		t.Fatalf("成员模型未保存: %v", err)
	}
	turn := func(prompt string, prev domain.ID, want domain.RunState) domain.AgentRun {
		t.Helper()
		f.message(t, domain.MessageInput{Content: prompt, RecipientMemberIDs: []domain.ID{member.ID}}, key(prompt))
		var run domain.AgentRun
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
			list, err := s.AgentRuns(ctx, f.scope, member.ID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if len(list.Items) == 0 || list.Items[0].ID == prev {
				continue
			}
			run = list.Items[0]
			if run.State == want && (want == domain.RunSucceeded || run.AcceptedAt != nil) {
				return run
			}
			if run.Receipt != nil {
				break
			}
		}
		events, _ := os.ReadFile(filepath.Join(env.home, "events"))
		t.Fatalf("执行未到达 %s，当前 %s，原因 %s，协议事件 %s", want, run.State, run.Reason, events)
		return run
	}
	first := turn("seabird-request-101", "", domain.RunSucceeded)
	if first.Receipt == nil || first.Receipt.Text != "第一轮" || first.Receipt.NativeSessionID != "seabird-session" || first.Receipt.Provider == nil || first.Receipt.Provider.Selection.ID != "seabird" || first.Receipt.Provider.Trust != domain.TrustedLocal {
		t.Fatal("首轮未绑定所选账号的 ACP 会话或错误声明了沙箱")
	}
	second := turn("seabird-request-202", first.ID, domain.RunSucceeded)
	if second.SessionID != first.SessionID || second.Receipt == nil || second.Receipt.NativeSessionID != first.Receipt.NativeSessionID || second.Receipt.Text != "延续第一轮" {
		t.Fatal("第二轮未续接原会话")
	}
	if _, err := s.CompactSession(ctx, f.scope, first.SessionID, key("compact-seabird")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page, err := s.Sessions(ctx, f.scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, session := range page.Items {
			if session.ID != first.SessionID {
				continue
			}
			if session.CompactionError != "" {
				t.Fatalf("压缩未获确认: %s", session.CompactionError)
			}
			return session.CompactionState == domain.CompactionCompleted && session.NativeSessionID == first.Receipt.NativeSessionID
		}
		return false
	})
	third := turn("seabird-request-303", second.ID, domain.RunRunning)
	if third.SessionID != first.SessionID || third.Process.PID <= 1 {
		t.Fatal("压缩后未保留会话或进程身份")
	}
	if _, err := s.CancelAttempt(ctx, f.scope.ProjectID, third.ID, key("cancel-seabird")); err != nil {
		t.Fatal(err)
	}
	stopped := waitProviderRun(t, f, member.ID, domain.RunAborted)
	if stopped.ID != third.ID || stopped.Reply != nil || stopped.Receipt == nil || stopped.Receipt.NativeSessionID != first.Receipt.NativeSessionID {
		t.Fatal("取消后未保留原生会话归属或误发回复")
	}
	if state, err := env.registry.Inspect(ctx, "seabird", third.Process); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("取消后进程状态 %s %v", state, err)
	}
	trace, err := os.ReadFile(filepath.Join(env.home, "events"))
	want := []string{"session/new", "lab/reason", "list_members", "session/resume", "lab/reason", "list_members", "session/resume", "_seabird/compact", "session/resume", "lab/reason", "list_members", "session/cancel"}
	if err != nil || !slices.Equal(strings.Fields(string(trace)), want) {
		t.Fatalf("账号目录未收到预期协议事件: %s %v", trace, err)
	}
	t.Logf("唯一驱动 seabird 已从模型服务拉取 2 个模型，读取原生技能、账号及额度。实际协议事件 %s", strings.Join(want, " → "))
}
