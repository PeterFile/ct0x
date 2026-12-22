package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestProviderProbePersistsIncompleteInstallationObservations(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{}}
	root := t.TempDir()
	p.selected.Store(installedProvider)
	s, _ := openProviderStatusService(t, root, p)
	ctx := context.Background()
	for _, input := range []struct {
		install       domain.InstallState
		path, version string
	}{
		{domain.InstallMissing, "", ""},
		{domain.InstallIncompatible, "/provider/incompatible", ""},
		{domain.InstallIncompatible, "/provider/incompatible", "0.1.0"},
	} {
		want := domain.ProviderStatus{
			DriverSpec:   domain.DriverSpec{ID: "test", DisplayName: "Test", Transport: "rpc"},
			Install:      input.install,
			Path:         input.path,
			Version:      input.version,
			Account:      domain.AccountUnknown,
			Connectivity: domain.ConnectivityUnchecked,
			CheckedAt:    time.Unix(200, 0).UTC(),
		}
		p.selected.Store(want)
		statuses, err := s.ReprobeProviders(ctx)
		if err != nil || len(statuses) != 1 || statuses[0].Selection() != want.Selection() || statuses[0].Install != want.Install {
			t.Fatalf("probe observed %+v, %v, want %+v", statuses, err, want)
		}
		db, err := store.Open(filepath.Join(root, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		err = db.View(ctx, func(r domain.Reader) error {
			actual, err := r.ProviderObservation(want.ID)
			if err != nil {
				return err
			}
			if actual.Install != want.Install || actual.Selection() != want.Selection() || actual.CheckedAt != want.CheckedAt {
				t.Errorf("stored %+v, want %+v", actual, want)
			}
			return nil
		})
		if err != nil {
			t.Errorf("read persisted %s observation at %q version %q: %v", input.install, input.path, input.version, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProviderSelectionKeepsUncheckedStatusAndRetriesCurrentChoice(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	p := &selectionTestProvider{statusTestProvider: &statusTestProvider{testProvider: &testProvider{}}}
	p.selected.Store(installedProvider)
	s, _ := openProviderStatusService(t, root, p)
	db, err := store.Open(filepath.Join(root, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	b := domain.ProviderBinary{Path: "/provider/b", Version: "2"}
	c := domain.ProviderBinary{Path: "/provider/c", Version: "3"}
	const id = "test"
	assertUnchecked := func(status domain.ProviderStatus, choice domain.ProviderBinary) {
		t.Helper()
		install := domain.InstallPresent
		if choice.Path == "" {
			install = domain.InstallUnchecked
		}
		if status.ID != id || status.Path != choice.Path || status.Version != choice.Version || status.Install != install ||
			status.Account != domain.AccountUnknown || status.Connectivity != domain.ConnectivityUnchecked || status.ConnectivityEvidence != nil ||
			status.ObservedCapabilities != (domain.AdapterCapabilities{}) || status.CapabilityObservedAt != nil || status.TrustObservedAt != nil ||
			!status.CheckedAt.IsZero() {
			t.Errorf("unchecked status for %+v = %+v, want install=%q", choice, status, install)
		}
	}
	assertVisible := func(choice domain.ProviderBinary) {
		t.Helper()
		statuses, err := s.Providers(ctx)
		if err != nil || len(statuses) != 1 {
			t.Errorf("visible statuses for %+v = %+v, %v", choice, statuses, err)
			return
		}
		assertUnchecked(statuses[0], choice)
	}
	assertPersisted := func(choice domain.ProviderBinary) {
		t.Helper()
		if err := db.View(ctx, func(r domain.Reader) error {
			choices, err := r.ProviderChoices()
			if err != nil {
				return err
			}
			if choices[id].ProviderBinary != choice {
				t.Errorf("persisted choice = %+v, want %+v", choices[id], choice)
			}
			status, err := r.ProviderObservation(id)
			if err == nil {
				assertUnchecked(status, choice)
			}
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	calls := map[domain.ProviderBinary]int{}
	p.probe = func(choice domain.ProviderBinary) (domain.ProviderStatus, error) {
		calls[choice]++
		if calls[choice] == 1 {
			assertVisible(choice)
			return installedProvider, context.DeadlineExceeded
		}
		status := installedProvider
		if choice.Path != "" {
			status.Path, status.Version = choice.Path, choice.Version
		}
		return status, nil
	}
	selectBinary := func(choice domain.ProviderBinary, mutation domain.Mutation) {
		t.Helper()
		if receipt, err := s.SelectProviderBinary(ctx, id, choice, mutation); err != nil || receipt != choice {
			t.Fatalf("selection receipt = %+v, %v; want %+v", receipt, err, choice)
		}
	}
	bKey, cKey := key("select-b"), key("select-c")
	selectBinary(b, bKey)
	assertVisible(b)
	assertPersisted(b)
	selectBinary(b, bKey)
	selectBinary(b, bKey)
	if status, err := s.Providers(ctx); err != nil || len(status) != 1 || status[0].Path != b.Path || status[0].Account != domain.AccountLoggedIn {
		t.Errorf("retry did not revalidate the selected account: %+v, %v", status, err)
	}
	if calls[b] != 2 {
		t.Errorf("selected binary was probed %d times, want 2", calls[b])
	}
	selectBinary(c, cKey)
	selectBinary(b, bKey)
	assertVisible(c)
	assertPersisted(c)
	if calls[b] != 2 || calls[c] != 1 {
		t.Errorf("superseded replay changed probe calls: %+v", calls)
	}
	clear, clearKey := domain.ProviderBinary{}, key("clear")
	selectBinary(clear, clearKey)
	assertVisible(clear)
	assertPersisted(clear)
	selectBinary(clear, clearKey)
	selectBinary(clear, clearKey)
	if status := readProviderStatus(t, s); status.Install != domain.InstallPresent || status.Path != installedProvider.Path ||
		status.Account != domain.AccountLoggedIn || calls[clear] != 2 {
		t.Errorf("retry after clearing did not revalidate the default installation: %+v, probes=%d", status, calls[clear])
	}
}

func TestProviderSandboxFollowsLatestTrustObservation(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
	next := make(chan map[string]any, 1)
	p.run = func(_ context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		r := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "完成"}
		if err := event(domain.ProviderEvent{Process: &process}); err != nil {
			return r, err
		}
		return r, setEvidence(&r, "provider", <-next)
	}
	f, _, _ := newProviderStatusService(t, p)
	member := f.member(t, "执行者", domain.Permanent)
	for i, tc := range []struct {
		trust domain.TrustLevel
		at    int64
		want  bool
	}{
		{domain.ProviderSandbox, 120, true},
		{domain.TrustedLocal, 140, false},
		{domain.ProviderSandbox, 130, false},
	} {
		next <- providerObservation(installedProvider, "", tc.trust, tc.at)
		id := fmt.Sprintf("sandbox-%d", i)
		f.message(t, domain.MessageInput{Content: id, RecipientMemberIDs: []domain.ID{member.ID}}, key(id))
		nextRun(t, f.p)
		waitFor(t, func() bool {
			runs, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
			return err == nil && len(runs.Items) == i+1 && runs.Items[0].State == domain.RunSucceeded
		})
		statuses, err := f.s.ReprobeProviders(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := statuses[0]; got.ObservedCapabilities.Sandbox != tc.want || (got.Trust == domain.ProviderSandbox) != tc.want {
			t.Errorf("observation %d gave trust=%s sandbox=%t, want sandbox=%t", tc.at, got.Trust, got.ObservedCapabilities.Sandbox, tc.want)
		}
	}
}

type statusTestProvider struct {
	*testProvider
	selected atomic.Value
	compact  func(context.Context) (domain.CompactionReceipt, error)
}

type selectionTestProvider struct {
	*statusTestProvider
	choices map[string]domain.ProviderChoice
	probe   func(domain.ProviderBinary) (domain.ProviderStatus, error)
}

func (*selectionTestProvider) ProviderInstallations(context.Context) ([]domain.ProviderInstallations, error) {
	return nil, nil
}

func (*selectionTestProvider) BindProviderChoice(_ context.Context, _ string, input domain.ProviderBinary) (domain.ProviderChoice, error) {
	return domain.ProviderChoice{ProviderBinary: input, ContentSHA256: strings.Repeat("a", 64)}, nil
}

func (p *selectionTestProvider) UseProviderChoices(choices map[string]domain.ProviderChoice) {
	p.choices = choices
}

func (p *selectionTestProvider) ProbeProvider(_ context.Context, id string) (domain.ProviderStatus, error) {
	return p.probe(p.choices[id].ProviderBinary)
}

func (p *statusTestProvider) Probe(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{p.selected.Load().(domain.ProviderStatus)}, nil
}

func (p *statusTestProvider) Compact(ctx context.Context, _ domain.RunRequest) (domain.CompactionReceipt, error) {
	return p.compact(ctx)
}

var installedProvider = domain.ProviderStatus{
	DriverSpec:           domain.DriverSpec{ID: "test", DisplayName: "Test", Transport: "rpc", Capabilities: domain.DriverCapabilities{Resume: true}},
	Path:                 "/provider/a",
	Version:              "1",
	Install:              domain.InstallPresent,
	ExecutableIdentity:   "fixture-a",
	Account:              domain.AccountLoggedIn,
	Connectivity:         domain.ConnectivityUnchecked,
	ObservedCapabilities: domain.AdapterCapabilities{Resume: true},
	CheckedAt:            time.Unix(100, 0).UTC(),
}

func providerObservation(status domain.ProviderStatus, outcome string, trust domain.TrustLevel, second int64) map[string]any {
	return map[string]any{
		"selection": status.Selection(),
		"outcome":   outcome, "trust": trust, "observed_at": time.Unix(second, 0).UTC(),
	}
}

func setEvidence(out any, field string, observation any) error {
	data, err := json.Marshal(map[string]any{field: observation})
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func openProviderStatusService(t *testing.T, root string, p domain.Provider) (*platform.Service, func()) {
	t.Helper()
	s, closeService := prepareProviderStatusService(t, root, p)
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, closeService
}

func prepareProviderStatusService(t *testing.T, root string, p domain.Provider) (*platform.Service, func()) {
	t.Helper()
	db, err := store.Open(filepath.Join(root, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: filepath.Join(root, "data"), MaxActive: 2,
		MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath}, db, p)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	closeService := func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(closeService)
	return s, closeService
}

func newProviderStatusService(t *testing.T, p *statusTestProvider) (fixture, string, func()) {
	t.Helper()
	f, root, closeService := prepareProviderStatusFixture(t, p)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	return f, root, closeService
}

func prepareProviderStatusFixture(t *testing.T, p *statusTestProvider) (fixture, string, func()) {
	t.Helper()
	root := t.TempDir()
	p.selected.Store(installedProvider)
	s, closeService := prepareProviderStatusService(t, root, p)
	ctx := context.Background()
	project, err := s.CreateProject(ctx, domain.ProjectInput{Name: "提供方证据", RootPath: t.TempDir()}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := s.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "测试"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	return fixture{ctx: ctx, s: s, p: p.testProvider, scope: domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}}, root, closeService
}

func readProviderStatus(t *testing.T, s *platform.Service) domain.ProviderStatus {
	t.Helper()
	result, err := s.Providers(context.Background())
	if err != nil || len(result) != 1 {
		t.Fatalf("provider status count=%d error=%v", len(result), err)
	}
	return result[0]
}

func waitProviderRun(t *testing.T, f fixture, member domain.ID, state domain.RunState) domain.AgentRun {
	t.Helper()
	var result domain.AgentRun
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, member, domain.PageQuery{})
		if err != nil || len(runs.Items) == 0 || runs.Items[0].State != state {
			return false
		}
		result = runs.Items[0]
		return true
	})
	return result
}

func assertProviderObservation(t *testing.T, got domain.ProviderStatus, connectivity domain.ConnectivityState, usage, mcp, compact, sandbox bool) {
	t.Helper()
	if got.Connectivity != connectivity || got.ObservedCapabilities.Usage != usage || got.ObservedCapabilities.MCP != mcp ||
		got.ObservedCapabilities.Compact != compact || got.ObservedCapabilities.Sandbox != sandbox || got.ObservedCapabilities.AppendInput {
		t.Errorf("connectivity=%s usage=%t mcp=%t compact=%t sandbox=%t append_input=%t; want %s/%t/%t/%t/%t/false",
			got.Connectivity, got.ObservedCapabilities.Usage, got.ObservedCapabilities.MCP, got.ObservedCapabilities.Compact, got.ObservedCapabilities.Sandbox,
			got.ObservedCapabilities.AppendInput, connectivity, usage, mcp, compact, sandbox)
	}
}

func TestProviderSnapshotsSurviveRestartOnlyForExactSelection(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
	p.run = func(_ context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		r := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "完成", Usage: &domain.Usage{InputTokens: 1}}
		if err := event(domain.ProviderEvent{Process: &process}); err != nil {
			return r, err
		}
		return r, setEvidence(&r, "provider", providerObservation(installedProvider, "model_response", domain.TrustedLocal, 110))
	}
	f, root, shutdown := newProviderStatusService(t, p)
	member := f.member(t, "执行者", domain.Permanent)
	f.message(t, domain.MessageInput{Content: "开始", RecipientMemberIDs: []domain.ID{member.ID}}, key("run"))
	waitProviderRun(t, f, member.ID, domain.RunSucceeded)
	shutdown()
	restarted, _ := openProviderStatusService(t, root, p)
	got := readProviderStatus(t, restarted)
	assertProviderObservation(t, got, domain.ConnectivityAvailable, true, false, false, false)
	if err := checkProviderStatusEvidence(got, "model_response", 110, domain.TrustedLocal); err != nil {
		t.Error(err)
	}
	for _, change := range []struct{ path, version, transport, identity string }{
		{"/provider/b", "1", "rpc", "fixture-a"}, {"/provider/a", "2", "rpc", "fixture-a"},
		{"/provider/a", "1", "stdio", "fixture-a"}, {"/provider/a", "1", "rpc", "fixture-b"},
	} {
		next := installedProvider
		next.Path, next.Version, next.Transport, next.ExecutableIdentity = change.path, change.version, change.transport, change.identity
		p.selected.Store(next)
		statuses, err := restarted.ReprobeProviders(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		assertProviderObservation(t, statuses[0], domain.ConnectivityUnchecked, false, false, false, false)
	}
	p.selected.Store(installedProvider)
	reselected, err := restarted.ReprobeProviders(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertProviderObservation(t, reselected[0], domain.ConnectivityAvailable, true, false, false, false)
}

func TestProviderPromptCacheEvidenceUsesObservedModel(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
	observations := make(chan domain.ProviderRunEvidence, 1)
	p.run = func(ctx context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		select {
		case evidence := <-observations:
			accepted := time.Now().UTC()
			if err := event(domain.ProviderEvent{Process: &process, Selection: evidence.Selection, AcceptedAt: &accepted}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "完成",
				Usage: &domain.Usage{InputTokens: 1}, Provider: &evidence}, nil
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
	}
	f, _, _ := newProviderStatusService(t, p)
	status := installedProvider
	status.ID = "orbit"
	status.Capabilities.ConnectionConfig = true
	status.Connection.ResolvedModel = domain.ConnectionModel{Provider: "fixture", Model: "observed"}
	status.Connection.AccountProvider = status.Connection.ResolvedModel.Provider
	p.selected.Store(status)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
		Name: "执行者", Role: "协作", ProviderID: status.ID, Lifecycle: domain.Permanent,
	}, key("connection member"))
	if err != nil {
		t.Fatal(err)
	}
	for i, next := range []struct {
		model   string
		applied *bool
		want    bool
	}{
		{"observed", new(true), true},
		{"observed", nil, true},
		{"other", new(false), true},
		{"observed", new(false), false},
	} {
		at := time.Unix(int64(120+i), 0).UTC()
		observations <- domain.ProviderRunEvidence{
			Selection: status.Selection(), ObservedAt: at, Outcome: domain.ModelResponse, PromptCacheKeyApplied: next.applied,
			Connection: domain.ConnectionEvidence{
				ResolvedModel:   domain.ConnectionModel{Provider: status.Connection.AccountProvider, Model: next.model},
				AccountProvider: status.Connection.AccountProvider,
			},
		}
		message := fmt.Sprintf("请讨论 %d", i)
		f.message(t, domain.MessageInput{Content: message, RecipientMemberIDs: []domain.ID{member.ID}}, key(message))
		select {
		case <-p.runs:
		case <-time.After(5 * time.Second):
			t.Fatal("connection run did not start")
		}
		waitFor(t, func() bool {
			actual := readProviderStatus(t, f.s)
			return actual.CapabilityObservedAt != nil && actual.CapabilityObservedAt.Equal(at)
		})
		actual := readProviderStatus(t, f.s)
		if actual.ObservedCapabilities.PromptCacheKey != next.want {
			t.Fatalf("run %d capability is %t, want %t", i, actual.ObservedCapabilities.PromptCacheKey, next.want)
		}
		if last := actual.Connection.LastRun; last == nil || last.Connection.ResolvedModel.Model != next.model ||
			!last.ObservedAt.Equal(at) || actual.Connection.ResolvedModel != status.Connection.ResolvedModel {
			t.Fatalf("run %d model evidence wrong: %+v", i, actual.Connection.LastRun)
		}
	}
	status.Connection.ConfigRevision = "replacement"
	p.selected.Store(status)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	actual := readProviderStatus(t, f.s)
	if actual.Connectivity != domain.ConnectivityUnchecked || actual.ConnectivityEvidence != nil || actual.Connection.LastRun == nil || actual.Connection.LastRun.Connection.ResolvedModel.Model != "observed" {
		t.Fatal("changed gateway lost receipt or inherited stale connectivity")
	}
}

func TestNonPiProviderPromptCacheEvidenceAndReprobePersistence(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
	observations := make(chan domain.ProviderRunEvidence, 1)
	p.run = func(ctx context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		select {
		case evidence := <-observations:
			if err := event(domain.ProviderEvent{Process: &process, Selection: evidence.Selection}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "完成",
				Usage: &domain.Usage{InputTokens: 1}, Provider: &evidence}, nil
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
	}
	claudeStatus := domain.ProviderStatus{
		DriverSpec:         domain.DriverSpec{ID: "claude", DisplayName: "Claude Code", Transport: "stream-json"},
		Path:               "/provider/claude",
		Version:            "2.1.331",
		ExecutableIdentity: "claude-exec-1",
		Install:            domain.InstallPresent,
		Account:            domain.AccountLoggedIn,
		Connectivity:       domain.ConnectivityUnchecked,
		CheckedAt:          time.Unix(100, 0).UTC(),
	}
	f, _, _ := newProviderStatusService(t, p)
	p.selected.Store(claudeStatus)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
		Name: "Claude成员", Role: "协作", ProviderID: claudeStatus.ID, Lifecycle: domain.Permanent,
	}, key("claude member"))
	if err != nil {
		t.Fatal(err)
	}
	for i, next := range []struct {
		applied *bool
		want    bool
	}{
		{new(true), true},
		{nil, true},
		{new(false), false},
	} {
		at := time.Unix(int64(200+i), 0).UTC()
		observations <- domain.ProviderRunEvidence{
			Selection: claudeStatus.Selection(), ObservedAt: at,
			Outcome: domain.ModelResponse, Trust: domain.ProviderSandbox,
			PromptCacheKeyApplied: next.applied,
		}
		message := fmt.Sprintf("非Pi缓存 %d", i)
		f.message(t, domain.MessageInput{Content: message, RecipientMemberIDs: []domain.ID{member.ID}}, key(message))
		select {
		case <-p.runs:
		case <-time.After(5 * time.Second):
			t.Fatal("claude run did not start")
		}
		if next.applied != nil {
			waitFor(t, func() bool {
				actual := readProviderStatus(t, f.s)
				return actual.CapabilityObservedAt != nil && actual.CapabilityObservedAt.Equal(at)
			})
		} else {
			waitProviderRun(t, f, member.ID, domain.RunSucceeded)
		}
		if actual := readProviderStatus(t, f.s); actual.ObservedCapabilities.PromptCacheKey != next.want {
			t.Fatalf("run %d PromptCacheKey = %t, want %t", i, actual.ObservedCapabilities.PromptCacheKey, next.want)
		}
		reprobed, err := f.s.ReprobeProviders(f.ctx)
		if err != nil || len(reprobed) != 1 || reprobed[0].ObservedCapabilities.PromptCacheKey != next.want {
			t.Fatalf("run %d reprobe PromptCacheKey = %+v, want %t, err=%v", i, reprobed, next.want, err)
		}
	}
}

func checkProviderStatusEvidence(status domain.ProviderStatus, outcome string, second int64, trust domain.TrustLevel) error {
	raw, err := json.Marshal(status)
	if err != nil {
		return err
	}
	var wire struct {
		Trust        domain.TrustLevel
		Connectivity *struct {
			Outcome    string
			ObservedAt time.Time `json:"observed_at"`
		} `json:"connectivity_evidence"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	if wire.Trust != trust || wire.Connectivity == nil || wire.Connectivity.Outcome != outcome || !wire.Connectivity.ObservedAt.Equal(time.Unix(second, 0)) {
		return fmt.Errorf("status evidence did not contain %s at %d with trust %s", outcome, second, trust)
	}
	return nil
}

func TestProviderPinIncludesReceiptSettledAfterSelection(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
	started, finish := make(chan struct{}), make(chan struct{})
	p.run = func(ctx context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		r := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "执行完成", Usage: &domain.Usage{InputTokens: 1}}
		selection := installedProvider.Selection()
		accepted := time.Now().UTC()
		if err := event(domain.ProviderEvent{Process: &process, Selection: selection, AcceptedAt: &accepted}); err != nil {
			return r, err
		}
		close(started)
		select {
		case <-finish:
		case <-ctx.Done():
			return r, ctx.Err()
		}
		r.Provider = &domain.ProviderRunEvidence{Selection: selection, Outcome: domain.ModelResponse,
			Trust: domain.TrustedLocal, ObservedAt: time.Unix(120, 0).UTC()}
		return r, nil
	}
	f, _, _ := newProviderStatusService(t, p)
	member := f.member(t, "执行者", domain.Permanent)
	f.message(t, domain.MessageInput{Content: "请讨论", RecipientMemberIDs: []domain.ID{member.ID}}, key("run"))
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("provider process not bound")
	}
	pinned := installedProvider
	pinned.ExecutableIdentity, pinned.DiscoveredExecutableIdentity = "fixture-pinned", installedProvider.ExecutableIdentity
	p.selected.Store(pinned)
	if statuses, err := f.s.ReprobeProviders(f.ctx); err != nil || len(statuses) != 1 || statuses[0].Selection() != pinned.Selection() ||
		statuses[0].Connectivity != domain.ConnectivityUnchecked {
		t.Fatalf("pin before receipt = %+v, %v", statuses, err)
	}
	close(finish)
	waitProviderRun(t, f, member.ID, domain.RunSucceeded)
	got := readProviderStatus(t, f.s)
	if got.Selection() != pinned.Selection() || !got.ObservedCapabilities.Usage {
		t.Fatalf("pin lost late run evidence: %+v", got)
	}
	if err := checkProviderStatusEvidence(got, "model_response", 120, domain.TrustedLocal); err != nil {
		t.Fatal(err)
	}
}

func TestProviderRuntimeAndMCPObserveExecutedSelectionDuringReprobe(t *testing.T) {
	for _, tc := range []struct {
		name, version, body, response string
		status                        int
		mcp                           bool
	}{
		{"invalid_version", "1999-01-01", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, `"code":"invalid"`, http.StatusBadRequest, false},
		{"unavailable_method", domain.MemberMCPVersion, `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, `"code":-32601`, http.StatusOK, false},
		{"forbidden_tool", domain.MemberMCPVersion, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_skill_draft","arguments":{"idempotency_key":"draft","name":"sample","content":"草稿"}}}`, `\"code\":\"forbidden\"`, http.StatusOK, false},
		{"initialize", domain.MemberMCPVersion, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`, `"name":"aw_member"`, http.StatusOK, true},
		{"list_tools", domain.MemberMCPVersion, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, `"tools":[`, http.StatusOK, true},
		{"call_tool", domain.MemberMCPVersion, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_members"}}`, `"isError":false`, http.StatusOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
			bound := make(chan struct{})
			finish := make(chan struct{})
			p.run = func(ctx context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				r := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "执行完成", Usage: &domain.Usage{InputTokens: 1}}
				binding := domain.ProviderEvent{Process: &process}
				observed := providerObservation(installedProvider, "model_response", domain.TrustedLocal, 111)
				if err := setEvidence(&binding, "selection", observed["selection"]); err != nil {
					return r, err
				}
				if err := event(binding); err != nil {
					return r, err
				}
				close(bound)
				select {
				case <-finish:
				case <-ctx.Done():
					return r, ctx.Err()
				}
				return r, setEvidence(&r, "provider", observed)
			}
			f, _, _ := newProviderStatusService(t, p)
			member := f.member(t, "执行者", domain.Permanent)
			f.message(t, domain.MessageInput{Content: "开始", RecipientMemberIDs: []domain.ID{member.ID}}, key("run"))
			req := nextRun(t, f.p)
			select {
			case <-bound:
			case <-time.After(4 * time.Second):
				t.Fatal("provider process not bound")
			}
			next := installedProvider
			next.ExecutableIdentity = "fixture-b"
			p.selected.Store(next)
			if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
				t.Fatal(err)
			}
			server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, req.MCPURL, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+req.MCPToken)
			r.Header.Set("MCP-Protocol-Version", tc.version)
			r.Header.Set("Accept", "application/json, text/event-stream")
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			server.Handler.ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.response) {
				t.Fatalf("MCP response: %d %s, want %d containing %s", w.Code, w.Body, tc.status, tc.response)
			}
			close(finish)
			waitProviderRun(t, f, member.ID, domain.RunSucceeded)
			assertProviderObservation(t, readProviderStatus(t, f.s), domain.ConnectivityUnchecked, false, false, false, false)
			p.selected.Store(installedProvider)
			statuses, err := f.s.ReprobeProviders(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertProviderObservation(t, statuses[0], domain.ConnectivityAvailable, true, tc.mcp, false, false)
		})
	}
}

func TestProviderConnectivityRequiresTypedModelOutcome(t *testing.T) {
	tests := []struct {
		name, outcome string
		state         domain.RunState
		trust         domain.TrustLevel
		runErr        error
		usage         bool
		want          domain.ConnectivityState
	}{
		{"typed_transport_failure", "model_network_failure", domain.RunFailed, domain.TrustedLocal, nil, false, domain.ConnectivityUnavailable},
		{"typed_rate_limit", "model_rate_limited", domain.RunFailed, domain.TrustedLocal, nil, false, domain.ConnectivityLimited},
		{"quota", "model_quota_exhausted", domain.RunFailed, domain.TrustedLocal, nil, false, domain.ConnectivityLimited},
		{"credits", "model_credits_exhausted", domain.RunFailed, domain.TrustedLocal, nil, false, domain.ConnectivityLimited},
		{"key", "model_key_spend_limited", domain.RunFailed, domain.TrustedLocal, nil, false, domain.ConnectivityLimited},
		{"project", "model_project_spend_limited", domain.RunFailed, domain.TrustedLocal, nil, false, domain.ConnectivityLimited},
		{"organization", "model_organization_spend_limited", domain.RunFailed, domain.TrustedLocal, nil, false, domain.ConnectivityLimited},
		{"gateway", "model_gateway_spend_limited", domain.RunFailed, domain.TrustedLocal, nil, false, domain.ConnectivityLimited},
		{"typed_model_response", "model_response", domain.RunSucceeded, domain.ProviderSandbox, nil, true, domain.ConnectivityAvailable},
		{"local_eof", "", domain.RunUnknown, domain.TrustedLocal, io.ErrUnexpectedEOF, false, domain.ConnectivityUnchecked},
		{"usage_without_model_outcome", "", domain.RunFailed, domain.TrustedLocal, nil, true, domain.ConnectivityUnchecked},
		{"success_without_model_outcome", "", domain.RunSucceeded, domain.TrustedLocal, nil, false, domain.ConnectivityUnchecked},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
			p.run = func(_ context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				r := domain.ExecutionReceipt{State: tc.state, Process: process, Text: "回执"}
				if tc.usage {
					r.Usage = &domain.Usage{InputTokens: 1}
				}
				if err := event(domain.ProviderEvent{Process: &process}); err != nil {
					return r, err
				}
				if err := setEvidence(&r, "provider", providerObservation(installedProvider, tc.outcome, tc.trust, 120)); err != nil {
					return r, err
				}
				return r, tc.runErr
			}
			f, _, _ := newProviderStatusService(t, p)
			member := f.member(t, "执行者", domain.Permanent)
			f.message(t, domain.MessageInput{Content: "开始", RecipientMemberIDs: []domain.ID{member.ID}}, key("run"))
			run := waitProviderRun(t, f, member.ID, tc.state)
			got := readProviderStatus(t, f.s)
			assertProviderObservation(t, got, tc.want, tc.usage, false, false, tc.trust == domain.ProviderSandbox)
			if tc.outcome != "" {
				if err := checkProviderStatusEvidence(got, tc.outcome, 120, tc.trust); err != nil {
					t.Error(err)
				}
			}
			if run.Trust != tc.trust {
				t.Errorf("run trust=%s, want %s", run.Trust, tc.trust)
			}
		})
	}
}

func TestProviderCompactionEvidenceStaysWithExecutedSelection(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 1)}}
	started, release := make(chan struct{}), make(chan struct{})
	p.compact = func(ctx context.Context) (domain.CompactionReceipt, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return domain.CompactionReceipt{}, ctx.Err()
		}
		r := domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: "native"}
		return r, setEvidence(&r, "Provider", providerObservation(installedProvider, "", domain.TrustedLocal, 130))
	}
	f, _, _ := newProviderStatusService(t, p)
	member := f.member(t, "执行者", domain.Permanent)
	first := f.message(t, domain.MessageInput{Content: "开始", RecipientMemberIDs: []domain.ID{member.ID}}, key("run"))
	req := nextRun(t, f.p)
	waitProviderRun(t, f, member.ID, domain.RunSucceeded)
	if _, err := f.s.CompactSession(f.ctx, first.Message.Scope, req.SessionID, key("compact")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("compaction not started")
	}
	newSelection := installedProvider
	newSelection.Transport = "other-rpc"
	p.selected.Store(newSelection)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitFor(t, func() bool {
		sessions, err := f.s.Sessions(f.ctx, first.Message.Scope, domain.PageQuery{})
		return err == nil && len(sessions.Items) == 1 && sessions.Items[0].CompactionState == domain.CompactionCompleted
	})
	if readProviderStatus(t, f.s).ObservedCapabilities.Compact {
		t.Error("compaction appeared on a different transport")
	}
	p.selected.Store(installedProvider)
	result, err := f.s.ReprobeProviders(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !result[0].ObservedCapabilities.Compact {
		t.Error("executed transport did not retain confirmed compaction")
	}
}

