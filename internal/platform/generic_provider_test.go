package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

func TestGenericRegistryVersionDoesNotImplyNoAccount(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	d := genericEvidenceDescriptor(t, root, "non-interactive", provider.TransportNonInteractive)
	assertStatus := func(source string, statuses []domain.ProviderStatus) {
		t.Helper()
		if len(statuses) != 1 {
			t.Fatalf("%s returned %d statuses, want 1", source, len(statuses))
		}
		got := statuses[0]
		if got.Install != domain.InstallPresent || !got.Selection().Bound() || got.ID != d.ID || got.Path != d.Path ||
			got.Version != d.Version || got.Transport != string(d.Transport) {
			t.Fatalf("%s status = %+v, want installed adapter %s at %s", source, got, d.ID, d.Path)
		}
		if got.Account != domain.AccountUnknown {
			t.Errorf("%s account = %q with version %q, want %q", source, got.Account, got.Version, domain.AccountUnknown)
		}
		assertGenericEvidence(t, got, domain.ConnectivityUnchecked, false)
	}
	registry := newGenericEvidenceRegistry(t, d)
	statuses, err := registry.Probe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	assertStatus("Registry.Probe", statuses)

	s, _ := openGenericEvidenceService(t, root, registry)
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	server.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+server.Addr+"/api/v1/providers", nil))
	var apiStatuses []domain.ProviderStatus
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &apiStatuses) != nil {
		t.Fatalf("GET providers returned %d: %s", w.Code, w.Body)
	}
	assertStatus("GET /api/v1/providers", apiStatuses)
}

func TestGenericRegistryRecordsProviderEvidence(t *testing.T) {
	for _, tc := range []struct {
		mode         string
		transport    provider.AdapterTransport
		state        domain.RunState
		connectivity domain.ConnectivityState
		mcp          bool
	}{
		{"non-interactive", provider.TransportNonInteractive, domain.RunSucceeded, domain.ConnectivityAvailable, false},
		{"empty-receipt", provider.TransportNonInteractive, domain.RunSucceeded, domain.ConnectivityUnchecked, false},
		{"opt-in-only", provider.TransportACP, domain.RunSucceeded, domain.ConnectivityAvailable, false},
		{"wrong-token", provider.TransportACP, domain.RunSucceeded, domain.ConnectivityAvailable, false},
		{"denied-tool-call", provider.TransportACP, domain.RunSucceeded, domain.ConnectivityAvailable, false},
		{"tool-call", provider.TransportACP, domain.RunSucceeded, domain.ConnectivityAvailable, true},
		{"unknown-after-tool-call", provider.TransportACP, domain.RunUnknown, domain.ConnectivityUnchecked, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			d := genericEvidenceDescriptor(t, root, tc.mode, tc.transport)
			d.NoAccount = true
			registry := newGenericEvidenceRegistry(t, d)
			s, closeService := openGenericEvidenceService(t, root, registry)
			before := readProviderStatus(t, s)
			if !before.Selection().Bound() || before.ID != d.ID || before.Path != d.Path || before.Version != d.Version || before.Transport != string(d.Transport) ||
				before.Install != domain.InstallPresent || before.Account != domain.AccountNotRequired || before.CheckedAt.IsZero() {
				t.Fatalf("initial generic provider status = %+v", before)
			}
			assertGenericEvidence(t, before, domain.ConnectivityUnchecked, false)
			f, member := genericEvidenceMember(t, s, d.ID)
			f.message(t, domain.MessageInput{Content: "请回应这条消息", RecipientMemberIDs: []domain.ID{member.ID}}, key("run"))
			run := waitProviderRun(t, f, member.ID, tc.state)
			if run.Receipt == nil || run.Receipt.Process.PID <= 1 {
				t.Fatalf("no process receipt from the executable fixture in state %s", run.State)
			}
			if tc.connectivity == domain.ConnectivityAvailable {
				if run.Receipt.Text != "离线夹具答复" || run.Receipt.Provider == nil || run.Receipt.Provider.Selection != before.Selection() ||
					run.Receipt.Provider.Outcome != domain.ModelResponse {
					t.Fatalf("reply = %q, evidence = %+v", run.Receipt.Text, run.Receipt.Provider)
				}
			}
			if tc.state == domain.RunUnknown && run.Receipt.Provider != nil {
				t.Fatalf("unknown execution attached provider evidence: %+v", run.Receipt.Provider)
			}
			assertGenericEvidence(t, readProviderStatus(t, s), tc.connectivity, tc.mcp)
			if !tc.mcp {
				return
			}
			closeService()
			restarted, closeRestart := openGenericEvidenceService(t, root, newGenericEvidenceRegistry(t, d))
			persisted := readProviderStatus(t, restarted)
			assertGenericEvidence(t, persisted, tc.connectivity, tc.mcp)
			closeRestart()
			assertGenericEvidenceIsolated(t, root, d)
		})
	}
}

