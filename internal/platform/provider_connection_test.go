package platform_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
)

type connectionDriver struct {
	id, name    string
	mu          sync.Mutex
	model       domain.ConnectionModel
	observed    *domain.RouteObservation
	unavailable bool
}

func (d *connectionDriver) Spec() domain.DriverSpec {
	return domain.DriverSpec{ID: d.id, DisplayName: d.name, Transport: "fixture", Capabilities: domain.DriverCapabilities{ConnectionConfig: true}}
}

func (d *connectionDriver) ConfigureConnection(model domain.ConnectionModel) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if model != d.model {
		d.observed = nil
	}
	d.model = model
}

func (d *connectionDriver) ConnectionObservation(domain.ProviderStatus) *domain.RouteObservation {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.observed
}

func (d *connectionDriver) Probe(context.Context) (domain.ProviderStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unavailable {
		return domain.ProviderStatus{}, domain.Unavailable
	}
	standard := domain.ConnectionModel{Provider: "local", Model: "basic/text"}
	actual := d.model
	if actual == (domain.ConnectionModel{}) {
		actual = standard
	}
	return domain.ProviderStatus{
		DriverSpec: d.Spec(), Install: domain.InstallPresent, Path: "/fixture/agent", Version: "1", ExecutableIdentity: "fixture",
		Account: domain.AccountLoggedIn, CheckedAt: time.Now().UTC(),
		Connection: domain.ProviderConnection{
			ConnectionEvidence: domain.ConnectionEvidence{ResolvedModel: actual, AccountProvider: actual.Provider, ConfigRevision: "config-v1"},
			DefaultModel:       standard,
			Candidates: []domain.ModelCandidate{
				{ConnectionModel: standard, LocalHTTP: true},
				{ConnectionModel: domain.ConnectionModel{Provider: "fixture", Model: "family/large/v2"}},
			},
		},
	}, nil
}

func (d *connectionDriver) Run(ctx context.Context, _ domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	status, err := d.Probe(ctx)
	if err != nil {
		return domain.ExecutionReceipt{}, err
	}
	at := time.Now().UTC()
	if err := event(domain.ProviderEvent{Process: &process, Selection: status.Selection(), AcceptedAt: &at}); err != nil {
		return domain.ExecutionReceipt{}, err
	}
	d.mu.Lock()
	d.observed = &domain.RouteObservation{ObservedAt: at}
	d.mu.Unlock()
	return domain.ExecutionReceipt{
		State: domain.RunSucceeded, Process: process, Text: "离线答复", AcceptedAt: &at, FinishedAt: &at,
		Usage: &domain.Usage{InputTokens: 5, OutputTokens: 3},
		Provider: &domain.ProviderRunEvidence{
			Selection: status.Selection(), Outcome: domain.ModelResponse, ObservedAt: at,
			Connection: status.Connection.ConnectionEvidence,
		},
	}, nil
}

func (*connectionDriver) Inspect(context.Context, domain.ProcessIdentity) (domain.ProcessState, error) {
	return domain.ProcessAbsent, nil
}

func (*connectionDriver) Cancel(context.Context, domain.ProcessIdentity, string) error { return nil }
func (*connectionDriver) Close() error                                                 { return nil }

func TestProviderConnectionBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_PROVIDER_CONNECTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_PROVIDER_CONNECTION_E2E=1 核对服务商指定模型和恢复自动")
	}
	r := newGenericEvidenceRegistry(t)
	if err := r.Register(&connectionDriver{id: "orbit", name: "Orbit"}); err != nil {
		t.Fatal(err)
	}
	service, _ := openProviderStatusService(t, t.TempDir(), r)
	runChatBrowser(t, service, os.Getenv("AW_PROVIDER_CONNECTION_EVIDENCE"), "provider-connection")
	if status := readProviderStatus(t, service); status.Connection.SelectedModel != (domain.ConnectionModel{}) ||
		status.Connection.ResolvedModel != status.Connection.DefaultModel {
		t.Fatalf("未恢复默认模型 %+v", status.Connection)
	}
}

func TestProviderConnectionBeforeProbe(t *testing.T) {
	r := testBuiltinRegistry(t, nil, t.TempDir())
	driver := &connectionDriver{id: "orbit", name: "Orbit", unavailable: true}
	if err := r.Register(driver); err != nil {
		t.Fatal(err)
	}
	s, _ := prepareProviderStatusService(t, t.TempDir(), r)
	ctx := t.Context()
	statuses, err := s.Providers(ctx)
	if err != nil || len(statuses) != len(r.Specs()) || len(statuses) < 5 {
		t.Fatalf("registered providers before first probe: %+v, %v", statuses, err)
	}
	for _, status := range statuses {
		if status.Install != domain.InstallUnchecked || !status.CheckedAt.IsZero() || status.Connectivity != domain.ConnectivityUnchecked {
			t.Fatalf("unprobed driver appeared ready: %+v", status)
		}
	}
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	save := func(path string, code int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://"+server.Addr+"/api/v1/providers/"+path, strings.NewReader(`{"provider":"custom","model":"family/model"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "save")
		w := httptest.NewRecorder()
		server.Handler.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s returned %d: %s", path, w.Code, w.Body)
		}
	}
	save("pi/connection", http.StatusNotFound)
	save("absent/configuration", http.StatusNotFound)
	save("codex/configuration", http.StatusBadRequest)
	save("orbit/configuration", http.StatusOK)
	pending := connectionStatus(t, s, "orbit")
	if pending.Install != domain.InstallUnchecked || !pending.CheckedAt.IsZero() || pending.Connection.SelectedModel.Model != "family/model" || pending.Connection.ResolvedModel.Valid() {
		t.Fatalf("lost pending selection or invented evidence: %+v", pending)
	}
	driver.mu.Lock()
	driver.unavailable = false
	driver.mu.Unlock()
	save("orbit/configuration", http.StatusOK)
	got := connectionStatus(t, s, "orbit")
	if got.Connection.ResolvedModel != pending.Connection.SelectedModel || got.CheckedAt.IsZero() || !got.Capabilities.ConnectionConfig || got.Capabilities.BinarySelection {
		t.Fatalf("replayed selection did not probe the connection-only driver: %+v", got)
	}
}