func TestPiProfileMemberCanResumeRunnerDefault(t *testing.T) {
	f := newFixture(t)
	profile, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "local", Role: "review", ProviderID: "pi", Model: "gateway/group/deepseek", ThinkingLevel: "high"}, key("model-profile"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{ProfileID: profile.ID}, key("model-member"))
	if err != nil || member.Model != profile.Model || member.ThinkingLevel != profile.ThinkingLevel {
		t.Fatalf("profile model %q err=%v", member.Model, err)
	}
	for i, change := range []domain.MemberInput{{UseRunnerThinkingLevel: true}, {ProviderID: "codex"}, {Model: "gateway/another"}} {
		updated, err := f.s.SaveMember(f.ctx, f.scope, member.ID, change, key(fmt.Sprintf("model-update-%d", i)))
		if err != nil || updated.ThinkingLevel != "" || updated.UseRunnerThinkingLevel {
			t.Fatalf("model=%q provider=%q level=%q err=%v", updated.Model, updated.ProviderID, updated.ThinkingLevel, err)
		}
	}
	updated, err := f.s.SaveMember(f.ctx, f.scope, member.ID, domain.MemberInput{UseRunnerModel: true}, key("model-inherit"))
	if err != nil || updated.Model != "" || updated.ProviderID != "pi" || updated.ThinkingLevel != "" {
		t.Fatalf("inherited model=%q provider=%q err=%v", updated.Model, updated.ProviderID, err)
	}
}