func TestGenericRegistryReplacementEarnsItsOwnEvidence(t *testing.T) {
	root := t.TempDir()
	d := provider.AdapterDescriptor{ID: "offline-fixture", Path: filepath.Join(root, "adapter"), Version: "1.0.0",
		Transport: provider.TransportNonInteractive, NoAccount: true, Timeout: 5 * time.Second}
	writeExecutable := func(text string) {
		t.Helper()
		body := "#!/bin/sh\nIFS= read -r request\nprintf '%s\\n' '{\"version\":1,\"status\":\"succeeded\",\"text\":\"" + text + "\"}'\n"
		if err := os.WriteFile(d.Path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	open := func() (*platform.Service, func()) {
		t.Helper()
		return openGenericEvidenceService(t, root, newGenericEvidenceRegistry(t, d))
	}
	run := func(f fixture, member domain.Member, text string) domain.ProviderSelection {
		t.Helper()
		f.message(t, domain.MessageInput{Content: "请回应这条消息", RecipientMemberIDs: []domain.ID{member.ID}}, key("run-"+text))
		run := waitProviderRun(t, f, member.ID, domain.RunSucceeded)
		if run.Receipt == nil || run.Receipt.Text != text || run.Receipt.Provider == nil || run.Receipt.Provider.Outcome != domain.ModelResponse {
			t.Fatalf("fixture did not earn execution evidence for %q: %+v", text, run.Receipt)
		}
		status := readProviderStatus(t, f.s)
		assertGenericEvidence(t, status, domain.ConnectivityAvailable, false)
		if run.Receipt.Provider.Selection != status.Selection() {
			t.Errorf("receipt selection %+v differs from status %+v", run.Receipt.Provider.Selection, status.Selection())
		}
		return run.Receipt.Provider.Selection
	}
	writeExecutable("A")
	s, closeService := open()
	f, member := genericEvidenceMember(t, s, d.ID)
	a := run(f, member, "A")
	closeService()
	s, closeService = open()
	assertGenericEvidence(t, readProviderStatus(t, s), domain.ConnectivityAvailable, false)
	closeService()

	prior, err := os.Stat(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	writeExecutable("B")
	if err := os.Chtimes(d.Path, prior.ModTime(), prior.ModTime()); err != nil {
		t.Fatal(err)
	}
	s, _ = open()
	status := readProviderStatus(t, s)
	if status.Install != domain.InstallPresent || status.Account != domain.AccountNotRequired || status.Path != a.Path || status.Version != a.Version {
		t.Fatalf("replacement registration changed the declared installation: %+v", status)
	}
	assertGenericEvidence(t, status, domain.ConnectivityUnchecked, false)
	f.s = s
	member, err = s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "第二个执行者", ProviderID: d.ID}, key("member-b"))
	if err != nil {
		t.Fatal(err)
	}
	b := run(f, member, "B")
	if a == b {
		t.Error("different registry executables earned receipts for the same selection")
	}
}

type heldDelegationRegistry struct {
	*provider.DriverRegistry
	ready <-chan struct{}
}

func (r heldDelegationRegistry) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	receipt, err := r.DriverRegistry.Run(ctx, req, event)
	if err != nil {
		return receipt, err
	}
	select {
	case <-ctx.Done():
		return receipt, ctx.Err()
	case <-r.ready:
		return receipt, nil
	}
}