func connectionStatus(t *testing.T, s *platform.Service, id string) domain.ProviderStatus {
	t.Helper()
	statuses, err := s.Providers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range statuses {
		if status.ID == id {
			return status
		}
	}
	t.Fatalf("missing provider %s", id)
	return domain.ProviderStatus{}
}

type connectionProvider interface {
	domain.Provider
	domain.DriverCatalog
	ProbeProvider(context.Context, string) (domain.ProviderStatus, error)
	ConfigureConnection(string, domain.ConnectionModel)
	ConnectionObservation(domain.ProviderStatus) *domain.RouteObservation
}

func TestProviderConnectionsIsolateSelectionsAndRunEvidence(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	open := func() (*platform.Service, func()) {
		t.Helper()
		r := newGenericEvidenceRegistry(t)
		for _, id := range []string{"orbit", "other"} {
			if err := r.Register(&connectionDriver{id: id, name: id}); err != nil {
				t.Fatal(err)
			}
		}
		return openProviderStatusService(t, root, struct{ connectionProvider }{r})
	}
	s, closeService := open()
	if _, err := s.SelectProviderBinary(ctx, "orbit", domain.ProviderBinary{}, key("binary")); !errors.Is(err, domain.Unavailable) {
		t.Fatalf("binary selection was not disabled: %v", err)
	}
	first := domain.ConnectionModel{Provider: "upstream", Model: "family/first"}
	second := domain.ConnectionModel{Provider: "upstream", Model: "family/second"}
	save := func(id string, model domain.ConnectionModel, token string) {
		t.Helper()
		if saved, err := s.ConfigureProviderConnection(ctx, id, model, key(token)); err != nil || saved != model {
			t.Fatalf("%s selection: got %+v, %v", id, saved, err)
		}
	}
	save("orbit", first, "choose")
	save("other", second, "choose")
	check := func(id string, expected domain.ConnectionModel, state domain.ConnectivityState) domain.ProviderStatus {
		t.Helper()
		got := connectionStatus(t, s, id)
		if got.Connection.SelectedModel != expected || got.Connection.ResolvedModel != expected ||
			got.Connection.AccountProvider != expected.Provider || got.Connectivity != state || got.CheckedAt.IsZero() {
			t.Fatalf("wrong %s connection: %+v", id, got)
		}
		return got
	}
	check("orbit", first, domain.ConnectivityUnchecked)
	check("other", second, domain.ConnectivityUnchecked)
	f, member := genericEvidenceMember(t, s, "orbit")
	f.message(t, domain.MessageInput{Content: "离线测试", RecipientMemberIDs: []domain.ID{member.ID}}, key("message"))
	run := waitProviderRun(t, f, member.ID, domain.RunSucceeded)
	if run.Receipt == nil || run.Receipt.Provider == nil || run.Receipt.Provider.Connection.ResolvedModel != first {
		t.Fatalf("wrong executed model: %+v", run.Receipt)
	}
	got := check("orbit", first, domain.ConnectivityAvailable)
	if got.Connection.Route == nil || got.Connection.Route.ObservedAt.IsZero() || got.Connection.LastRun == nil ||
		got.Connection.LastRun.Connection != run.Receipt.Provider.Connection {
		t.Fatalf("missing route or model evidence: %+v", got)
	}
	if other := check("other", second, domain.ConnectivityUnchecked); other.Connection.Route != nil || other.Connection.LastRun != nil {
		t.Fatalf("other provider inherited evidence: %+v", other)
	}
	closeService()
	s, _ = open()
	if restored := check("orbit", first, domain.ConnectivityAvailable); restored.Connection.LastRun == nil ||
		restored.Connection.LastRun.Connection != run.Receipt.Provider.Connection {
		t.Fatalf("missing persisted run: %+v", restored)
	}
	check("other", second, domain.ConnectivityUnchecked)
	report, err := s.Usage(ctx, domain.UsageQuery{RunID: run.ID})
	if err != nil || len(report.Items) != 1 || report.Items[0].ProviderID != "orbit" ||
		report.Items[0].Model != first.Model || report.Totals.Input != 5 {
		t.Fatalf("usage missed the executed connection model: %+v, %v", report, err)
	}
	save("orbit", domain.ConnectionModel{}, "reset")
	save("orbit", first, "choose")
	if _, err := s.ReprobeProviders(ctx); err != nil {
		t.Fatal(err)
	}
	reset := connectionStatus(t, s, "orbit")
	if reset.Connection.SelectedModel != (domain.ConnectionModel{}) || reset.Connection.ResolvedModel != reset.Connection.DefaultModel ||
		reset.Connectivity != domain.ConnectivityUnchecked || reset.ConnectivityEvidence != nil {
		t.Fatalf("stale selection or evidence after reset: %+v", reset)
	}
	check("other", second, domain.ConnectivityUnchecked)
}