func TestProviderRetriesOnlyUnacceptedTransientLimits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome domain.ModelOutcome
		state   domain.RunState
		retry   bool
	}{
		{"throttle", domain.ModelRateLimited, domain.RunNotStarted, true},
		{"accepted", domain.ModelRateLimited, domain.RunFailed, false},
		{"quota", domain.ModelQuotaExhausted, domain.RunNotStarted, false},
		{"organization", domain.ModelOrganizationSpendLimited, domain.RunNotStarted, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.p.run = func(_ context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				r := domain.ExecutionReceipt{State: tc.state, Provider: &domain.ProviderRunEvidence{Outcome: tc.outcome}}
				if tc.state == domain.RunFailed {
					at := time.Now().UTC()
					r.AcceptedAt = &at
					r.Process = process
					if err := event(domain.ProviderEvent{Process: &process}); err != nil {
						return r, err
					}
					return r, event(domain.ProviderEvent{AcceptedAt: &at})
				}
				return r, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			member := f.member(t, "执行者", domain.Permanent)
			f.message(t, domain.MessageInput{Content: "开始", RecipientMemberIDs: []domain.ID{member.ID}}, key("request"))
			run := waitProviderRun(t, f, member.ID, tc.state)
			var wake domain.Wakeup
			if err := f.db.View(f.ctx, func(r domain.Reader) (err error) { wake, err = r.Wakeup(run.WakeupID); return err }); err != nil {
				t.Fatal(err)
			}
			if tc.retry {
				if wake.RetryCount == 0 || wake.RetryOfTurnID == "" {
					t.Fatalf("missing retry: %+v", wake)
				}
			} else if wake.State != domain.WakeupSettled || wake.RetryCount != 0 {
				t.Fatalf("unexpected retry: %+v", wake)
			}
		})
	}
}