func TestGenericRegistryDelegationReportsThroughMemberMCP(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	d := genericEvidenceDescriptor(t, root, "delegation-report", provider.TransportACP)
	d.NoAccount = true
	ready := make(chan struct{})
	registry := heldDelegationRegistry{newGenericEvidenceRegistry(t, d), ready}
	s, _ := prepareGenericEvidenceService(t, root, registry)
	release := sync.OnceFunc(func() { close(ready) })
	defer release()
	f, owner := genericEvidenceMember(t, s, d.ID)
	f.startLegacyChannel(t)
	if _, err := s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true,
		AllowPreparation: true, DiscussionBudget: 4}, key("allow task collaboration")); err != nil {
		t.Fatal(err)
	}
	work := registryFixtureTextTask(t, f, owner)
	ownerRun := waitProviderRun(t, f, owner.ID, domain.RunRunning)
	delegate, err := s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "协作者", ProviderID: d.ID,
		Tools: []domain.ToolName{domain.ToolHandbackWork}}, key("delegate member"))
	if err != nil {
		t.Fatal(err)
	}
	if status := readProviderStatus(t, s); !status.MCPToolRoute || status.ObservedCapabilities.MCP {
		t.Fatalf("before delegation: MCP route=%t, observed MCP=%t", status.MCPToolRoute, status.ObservedCapabilities.MCP)
	}
	h := sliceRoutes(t, f)
	var statuses []struct {
		ID                   string
		MCPToolRoute         bool                       `json:"mcp_tool_route"`
		ObservedCapabilities domain.AdapterCapabilities `json:"observed_capabilities"`
	}
	sliceRequest(t, h, "GET", "/api/v1/providers", nil, "", http.StatusOK, &statuses)
	if len(statuses) != 1 || statuses[0].ID != d.ID || !statuses[0].MCPToolRoute || statuses[0].ObservedCapabilities.MCP {
		t.Fatal("expected an available member tool route without observed use")
	}
	path := channelAPI(f.scope) + "/tasks/" + string(work.Task.ID)
	var created domain.WorkDelegation
	sliceRequest(t, h, "POST", path+"/delegations", domain.DelegationInput{DelegateMemberID: delegate.ID, Question: "复核离线样本"},
		"delegate", http.StatusCreated, &created)
	if created.AuthorTurnID != ownerRun.ID {
		t.Fatal("委派没有绑定当前负责人轮次")
	}
	release()
	delegateRun := waitProviderRun(t, f, delegate.ID, domain.RunSucceeded)
	var reports domain.Page[domain.WorkReport]
	sliceRequest(t, h, "GET", path+"/reports", nil, "", http.StatusOK, &reports)
	if len(reports.Items) != 1 || reports.Items[0].DelegationID != created.ID || reports.Items[0].AuthorID != delegate.ID ||
		reports.Items[0].AuthorTurnID != delegateRun.ID || reports.Items[0].Report != "离线夹具已核对样本" {
		t.Fatalf("ACP delegate did not return a structured report for the current turn: %+v", reports.Items)
	}
	var delegations domain.Page[domain.WorkDelegation]
	sliceRequest(t, h, "GET", path+"/delegations", nil, "", http.StatusOK, &delegations)
	if len(delegations.Items) != 1 || delegations.Items[0].ID != created.ID || delegations.Items[0].Status != "reported" {
		t.Fatalf("delegation did not complete with the report: %+v", delegations.Items)
	}
}

func registryFixtureTextTask(t *testing.T, f fixture, owner domain.Member) domain.MessageResult {
	t.Helper()
	work := f.routedMessage(t, domain.MessageInput{Content: "请提交确定结果"}, key("start"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "提交确定结果", SpeakerNames: []string{owner.Name}, RequirementQuote: "提交确定结果"})
	task := approveFixtureTask(t, f, work, "authorize registry task")
	if task.AssigneeMemberID != owner.ID || task.Requirement != "提交确定结果" {
		t.Fatalf("fixture did not bind the worker and requirement source: %+v", task)
	}
	work.Task = &task
	return work
}

func assertGenericEvidence(t *testing.T, got domain.ProviderStatus, connectivity domain.ConnectivityState, mcp bool) {
	t.Helper()
	if got.Connectivity != connectivity || got.ObservedCapabilities != (domain.AdapterCapabilities{MCP: mcp}) || (got.CapabilityObservedAt != nil) != mcp {
		t.Errorf("%s %s: connectivity=%s capabilities=%+v; want %s with MCP=%t", got.ID, got.Version, got.Connectivity, got.ObservedCapabilities, connectivity, mcp)
	}
	if connectivity == domain.ConnectivityUnchecked && got.ConnectivityEvidence != nil ||
		connectivity == domain.ConnectivityAvailable && (got.ConnectivityEvidence == nil || got.ConnectivityEvidence.Outcome != domain.ModelResponse || got.ConnectivityEvidence.ObservedAt.IsZero()) {
		t.Errorf("connectivity evidence for %s = %+v", connectivity, got.ConnectivityEvidence)
	}
}

func assertGenericEvidenceIsolated(t *testing.T, root string, d provider.AdapterDescriptor) {
	t.Helper()
	otherPath := filepath.Join(root, "other-adapter")
	if err := os.Symlink(d.Path, otherPath); err != nil {
		t.Fatal(err)
	}
	version, path, transport := d, d, d
	version.Version = "2.0.0"
	path.Path = otherPath
	transport.Transport, transport.Capabilities = provider.TransportNonInteractive, domain.DriverCapabilities{}
	for _, next := range []provider.AdapterDescriptor{version, path, transport} {
		s, closeService := openGenericEvidenceService(t, root, newGenericEvidenceRegistry(t, next))
		got := readProviderStatus(t, s)
		if got.Install != domain.InstallPresent || got.Path != next.Path || got.Version != next.Version || got.Transport != string(next.Transport) {
			t.Errorf("changed installation = %+v", got)
		}
		assertGenericEvidence(t, got, domain.ConnectivityUnchecked, false)
		closeService()
	}
}

func TestGenericRegistryWithholdsEvidenceForUnboundInstallations(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", "/usr/bin:/bin")
	changed := genericEvidenceDescriptor(t, root, "opt-in-only", provider.TransportACP)
	changed.NoAccount = true
	missing, unversioned := changed, changed
	missing.ID, missing.Path = "missing-fixture", filepath.Join(root, "missing-adapter")
	unversioned.ID, unversioned.Path, unversioned.Version = "unversioned-fixture", filepath.Join(root, "unversioned-adapter"), ""
	stub := []byte("#!/bin/sh\n: > \"${0}.started\"\n")
	if err := os.WriteFile(unversioned.Path, stub, 0700); err != nil {
		t.Fatal(err)
	}
	native := testBuiltinRegistry(t, map[string]string{"pi": filepath.Join(root, "missing-pi"), "codex": unversioned.Path}, filepath.Join(root, "native"))
	registry := native
	registerTestAdapters(t, registry, changed, missing, unversioned)
	req := domain.RunRequest{ProviderID: changed.ID, SessionID: "offline", ClaimToken: "fixture-claim", CWD: root, Prompt: "Fixture input"}
	receipt, err := registry.Run(t.Context(), req, func(event domain.ProviderEvent) error {
		if event.Process == nil || !event.Selection.Bound() {
			t.Error("launch gate did not receive the registered binding")
		}
		if err := os.Remove(changed.Path); err != nil {
			return err
		}
		return os.WriteFile(changed.Path, stub, 0700)
	})
	if !errors.Is(err, domain.Unavailable) || receipt.State != domain.RunNotStarted || receipt.Process.PID <= 1 || receipt.Provider != nil {
		t.Fatalf("replacement during launch gate = %s, %v, evidence %+v", receipt.State, err, receipt.Provider)
	}
	s, _ := openGenericEvidenceService(t, root, registry)
	statuses, err := s.Providers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]domain.InstallState{"pi": domain.InstallMissing, "codex": domain.InstallIncompatible,
		missing.ID: domain.InstallMissing, unversioned.ID: domain.InstallPresent, changed.ID: domain.InstallIncompatible}
	for _, status := range statuses {
		if status.ID == "claude" || status.ID == "opencode" {
			continue
		}
		account := domain.AccountUnknown
		if status.ID == unversioned.ID {
			account = domain.AccountNotRequired
		}
		if status.Install != want[status.ID] || status.Account != account {
			t.Errorf("unbound installation = %+v", status)
		}
		assertGenericEvidence(t, status, domain.ConnectivityUnchecked, false)
		delete(want, status.ID)
	}
	if len(want) != 0 {
		t.Fatalf("缺少运行器状态 %v", want)
	}
	receipt, err = registry.Run(t.Context(), req, func(domain.ProviderEvent) error {
		t.Error("replaced executable received a process binding")
		return nil
	})
	if !errors.Is(err, domain.Unavailable) || receipt.State != domain.RunNotStarted || receipt.Provider != nil {
		t.Fatalf("replaced executable = %s, %v, evidence %+v", receipt.State, err, receipt.Provider)
	}
	for _, path := range []string{changed.Path, unversioned.Path} {
		if _, err := os.Stat(path + ".started"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected stub execution at %s: %v", path, err)
		}
	}
}

func newGenericEvidenceRegistry(t *testing.T, descriptors ...provider.AdapterDescriptor) *provider.DriverRegistry {
	t.Helper()
	r := provider.NewDriverRegistry()
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	registerTestAdapters(t, r, descriptors...)
	return r
}

func registerTestAdapters(t *testing.T, r *provider.DriverRegistry, descriptors ...provider.AdapterDescriptor) {
	t.Helper()
	for _, desc := range descriptors {
		desc.Capabilities.Direct = true
		driver, err := provider.NewAdapterDriver(desc)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Register(driver); err != nil {
			t.Fatal(err)
		}
	}
}

type fixtureAgentDriver struct{ *testProvider }

func (f fixtureAgentDriver) Spec() domain.DriverSpec {
	return domain.DriverSpec{ID: "test", DisplayName: "Test", Transport: "fixture", Capabilities: domain.DriverCapabilities{Resume: true, Compact: true, MCPToolRoute: true}}
}
func (f fixtureAgentDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	statuses, err := f.testProvider.Probe(ctx)
	return statuses[0], err
}
func (f fixtureAgentDriver) Inspect(ctx context.Context, process domain.ProcessIdentity) (domain.ProcessState, error) {
	return f.testProvider.Inspect(ctx, "test", process)
}
func (f fixtureAgentDriver) Cancel(ctx context.Context, process domain.ProcessIdentity, claim string) error {
	return f.testProvider.Cancel(ctx, "test", process, claim)
}
func (fixtureAgentDriver) Close() error { return nil }

func fixtureRegistry(t *testing.T, p *testProvider, descriptors ...provider.AdapterDescriptor) *provider.DriverRegistry {
	t.Helper()
	r := newGenericEvidenceRegistry(t, descriptors...)
	if _, found := r.Spec("test"); !found {
		if err := r.Register(fixtureAgentDriver{p}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func genericEvidenceDescriptor(t *testing.T, root, mode string, transport provider.AdapterTransport) provider.AdapterDescriptor {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "fixture-adapter")
	if err := os.Symlink(executable, path); err != nil {
		t.Fatal(err)
	}
	return provider.AdapterDescriptor{ID: "offline-fixture", Path: path, Version: "1.0.0", Transport: transport,
		Args: []string{"-test.run=^TestGenericEvidenceFixtureProcess$"}, Timeout: 5 * time.Second,
		Env:          []string{"HOME=" + root, "TMPDIR=" + root, "GORACE=atexit_sleep_ms=0", "AW_GENERIC_EVIDENCE_FIXTURE=" + mode},
		Capabilities: domain.DriverCapabilities{MCPToolRoute: transport == provider.TransportACP}}
}

func openGenericEvidenceService(t *testing.T, root string, registry *provider.DriverRegistry, routers ...platform.MessageRouter) (*platform.Service, func()) {
	t.Helper()
	s, closeService := prepareGenericEvidenceService(t, root, registry, routers...)
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s, closeService
}

func prepareGenericEvidenceService(t *testing.T, root string, registry domain.Provider, routers ...platform.MessageRouter) (*platform.Service, func()) {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	address := server.Listener.Addr().String()
	db, err := store.Open(filepath.Join(root, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	var router platform.MessageRouter = testMessageRouter(fixtureDiscussion)
	if len(routers) > 0 {
		router = routers[0]
	}
	s, err := platform.New(platform.Config{DataDir: filepath.Join(root, "data"), MessageRouter: router, MCPURL: "http://" + address + domain.MemberMCPPath}, db, registry)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	closeService := sync.OnceFunc(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(closeService)
	httpServer, err := httpapi.NewServerWithConfig(httpapi.Config{Address: address}, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = httpServer.Handler
	server.Start()
	return s, closeService
}

func genericEvidenceMember(t *testing.T, s *platform.Service, id string) (fixture, domain.Member) {
	t.Helper()
	ctx := t.Context()
	project, err := s.CreateProject(ctx, domain.ProjectInput{Name: "通用适配器证据"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := s.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "夹具"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{ctx: ctx, s: s, scope: domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}}
	if channel.DefaultChatMemberID == "" {
		member, err := s.SaveMember(ctx, f.scope, "", domain.MemberInput{Name: "执行者", ProviderID: id}, key("member"))
		if err != nil {
			t.Fatal(err)
		}
		return f, member
	}
	members, err := s.Members(ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 1 || members.Items[0].ProviderID != id {
		t.Fatalf("未创建适配器成员 %+v %v", members, err)
	}
	return f, members.Items[0]
}

func TestGenericEvidenceFixtureProcess(t *testing.T) {
	mode := os.Getenv("AW_GENERIC_EVIDENCE_FIXTURE")
	if mode == "" {
		return
	}
	input, output := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	if mode == "non-interactive" || mode == "empty-receipt" {
		var request struct {
			Version int
			Prompt  string
		}
		reply := map[string]any{"version": 1, "status": "succeeded"}
		if mode == "non-interactive" {
			reply["text"] = "离线夹具答复"
		}
		if input.Decode(&request) != nil || request.Version != 1 || request.Prompt == "" ||
			output.Encode(reply) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	var setup struct {
		MCPServers []struct {
			Name, URL string
			Headers   []struct{ Name, Value string }
		}
	}
	const session = "offline-session"
	for _, method := range []string{"initialize", "session/new", "session/prompt"} {
		var request struct {
			ID     int
			Method string
			Params json.RawMessage
		}
		if input.Decode(&request) != nil || request.Method != method || request.ID == 0 {
			os.Exit(1)
		}
		response := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch method {
		case "initialize":
			response["result"] = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"mcpCapabilities": map[string]bool{"http": true}}}
		case "session/new":
			if json.Unmarshal(request.Params, &setup) != nil || len(setup.MCPServers) != 1 ||
				len(setup.MCPServers[0].Headers) != 1 || setup.MCPServers[0].Headers[0].Name != "Authorization" {
				os.Exit(1)
			}
			if setup.MCPServers[0].Name != domain.MemberMCPName {
				os.Exit(1)
			}
			response["result"] = map[string]string{"sessionId": session}
		case "session/prompt":
			server := setup.MCPServers[0]
			call := mode != "opt-in-only"
			if call && !callGenericFixtureMCP(mode, server.URL, server.Headers[0].Value, request.Params) {
				os.Exit(1)
			}
			text := "离线夹具答复"
			if output.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": session,
				"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}}}}) != nil {
				os.Exit(1)
			}
			response["result"] = map[string]string{"stopReason": "end_turn"}
			if mode == "unknown-after-tool-call" {
				response["id"] = request.ID + 1
			}
		}
		if output.Encode(response) != nil {
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func callGenericFixtureMCP(mode, endpoint, auth string, params json.RawMessage) bool {
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_members"}}`
	switch mode {
	case "denied-tool-call":
		body = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_skill_draft","arguments":{"idempotency_key":"fixture-key","name":"fixture","content":"夹具"}}}`
	case "delegation-report":
		var prompt struct{ Prompt []struct{ Text string } }
		if json.Unmarshal(params, &prompt) != nil || len(prompt.Prompt) == 0 {
			return false
		}
		_, snapshot, _ := strings.Cut(prompt.Prompt[len(prompt.Prompt)-1].Text, "\n")
		var work domain.ToolHandbackInput
		if json.Unmarshal([]byte(snapshot), &work) != nil || work.DelegationID == "" {
			return true
		}
		body = fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"handback_work","arguments":{"idempotency_key":"fixture-report","task_id":%q,"delegation_id":%q,"report":"离线夹具已核对样本"}}}`,
			work.TaskID, work.DelegationID)
	}
	r, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return false
	}
	if mode == "wrong-token" {
		auth = "Bearer " + strings.Repeat("0", 64)
	}
	r.Header.Set("Authorization", auth)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", domain.MemberMCPVersion)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(r)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if mode == "wrong-token" {
		return resp.StatusCode == http.StatusUnauthorized
	}
	var reply struct {
		Result struct {
			IsError *bool
		}
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&reply) != nil {
		return false
	}
	return reply.Result.IsError != nil && *reply.Result.IsError == (mode == "denied-tool-call")
}
