package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

const (
	piFixtureVendor      = "offline-vendor"
	piFixtureModel       = "family/offline-one"
	piFixtureOtherModel  = "family/offline-two"
	piFixtureOtherVendor = "offline-other"
	piFixtureAuth        = `{"offline-vendor":{"type":"oauth","access":"synthetic-access","refresh":"synthetic-refresh","expires":4102444800000}}`
	piFixtureChoice      = `{"provider":"offline-vendor","model":"family/offline-one"}`
)

func TestRESTPiAlternateModelWhenDefaultAccountUnavailable(t *testing.T) {
	const defaultVendor = "offline-unauthenticated"
	for _, tc := range []struct {
		name     string
		registry bool
		account  domain.AccountState
	}{
		{"automatic", false, domain.AccountUnknown},
		{"manual_registry", true, domain.AccountLoggedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := fmt.Sprintf(`{"defaultProvider":%q,"defaultModel":%q}`, defaultVendor, piFixtureModel)
			fixture := newPiConnectionFixture(t, settings)
			t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK", "1")
			authPath := filepath.Join(fixture.host, "auth.json")
			var authBefore unix.Stat_t
			if err := unix.Stat(authPath, &authBefore); err != nil {
				t.Fatal(err)
			}
			server, _, closeServer := fixture.open(t, tc.registry)
			if tc.registry {
				body := fmt.Sprintf(`{"provider":%q,"model":%q}`, defaultVendor, piFixtureModel)
				piConnectionCall(t, server, http.MethodPost, "/api/v1/providers/pi/connection", body, "connect", 200, nil)
			}
			before := piConnectionStatus(t, server, fixture.executable, tc.account)
			if !before.Selection().Bound() || before.PiResolvedModel != (domain.PiModel{Provider: defaultVendor, Model: piFixtureModel}) || before.PiAccountProvider != "" {
				t.Fatalf("expected a bound installation with an unavailable default account: %+v", before)
			}
			var project domain.Project
			piConnectionCall(t, server, http.MethodPost, "/api/v1/projects", `{"name":"离线项目"}`, "project", 201, &project)
			projectURL := "/api/v1/projects/" + string(project.ID)
			var channel domain.Channel
			piConnectionCall(t, server, http.MethodPost, projectURL+"/channels", `{"name":"离线群"}`, "channel", 201, &channel)
			channelURL := projectURL + "/channels/" + string(channel.ID)
			addMember := func(key, ref string) domain.Member {
				t.Helper()
				var member domain.Member
				piConnectionCall(t, server, http.MethodPost, channelURL+"/members",
					fmt.Sprintf(`{"name":%q,"role":"讨论","provider_id":"pi","model":%q}`, key, ref), key+"-member", 201, &member)
				return member
			}
			send := func(key string, memberID domain.ID) domain.Message {
				t.Helper()
				body := `{"content":"只讨论离线验证"}`
				if memberID != "" {
					body = fmt.Sprintf(`{"content":"只讨论离线验证","recipient_member_ids":[%q]}`, memberID)
				}
				return sendPiConnectionMessage(t, server, channelURL, body, key)
			}
			unconfigured := send("default", addMember("default", "").ID)
			configuredDefault := send("configured-default", addMember("configured-default", defaultVendor+"/"+piFixtureModel).ID)
			missing := send("missing", addMember("missing", "offline-missing/another-model").ID)
			want := domain.PiModel{Provider: piFixtureVendor, Model: piFixtureOtherModel}
			alternate := addMember("alternate", want.Provider+"/"+want.Model)
			recipient := alternate.ID
			if tc.registry {
				body := fmt.Sprintf(`{"default_chat_member_id":%q}`, alternate.ID)
				piConnectionCall(t, server, http.MethodPatch, channelURL, body, "default-chat-member", 200, nil)
				recipient = ""
			}
			message := send("alternate", recipient)
			routed := waitPiConnectionRoute(t, server, channelURL, message.ID)
			if routed.Route.Status != domain.MessageRouteResolved || !slices.Equal(routed.Route.RecipientMemberIDs, []domain.ID{alternate.ID}) {
				t.Fatalf("alternate Pi message was not assigned to the available member: %+v", *routed.Route)
			}
			sessions := filepath.Join(fixture.root, "data", "providers", "pi-sessions")
			fixture.observeAccountCheck(t, want, false, func() {
				if _, err := os.Stat(sessions); !os.IsNotExist(err) {
					t.Fatalf("a native Pi work session started before the explicit account was verified: %v", err)
				}
				var authDuring unix.Stat_t
				if err := unix.Stat(authPath, &authDuring); err != nil || authDuring.Ino != authBefore.Ino || authDuring.Dev != authBefore.Dev ||
					authDuring.Mtim != authBefore.Mtim || authDuring.Ctim != authBefore.Ctim || authDuring.Nlink != authBefore.Nlink {
					t.Fatalf("the account check replaced, modified or linked fixture auth: %v", err)
				}
			})
			run := waitPiConnectionRun(t, server, message.ID)
			if run.MemberID != alternate.ID || run.State != domain.RunSucceeded || run.AcceptedAt == nil || run.Receipt == nil || run.Receipt.Provider == nil {
				t.Fatalf("alternate Pi model did not complete: %+v", run)
			}
			if evidence := run.Receipt.Provider; evidence.Selection != before.Selection() || evidence.PiModel != want ||
				evidence.PiAccountProvider != want.Provider || evidence.Outcome != domain.ModelResponse || evidence.ObservedAt.IsZero() {
				t.Errorf("alternate Pi run evidence = %+v", evidence)
			}
			tracePath := filepath.Join(sessions, fmt.Sprintf("%x", sha256.Sum256([]byte(run.SessionID))), "fixture-trace.json")
			var trace piConnectionTrace
			if data, err := os.ReadFile(tracePath); err != nil || json.Unmarshal(data, &trace) != nil || trace.Model != want ||
				trace.PID <= 1 || trace.PID != run.Process.PID || trace.PID != run.Process.PGID || trace.EarlyBinding || !trace.Bound || !trace.Prompt {
				t.Errorf("alternate Pi process/binding trace = %+v, process = %+v, error = %v", trace, run.Process, err)
			}
			refused := waitPiConnectionRun(t, server, missing.ID)
			if refused.State != domain.RunNotStarted || refused.AcceptedAt != nil || refused.Process.PID != 0 || refused.Receipt == nil || refused.Receipt.Provider != nil {
				t.Errorf("explicit model with missing credentials gained a process or provider evidence: %+v", refused)
			}
			for _, message := range []domain.Message{unconfigured, configuredDefault} {
				got := waitPiConnectionRoute(t, server, channelURL, message.ID)
				if got.Route.Status != domain.MessageRouteUnavailable || len(got.Route.RecipientMemberIDs) != 0 {
					t.Fatalf("the unavailable default model was assigned a recipient: %+v", got.Route)
				}
			}
			var runs domain.Page[domain.AgentRun]
			piConnectionCall(t, server, http.MethodGet, "/api/v1/me/agent-runs", "", "", 200, &runs)
			if len(runs.Items) != 2 || slices.ContainsFunc(runs.Items, func(run domain.AgentRun) bool {
				return run.Trigger != nil && (run.Trigger.ID == unconfigured.ID || run.Trigger.ID == configuredDefault.ID)
			}) {
				t.Errorf("default Pi messages ran despite their unavailable account: %+v", runs.Items)
			}
			after := piConnectionStatus(t, server, fixture.executable, tc.account)
			if after.PiResolvedModel != before.PiResolvedModel || after.PiAccountProvider != "" ||
				after.Connectivity != domain.ConnectivityUnchecked || after.ConnectivityEvidence != nil {
				t.Errorf("alternate Pi run changed the default account evidence: %+v", after)
			}
			closeServer()
			var authAfter unix.Stat_t
			if err := unix.Stat(authPath, &authAfter); err != nil || authAfter.Ino != authBefore.Ino || authAfter.Dev != authBefore.Dev ||
				authAfter.Mtim != authBefore.Mtim || authAfter.Nlink != authBefore.Nlink {
				t.Errorf("fixture auth was replaced, modified or linked: %v", err)
			}
			if data, err := os.ReadFile(authPath); err != nil || string(data) != piFixtureAuth {
				t.Error("fixture auth contents changed")
			}
		})
	}
}

func TestRESTPiModelRunBinding(t *testing.T) {
	connected := domain.PiModel{Provider: piFixtureVendor, Model: piFixtureModel}
	for _, tc := range []struct {
		name, model       string
		manual, authOther bool
		resolved          domain.PiModel
		state             domain.RunState
	}{
		{"auto_cross_vendor", piFixtureOtherVendor + "/another-model", false, false, domain.PiModel{Provider: piFixtureOtherVendor, Model: "another-model"}, domain.RunNotStarted},
		{"manual_same_vendor_other_model", piFixtureOtherModel, true, false, domain.PiModel{Provider: piFixtureVendor, Model: piFixtureOtherModel}, domain.RunSucceeded},
		{"auto_cross_vendor_verified", piFixtureOtherVendor + "/another-model", false, true, domain.PiModel{Provider: piFixtureOtherVendor, Model: "another-model"}, domain.RunSucceeded},
		{"auto_default", "", false, false, connected, domain.RunSucceeded},
		{"native_model_mismatch", "family/unmatched", true, false, connected, domain.RunNotStarted},
		{"assistant_model_mismatch", "family/switched", true, false, domain.PiModel{Provider: piFixtureVendor, Model: "family/switched"}, domain.RunUnknown},
		{"version_changed_during_account_check", piFixtureOtherModel, true, false, domain.PiModel{Provider: piFixtureVendor, Model: piFixtureOtherModel}, domain.RunNotStarted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := fmt.Sprintf(`{"defaultProvider":%q,"defaultModel":%q}`, piFixtureVendor, piFixtureModel)
			fixture := newPiConnectionFixture(t, settings)
			if tc.authOther {
				t.Setenv("PI_CONNECTION_FIXTURE_OTHER_READY", "1")
			}
			changeVersion := tc.name == "version_changed_during_account_check"
			needsAccountCheck := tc.resolved != connected
			if needsAccountCheck {
				t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK", "1")
			}
			server, _, _ := fixture.open(t, false)
			if tc.manual {
				piConnectionCall(t, server, http.MethodPost, "/api/v1/providers/pi/connection", piFixtureChoice, "connect", 200, nil)
			}
			before := piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
			var desired domain.PiModel
			if tc.manual {
				desired = connected
			}
			if before.PiModel != desired || before.PiResolvedModel != connected || before.PiAccountProvider != connected.Provider {
				t.Fatalf("unexpected desired, resolved or verified model: %+v", before)
			}
			var project domain.Project
			piConnectionCall(t, server, http.MethodPost, "/api/v1/projects", `{"name":"离线项目"}`, "project", 201, &project)
			projectURL := "/api/v1/projects/" + string(project.ID)
			var channel domain.Channel
			piConnectionCall(t, server, http.MethodPost, projectURL+"/channels", `{"name":"离线群"}`, "channel", 201, &channel)
			channelURL := projectURL + "/channels/" + string(channel.ID)
			var member domain.Member
			piConnectionCall(t, server, http.MethodPost, channelURL+"/members",
				fmt.Sprintf(`{"name":"Pi 成员","role":"讨论","provider_id":"pi","model":%q}`, tc.model), "member", 201, &member)
			sent := sendPiConnectionMessage(t, server, channelURL,
				fmt.Sprintf(`{"content":"只讨论离线验证","recipient_member_ids":[%q]}`, member.ID), "message")
			if needsAccountCheck {
				fixture.observeAccountCheck(t, tc.resolved, changeVersion, nil)
			}
			run := waitPiConnectionRun(t, server, sent.ID)
			if leftover, err := filepath.Glob(filepath.Join(fixture.tmp, "agent-workspace-probe-*")); err != nil || len(leftover) != 0 {
				t.Errorf("isolated probe directories were not cleaned up: %v (%v)", leftover, err)
			}
			if run.State != tc.state || run.Receipt == nil {
				t.Fatalf("member model %q ended in %s, want %s: %+v", tc.model, run.State, tc.state, run.Receipt)
			}
			if changeVersion && !strings.Contains(run.Reason, "版本") {
				t.Errorf("missing executable version refusal: %s", run.Reason)
			}
			path := filepath.Join(fixture.root, "data", "providers", "pi-sessions", fmt.Sprintf("%x", sha256.Sum256([]byte(run.SessionID))), "fixture-trace.json")
			var trace piConnectionTrace
			data, err := os.ReadFile(path)
			if err != nil || json.Unmarshal(data, &trace) != nil || trace.Model != tc.resolved || !filepath.IsAbs(trace.SessionFile) ||
				trace.PID <= 1 || trace.PID != run.Process.PID || trace.PID != run.Process.PGID || run.Receipt.Process != run.Process || trace.EarlyBinding {
				t.Fatalf("native state trace = %+v, process = %+v, error = %v", trace, run.Process, err)
			}
			t.Logf("runtime pid=%d pgid=%d native=%s/%s session_file=%s executable=%s version=%s mcp_bound=%t prompt=%t",
				trace.PID, run.Process.PGID, trace.Model.Provider, trace.Model.Model, trace.SessionFile, before.Path, before.Version, trace.Bound, trace.Prompt)
			if prompt := tc.state != domain.RunNotStarted; trace.Bound != prompt || trace.Prompt != prompt || (run.AcceptedAt != nil) != prompt {
				t.Errorf("unexpected prompt or MCP authority: trace=%+v receipt=%+v", trace, run.Receipt)
			}
			var wantEvidence *domain.ProviderRunEvidence
			if tc.state == domain.RunSucceeded {
				wantEvidence = &domain.ProviderRunEvidence{Selection: before.Selection(), PiModel: tc.resolved,
					PiAccountProvider: tc.resolved.Provider, Outcome: domain.ModelResponse, Trust: domain.TrustedLocal}
			}
			evidence := run.Receipt.Provider
			if evidence != nil {
				t.Logf("receipt model=%s/%s account_provider=%s outcome=%s", evidence.PiModel.Provider, evidence.PiModel.Model, evidence.PiAccountProvider, evidence.Outcome)
				if wantEvidence != nil {
					wantEvidence.ObservedAt = evidence.ObservedAt
				}
			}
			if (evidence == nil) != (wantEvidence == nil) || (evidence != nil && (*evidence != *wantEvidence || evidence.ObservedAt.IsZero())) {
				t.Errorf("runtime evidence = %+v, want %+v", evidence, wantEvidence)
			}
			after := piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
			wantConnectivity := domain.ConnectivityUnchecked
			if tc.state == domain.RunSucceeded && tc.resolved == connected {
				wantConnectivity = domain.ConnectivityAvailable
			}
			if after.PiModel != desired || after.PiResolvedModel != connected || after.PiAccountProvider != connected.Provider ||
				after.Connectivity != wantConnectivity || (after.ConnectivityEvidence != nil) != (wantConnectivity == domain.ConnectivityAvailable) {
				t.Errorf("provider status = %+v, want the connected model's connectivity %s", after, wantConnectivity)
			}
			if tc.name == "auto_default" {
				newSettings := fmt.Sprintf(`{"defaultProvider":%q,"defaultModel":%q}`, piFixtureVendor, piFixtureOtherModel)
				if err := os.WriteFile(filepath.Join(fixture.host, "settings.json"), []byte(newSettings), 0600); err != nil {
					t.Fatal(err)
				}
				piConnectionCall(t, server, http.MethodPost, "/api/v1/providers/reprobe", "", "", 200, nil)
				updated := piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
				if updated.PiResolvedModel != (domain.PiModel{Provider: piFixtureVendor, Model: piFixtureOtherModel}) ||
					updated.Connectivity != domain.ConnectivityUnchecked || updated.ConnectivityEvidence != nil {
					t.Errorf("auto model change carried over the previous model's connectivity: %+v", updated)
				}
			}
		})
	}
}

func TestRESTPinningDiscoveredPiRetainsObservedEvidence(t *testing.T) {
	fixture := newPiConnectionFixture(t, fmt.Sprintf(`{"defaultProvider":%q,"defaultModel":%q}`, piFixtureVendor, piFixtureModel))
	t.Setenv("PATH", fixture.root)
	if err := os.Symlink(fixture.executable, filepath.Join(fixture.root, "pi")); err != nil {
		t.Fatal(err)
	}
	server, _, closeServer := fixture.openConfigured(t, true, "")
	status := func() domain.ProviderStatus {
		t.Helper()
		return piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
	}
	initial := status()
	if initial.Connectivity != domain.ConnectivityUnchecked || initial.Capabilities.Usage {
		t.Fatalf("discovery alone claimed model evidence: %+v", initial)
	}

	var project domain.Project
	piConnectionCall(t, server, http.MethodPost, "/api/v1/projects", `{"name":"离线安装证据"}`, "project", 201, &project)
	projectURL := "/api/v1/projects/" + string(project.ID)
	var channel domain.Channel
	piConnectionCall(t, server, http.MethodPost, projectURL+"/channels", `{"name":"离线群"}`, "channel", 201, &channel)
	channelURL := projectURL + "/channels/" + string(channel.ID)
	var member domain.Member
	piConnectionCall(t, server, http.MethodPost, channelURL+"/members", `{"name":"Pi 成员","provider_id":"pi"}`, "member", 201, &member)
	runEvidence := func(key string, selection domain.ProviderSelection) domain.ProviderStatus {
		t.Helper()
		sent := sendPiConnectionMessage(t, server, channelURL,
			fmt.Sprintf(`{"content":"只讨论离线验证","recipient_member_ids":[%q]}`, member.ID), key)
		run := waitPiConnectionRun(t, server, sent.ID)
		if run.State != domain.RunSucceeded || run.Receipt == nil || run.Receipt.Provider == nil || run.Receipt.Usage == nil ||
			run.Receipt.Provider.Selection != selection || run.Receipt.Provider.Outcome != domain.ModelResponse {
			t.Fatalf("temporary executable did not earn bound evidence: %+v", run)
		}
		observation := run.Receipt.ContextWindow
		if observation == nil || observation.NativeSessionID != run.Receipt.NativeSessionID || observation.LatestTokens == nil ||
			*observation.LatestTokens != 357 || observation.WindowTokens != 272000 {
			t.Fatalf("temporary executable did not return a bound context window: %+v", observation)
		}
		observed := status()
		if observed.Connectivity != domain.ConnectivityAvailable || observed.ConnectivityEvidence == nil ||
			observed.ConnectivityEvidence.ObservedAt != run.Receipt.Provider.ObservedAt || !observed.Capabilities.Usage || observed.TrustObservedAt == nil {
			t.Fatalf("execution evidence was not recorded: %+v", observed)
		}
		return observed
	}

	observed := runEvidence("run-discovered", initial.Selection())
	const selectionPath = "/api/v1/providers/pi/selection"
	choice := fmt.Sprintf(`{"path":%q,"version":%q}`, initial.Path, initial.Version)
	piConnectionCall(t, server, http.MethodPost, selectionPath, choice, "pin-discovered", 200, nil)
	assertRetained := func(phase string, observed domain.ProviderStatus) {
		t.Helper()
		got := status()
		if got.Connectivity != observed.Connectivity || got.ConnectivityEvidence == nil || *got.ConnectivityEvidence != *observed.ConnectivityEvidence ||
			!got.Capabilities.Usage || got.TrustObservedAt == nil || *got.TrustObservedAt != *observed.TrustObservedAt {
			t.Fatalf("%s: pinning the same installation lost observed evidence: connectivity=%s usage=%t trust_observed=%t, identity was %s, now %s",
				phase, got.Connectivity, got.Capabilities.Usage, got.TrustObservedAt != nil, observed.ExecutableIdentity, got.ExecutableIdentity)
		}
		t.Logf("%s retained the model and usage evidence observed at %s", phase, got.ConnectivityEvidence.ObservedAt.Format(time.RFC3339Nano))
	}
	assertRetained("after selection", observed)
	closeServer()
	server, adapter, _ := fixture.openConfigured(t, true, "")
	assertRetained("after restart", observed)

	pinned := runEvidence("run-pinned", status().Selection())
	piConnectionCall(t, server, http.MethodPost, "/api/v1/providers/reprobe", "", "", 200, nil)
	assertRetained("after a newer pinned run", pinned)
	piConnectionCall(t, server, http.MethodPost, selectionPath, `{}`, "clear-pinned", 200, nil)
	discovered := runEvidence("run-discovered-again", status().Selection())
	piConnectionCall(t, server, http.MethodPost, selectionPath, choice, "pin-again", 200, nil)
	assertRetained("after a newer discovery run", discovered)

	assertFresh := func(path string) {
		t.Helper()
		got := piConnectionStatus(t, server, path, domain.AccountLoggedIn)
		if got.Connectivity != domain.ConnectivityUnchecked || got.Capabilities.Usage || got.TrustObservedAt != nil {
			t.Fatalf("another installation inherited execution evidence: %+v", got)
		}
		t.Logf("%s has no inherited run evidence", path)
	}
	other := filepath.Join(fixture.root, "other", "node_modules", "@earendil-works", "pi-coding-agent")
	if err := os.CopyFS(other, os.DirFS(filepath.Dir(fixture.executable))); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fixture.root+string(os.PathListSeparator)+other)
	otherPath, err := filepath.EvalSymlinks(filepath.Join(other, "pi"))
	if err != nil {
		t.Fatal(err)
	}
	piConnectionCall(t, server, http.MethodPost, selectionPath, fmt.Sprintf(`{"path":%q,"version":%q}`, otherPath, initial.Version), "pin-other", 200, nil)
	assertFresh(otherPath)

	piConnectionCall(t, server, http.MethodPost, selectionPath, `{}`, "clear-other", 200, nil)
	prior, err := os.Stat(fixture.executable)
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(fixture.executable)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(script), "exec ", "exec\t", 1)
	if updated == string(script) {
		t.Fatal("replacement fixture did not change executable contents")
	}
	if err := os.WriteFile(fixture.executable, []byte(updated), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fixture.executable, prior.ModTime(), prior.ModTime()); err != nil {
		t.Fatal(err)
	}
	r := domain.RunRequest{ProviderID: "pi", SessionID: "replaced", CWD: fixture.root, Prompt: "离线验证"}
	if got, err := adapter.Run(t.Context(), r, nil); got.State != domain.RunNotStarted || got.Process.PID != 0 || !errors.Is(err, domain.Unavailable) {
		t.Fatalf("unprobed replacement launched: %+v, %v", got, err)
	}
	piConnectionCall(t, server, http.MethodPost, selectionPath, choice, "pin-replacement", 200, nil)
	assertFresh(fixture.executable)
}

func TestRESTSelectedPiExecutableEarnsItsOwnEvidence(t *testing.T) {
	fixture := newPiConnectionFixture(t, fmt.Sprintf(`{"defaultProvider":%q,"defaultModel":%q}`, piFixtureVendor, piFixtureModel))
	script, err := os.ReadFile(fixture.executable)
	if err != nil {
		t.Fatal(err)
	}
	writeExecutable := func(generation string) {
		t.Helper()
		shebang, command, _ := strings.Cut(string(script), "\n")
		body := fmt.Sprintf("%s\nexport PI_CONNECTION_FIXTURE_EXECUTABLE=%s\n%s", shebang, generation, command)
		if err := os.WriteFile(fixture.executable, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeExecutable("A")
	server, _, closeServer := fixture.open(t, true)
	const selectionPath = "/api/v1/providers/pi/selection"
	choice := fmt.Sprintf(`{"path":%q,"version":"1.5.2"}`, fixture.executable)
	piConnectionCall(t, server, http.MethodPost, selectionPath, choice, "select-a", 200, nil)

	var project domain.Project
	piConnectionCall(t, server, http.MethodPost, "/api/v1/projects", `{"name":"离线安装证据"}`, "project", 201, &project)
	projectURL := "/api/v1/projects/" + string(project.ID)
	var channel domain.Channel
	piConnectionCall(t, server, http.MethodPost, projectURL+"/channels", `{"name":"离线群"}`, "channel", 201, &channel)
	channelURL := projectURL + "/channels/" + string(channel.ID)
	var member domain.Member
	piConnectionCall(t, server, http.MethodPost, channelURL+"/members", `{"name":"Pi 成员","provider_id":"pi"}`, "member", 201, &member)
	run := func(generation string) domain.ProviderStatus {
		t.Helper()
		sent := sendPiConnectionMessage(t, server, channelURL,
			fmt.Sprintf(`{"content":"只讨论离线验证","recipient_member_ids":[%q]}`, member.ID), "run-"+generation)
		got := waitPiConnectionRun(t, server, sent.ID)
		status := piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
		if got.State != domain.RunSucceeded || got.Receipt == nil || got.Receipt.Text != "离线执行完成 "+generation || got.Receipt.Provider == nil ||
			got.Receipt.Provider.Selection != status.Selection() || status.Connectivity != domain.ConnectivityAvailable || status.ConnectivityEvidence == nil ||
			status.ConnectivityEvidence.Outcome != domain.ModelResponse || status.ConnectivityEvidence.ObservedAt != got.Receipt.Provider.ObservedAt ||
			status.TrustObservedAt == nil || *status.TrustObservedAt != got.Receipt.Provider.ObservedAt {
			t.Fatalf("fixture %s did not earn its own evidence: run=%s receipt=%+v status=%+v", generation, got.State, got.Receipt, status)
		}
		return status
	}
	assertRestored := func(want domain.ProviderStatus) {
		t.Helper()
		got := piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
		if got.Selection() != want.Selection() || got.Connectivity != want.Connectivity ||
			got.ConnectivityEvidence == nil || *got.ConnectivityEvidence != *want.ConnectivityEvidence {
			t.Errorf("unchanged installation lost evidence on restart: %+v", got)
		}
	}
	a := run("A")
	closeServer()
	server, _, closeServer = fixture.open(t, true)
	assertRestored(a)

	prior, err := os.Stat(fixture.executable)
	if err != nil {
		t.Fatal(err)
	}
	writeExecutable("B")
	if err := os.Chtimes(fixture.executable, prior.ModTime(), prior.ModTime()); err != nil {
		t.Fatal(err)
	}
	var reprobed []domain.ProviderStatus
	piConnectionCall(t, server, http.MethodPost, "/api/v1/providers/reprobe", "", "", 200, &reprobed)
	if !slices.ContainsFunc(reprobed, func(status domain.ProviderStatus) bool {
		return status.ID == "pi" && status.Install == domain.InstallIncompatible && status.Path == fixture.executable
	}) {
		t.Fatalf("replaced saved executable was accepted: %+v", reprobed)
	}
	piConnectionCall(t, server, http.MethodPost, selectionPath, choice, "without-clear", 409, nil)
	assertFresh := func(mode string) {
		t.Helper()
		status := piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
		if status.Connectivity != domain.ConnectivityUnchecked || status.ConnectivityEvidence != nil || status.TrustObservedAt != nil ||
			status.Capabilities.MCP || status.Capabilities.Sandbox {
			t.Errorf("%s replacement inherited executable A's evidence: connectivity=%s trust=%s capabilities=%+v",
				mode, status.Connectivity, status.Trust, status.Capabilities)
		}
	}
	piConnectionCall(t, server, http.MethodPost, selectionPath, `{"path":""}`, "clear-a", 200, nil)
	assertFresh("default")
	piConnectionCall(t, server, http.MethodPost, selectionPath, choice, "select-b", 200, nil)
	assertFresh("explicitly selected")
	b := run("B")
	if a.Selection() == b.Selection() {
		t.Error("different executables earned receipts for the same selection")
	}
	closeServer()
	server, _, _ = fixture.open(t, true)
	assertRestored(b)
}

func TestRESTPiConnectionChecksIdempotencyBeforeModelValidation(t *testing.T) {
	fixture := newPiConnectionFixture(t, `{}`)
	server, _, _ := fixture.open(t, true)
	const path = "/api/v1/providers/pi/connection"
	const savedKey = "connect"
	const incomplete = `{"provider":"offline-vendor"}`
	want := domain.PiModel{Provider: piFixtureVendor, Model: piFixtureModel}
	var saved domain.PiModel
	piConnectionCall(t, server, http.MethodPost, path, piFixtureChoice, savedKey, http.StatusOK, &saved)
	before := piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
	if saved != want || before.PiModel != want || before.CheckedAt.IsZero() {
		t.Fatalf("initial connection did not commit and probe the model: saved=%+v status=%+v", saved, before)
	}

	piConnectionCall(t, server, http.MethodPost, path, incomplete, "new-key", http.StatusBadRequest, nil)
	piConnectionCall(t, server, http.MethodPost, path, `{"provider":`, "malformed-json", http.StatusBadRequest, nil)
	piConnectionCall(t, server, http.MethodPost, path, incomplete, savedKey, http.StatusConflict, nil)
	var replay domain.PiModel
	piConnectionCall(t, server, http.MethodPost, path, piFixtureChoice, savedKey, http.StatusOK, &replay)
	after := piConnectionStatus(t, server, fixture.executable, domain.AccountLoggedIn)
	if replay != saved || after.PiModel != before.PiModel || after.PiResolvedModel != before.PiResolvedModel || !after.CheckedAt.Equal(before.CheckedAt) {
		t.Fatalf("rejected requests or replay changed the connection: replay=%+v before=%+v after=%+v", replay, before, after)
	}
}

func TestRESTPiManualConnectionDispatchesWithOriginalAuth(t *testing.T) {
	testRESTPiManualConnection(t, false)
}

func TestRESTRegistryPiManualConnection(t *testing.T) {
	testRESTPiManualConnection(t, true)
}

func testRESTPiManualConnection(t *testing.T, useRegistry bool) {
	t.Helper()
	ctx := context.Background()
	fixture := newPiConnectionFixture(t, `{}`)
	authPath := filepath.Join(fixture.host, "auth.json")
	var authBefore unix.Stat_t
	if err := unix.Stat(authPath, &authBefore); err != nil {
		t.Fatal(err)
	}
	server, adapter, closeServer := fixture.open(t, useRegistry)
	call := func(method, path, body, key string, want int, out any) {
		t.Helper()
		piConnectionCall(t, server, method, path, body, key, want, out)
	}
	assertStatus := func(want domain.AccountState) domain.ProviderStatus {
		t.Helper()
		return piConnectionStatus(t, server, fixture.executable, want)
	}
	assertStatus(domain.AccountUnknown)
	blocked := domain.RunRequest{ProviderID: "pi", SessionID: "blocked", CWD: fixture.root, Prompt: "unverified", MCPURL: fixture.mcpURL, MCPToken: "fixture"}
	if receipt, err := adapter.Run(ctx, blocked, nil); receipt.State != domain.RunNotStarted || !errors.Is(err, domain.Unavailable) {
		t.Fatalf("unverified MCP run = %+v, %v", receipt, err)
	}
	t.Log("unverified Pi MCP execution refused before starting")

	const connectionPath = "/api/v1/providers/pi/connection"
	wantChoice := domain.PiModel{Provider: piFixtureVendor, Model: piFixtureModel}
	assertConnected := func() {
		t.Helper()
		status := assertStatus(domain.AccountLoggedIn)
		if status.PiModel != wantChoice || status.PiResolvedModel != wantChoice || status.PiAccountProvider != wantChoice.Provider ||
			status.CheckedAt.IsZero() || status.Evidence == "" ||
			status.Connectivity != domain.ConnectivityUnchecked || status.ConnectivityEvidence != nil {
			t.Fatalf("Pi connection status = %+v, want probed model %+v with unchecked connectivity", status, wantChoice)
		}
	}
	var saved domain.PiModel
	call(http.MethodPost, connectionPath, piFixtureChoice, "connect", 200, &saved)
	if saved != wantChoice {
		t.Fatalf("connection response = %+v, want %+v", saved, wantChoice)
	}
	assertConnected()
	var authAfter unix.Stat_t
	if err := unix.Stat(authPath, &authAfter); err != nil || authAfter.Ino != authBefore.Ino || authAfter.Dev != authBefore.Dev ||
		authAfter.Mtim != authBefore.Mtim || authAfter.Ctim != authBefore.Ctim || authAfter.Nlink != authBefore.Nlink {
		t.Fatalf("original auth was replaced, modified or linked: %v", err)
	}
	if data, err := os.ReadFile(authPath); err != nil || string(data) != piFixtureAuth {
		t.Fatal("original auth contents changed")
	}
	if _, err := os.Stat(authPath + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("connection left an auth lock: %v", err)
	}
	if w := callHTTP(t, server, http.MethodPost, connectionPath, piFixtureChoice, http.Header{
		"Origin": {"http://unrelated.invalid"}, "Idempotency-Key": {"foreign"},
	}); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin connection returned %d: %s", w.Code, w.Body)
	}
	call(http.MethodPost, connectionPath, piFixtureChoice, "", 400, nil)
	call(http.MethodPost, connectionPath, `{"provider":"offline-vendor","model":"--help"}`, "invalid", 400, nil)
	call(http.MethodPost, connectionPath, `{"provider":"offline-vendor","model":"offline-one"}`, "connect", 409, nil)
	for _, tc := range []struct {
		key, choice string
		account     domain.AccountState
	}{
		{"alias", `{"provider":"offline-vendor","model":"offline-one"}`, domain.AccountUnknown},
		{"wrong-auth-vendor", `{"provider":"offline-other","model":"family/offline-one"}`, domain.AccountUnknown},
		{"missing-auth", `{"provider":"offline-unauthenticated","model":"family/offline-one"}`, domain.AccountLoggedOut},
	} {
		call(http.MethodPost, connectionPath, tc.choice, tc.key, 200, nil)
		t.Logf("connection %s", tc.key)
		assertStatus(tc.account)
		if receipt, err := adapter.Run(ctx, blocked, nil); receipt.State != domain.RunNotStarted || !errors.Is(err, domain.Unavailable) {
			t.Fatalf("unverified %s allowed execution: %+v, %v", tc.key, receipt, err)
		}
	}
	call(http.MethodPost, connectionPath, piFixtureChoice, "connect-again", 200, nil)
	call(http.MethodPost, "/api/v1/providers/pi/selection", fmt.Sprintf(`{"path":%q,"version":"1.5.2"}`, fixture.executable), "pin-pi", 200, nil)
	call(http.MethodPost, "/api/v1/providers/reprobe", "", "", 200, nil)
	assertConnected()
	closeServer()
	server, adapter, closeServer = fixture.open(t, useRegistry)
	assertConnected()
	blocked.Model = "offline-other/another-model"
	if receipt, err := adapter.Run(ctx, blocked, nil); receipt.State != domain.RunNotStarted || receipt.AcceptedAt != nil || !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("different runtime vendor was allowed to prompt: %+v, %v", receipt, err)
	}

	var project domain.Project
	call(http.MethodPost, "/api/v1/projects", `{"name":"离线项目"}`, "project", 201, &project)
	projectURL := "/api/v1/projects/" + string(project.ID)
	var channel domain.Channel
	call(http.MethodPost, projectURL+"/channels", `{"name":"离线群"}`, "channel", 201, &channel)
	channelURL := projectURL + "/channels/" + string(channel.ID)
	var member domain.Member
	call(http.MethodPost, channelURL+"/members", `{"name":"Pi 成员","role":"讨论","provider_id":"pi"}`, "member", 201, &member)
	sent := sendPiConnectionMessage(t, server, channelURL,
		fmt.Sprintf(`{"content":"只讨论离线验证","recipient_member_ids":[%q]}`, member.ID), "message")
	run := waitPiConnectionRun(t, server, sent.ID)
	if run.State != domain.RunSucceeded || run.AcceptedAt == nil || run.Receipt == nil || run.Receipt.Provider == nil ||
		run.Receipt.Provider.Selection.Path != fixture.executable || run.Receipt.Text != "离线执行完成" {
		t.Fatalf("unexpected execution receipt: %+v", run)
	}
	t.Logf("scheduled Pi turn %s accepted its delivery and returned a model receipt", run.State)
	status := assertStatus(domain.AccountLoggedIn)
	if status.PiModel != wantChoice || status.Connectivity != domain.ConnectivityAvailable ||
		status.ConnectivityEvidence == nil || status.ConnectivityEvidence.Outcome != domain.ModelResponse {
		t.Fatalf("first scheduled run did not record connectivity evidence: %+v", status)
	}
	closeServer()
	server, _, _ = fixture.open(t, useRegistry)
	if restored := assertStatus(domain.AccountLoggedIn); restored.PiModel != wantChoice || restored.Connectivity != status.Connectivity ||
		restored.ConnectivityEvidence == nil || *restored.ConnectivityEvidence != *status.ConnectivityEvidence {
		t.Fatalf("reload lost model selection or connectivity evidence: %+v", restored)
	}
	var report domain.UsageReport
	call(http.MethodGet, "/api/v1/me/usage?session_id="+string(run.SessionID), "", "", 200, &report)
	if len(report.Items) != 1 || report.Items[0].MessageID != sent.ID || report.Items[0].RunID != run.ID ||
		report.Items[0].Model != piFixtureModel || report.Items[0].CostBasis != domain.UsageUnknown ||
		report.Totals.Calls != 1 || report.Totals.Input != 2 || report.Totals.Output != 1 || report.Totals.CacheRead != 9 || report.Totals.CacheWrite != 3 {
		t.Fatalf("persisted Pi usage disagrees with message_end: %+v", report)
	}
	call(http.MethodPost, connectionPath, `{}`, "clear", 200, nil)
	call(http.MethodPost, connectionPath, piFixtureChoice, "connect", 200, &saved)
	if status := assertStatus(domain.AccountUnknown); status.PiModel != (domain.PiModel{}) || status.Connectivity != domain.ConnectivityUnchecked ||
		status.ConnectivityEvidence != nil || saved != wantChoice {
		t.Fatalf("replay restored the old model or evidence: %+v", status)
	}
}

type piConnectionFixture struct {
	root, host, tmp, executable, mcpURL string
	router                              piFixtureRouter
	beforeStart                         func(*http.Server)
}

type piFixtureRouter struct {
	requestWork bool
}

func (fixture piFixtureRouter) ProposeMessageRoute(ctx context.Context, request routeproposal.Request) (routeproposal.Proposal, error) {
	if err := ctx.Err(); err != nil {
		return routeproposal.Proposal{}, err
	}
	var prompt struct {
		Message    string `json:"message"`
		CurrentRef string `json:"current_message_ref"`
		Speakers   []struct {
			Ref string `json:"ref"`
		} `json:"visible_speakers"`
	}
	if err := json.Unmarshal([]byte(request.Prompt()), &prompt); err != nil {
		return routeproposal.Proposal{}, err
	}
	action := routeproposal.Discuss
	var speaker, criterion any
	if len(prompt.Speakers) > 0 {
		speaker = prompt.Speakers[0].Ref
	}
	if fixture.requestWork && prompt.Message == piFixtureWorkRequest {
		action = routeproposal.NewWork
		criterion = map[string]string{"source_ref": prompt.CurrentRef, "quote": piFixtureWorkAcceptance}
	}
	frame, err := json.Marshal(map[string]any{
		"action": action, "task_ref": nil, "speaker_ref": speaker,
		"reason": "根据离线测试请求安排频道协作", "goal_summary": "准备固定样本供独立验证",
		"workspace_need": "none", "workspace_target": map[string]any{"kind": "none", "root_ref": nil},
		"directory_limit": "unchanged", "clarification": nil, "objective_ref": nil, "acceptance_criterion": criterion,
	})
	if err != nil {
		return routeproposal.Proposal{}, err
	}
	return request.Decode(strings.NewReader(string(frame)))
}

func newPiConnectionFixture(t *testing.T, settings string) piConnectionFixture {
	t.Helper()
	root, host, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("PI_CODING_AGENT_DIR", host)
	t.Setenv("PI_CONNECTION_FIXTURE_SOURCE", host)
	for name, body := range map[string]string{"settings.json": settings, "auth.json": piFixtureAuth} {
		if err := os.WriteFile(filepath.Join(host, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	executable := filepath.Join(root, "node_modules", "@earendil-works", "pi-coding-agent", "pi")
	if err := os.MkdirAll(filepath.Dir(executable), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(executable), "package.json"), []byte(`{"name":"@earendil-works/pi-coding-agent","version":"1.5.2","bin":"pi"}`), 0600); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestPiConnectionFixture$' -- \"$@\"\n", os.Args[0])
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	return piConnectionFixture{root: root, host: host, tmp: tmp, executable: physical, mcpURL: "http://" + DefaultAddress + domain.MemberMCPPath}
}

func (f piConnectionFixture) open(t *testing.T, useRegistry bool) (*http.Server, domain.Provider, func()) {
	t.Helper()
	return f.openConfigured(t, useRegistry, f.executable)
}

func (f piConnectionFixture) openConfigured(t *testing.T, useRegistry bool, configuredPath string) (*http.Server, domain.Provider, func()) {
	t.Helper()
	data := filepath.Join(f.root, "data")
	native := provider.New(configuredPath, filepath.Join(f.root, "missing-codex"), filepath.Join(data, "providers"))
	var adapter interface {
		domain.Provider
		Close() error
	} = native
	if useRegistry {
		registry, err := provider.NewRegistry(native)
		if err != nil {
			t.Fatal(err)
		}
		adapter = registry
	}
	db, err := store.Open(filepath.Join(f.root, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := platform.New(platform.Config{DataDir: data, MCPURL: f.mcpURL, MessageRouter: f.router}, db, adapter)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	closeServer := sync.OnceFunc(func() {
		if err := errors.Join(s.Close(), adapter.Close(), db.Close()); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(closeServer)
	server := serverFor(t, s, DefaultAddress)
	if f.beforeStart != nil {
		f.beforeStart(server)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return server, adapter, closeServer
}

func (f piConnectionFixture) observeAccountCheck(t *testing.T, want domain.PiModel, changeVersion bool, beforeRelease func()) {
	t.Helper()
	check := f.waitAccountCheck(t, want)
	if beforeRelease != nil {
		beforeRelease()
	}
	if changeVersion {
		manifest := filepath.Join(filepath.Dir(f.executable), "package.json")
		if err := os.WriteFile(manifest, []byte(`{"name":"@earendil-works/pi-coding-agent","version":"1.5.3","bin":"pi"}`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Log("changed fixture version 1.5.2 -> 1.5.3 while the alternate-model account check was active")
	}
	if err := os.WriteFile(check+".release", nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func (f piConnectionFixture) waitAccountCheck(t *testing.T, want domain.PiModel) string {
	t.Helper()
	pattern := filepath.Join(f.tmp, "agent-workspace-probe-*", "fixture-account-check")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 1 {
			checked, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			expected := want.Provider + "/" + want.Model
			if string(checked) != expected {
				t.Fatalf("alternate-model account check observed %q, want %q", checked, expected)
			}
			return files[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("alternate-model account check did not start")
	return ""
}

func piConnectionCall(t *testing.T, server *http.Server, method, path, body, key string, want int, out any) {
	t.Helper()
	headers := http.Header{}
	if key != "" {
		headers.Set("Idempotency-Key", key)
	}
	w := callHTTP(t, server, method, path, body, headers)
	if w.Code != want {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func piConnectionStatus(t *testing.T, server *http.Server, path string, want domain.AccountState) domain.ProviderStatus {
	t.Helper()
	var statuses []domain.ProviderStatus
	piConnectionCall(t, server, http.MethodGet, "/api/v1/providers", "", "", 200, &statuses)
	for _, status := range statuses {
		if status.ID != "pi" {
			continue
		}
		if status.Account != want || status.Install != domain.InstallPresent || status.Path != path ||
			status.Version != "1.5.2" || status.Transport != "rpc" {
			t.Fatalf("Pi status = %+v, want account=%s on the selected installation", status, want)
		}
		t.Logf("GET providers: pi account=%s connectivity=%s evidence=%q", status.Account, status.Connectivity, status.Evidence)
		return status
	}
	t.Fatal("GET providers omitted Pi")
	return domain.ProviderStatus{}
}

func sendPiConnectionMessage(t *testing.T, server *http.Server, channelURL, body, key string) domain.Message {
	t.Helper()
	var sent domain.MessageResult
	piConnectionCall(t, server, http.MethodPost, channelURL+"/messages", body, key, http.StatusCreated, &sent)
	if sent.Message.ID == "" || sent.Message.Route == nil || sent.Message.Route.Status != domain.MessageRoutePending ||
		len(sent.Deliveries) != 0 || sent.Task != nil || sent.Decision != nil {
		t.Fatalf("expected a saved message awaiting arrangement: %+v", sent)
	}
	return sent.Message
}

func waitPiConnectionRoute(t *testing.T, server *http.Server, channelURL string, messageID domain.ID) domain.Message {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		var page domain.Page[domain.Message]
		piConnectionCall(t, server, http.MethodGet, channelURL+"/history?message_id="+string(messageID), "", "", http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].ID != messageID || page.Items[0].Route == nil {
			t.Fatalf("expected to read the saved routing record for message %s, got %+v", messageID, page)
		}
		message := page.Items[0]
		if message.Route.Status != domain.MessageRoutePending {
			return message
		}
		if time.Now().After(deadline) {
			t.Fatalf("routing remained pending for message %s", messageID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitPiConnectionRun(t *testing.T, server *http.Server, messageID domain.ID) domain.AgentRun {
	t.Helper()
	return waitPiConnectionRunMatch(t, server, func(run domain.AgentRun) bool {
		return run.Trigger != nil && run.Trigger.ID == messageID
	})
}

func waitPiConnectionRunMatch(t *testing.T, server *http.Server, match func(domain.AgentRun) bool) domain.AgentRun {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		var runs domain.Page[domain.AgentRun]
		piConnectionCall(t, server, http.MethodGet, "/api/v1/me/agent-runs", "", "", 200, &runs)
		for _, run := range runs.Items {
			if match(run) && run.State != domain.RunStarting && run.State != domain.RunRunning {
				return run
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("Pi delivery did not complete: %+v", runs.Items)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type piConnectionTrace struct {
	PID                         int
	SessionFile                 string
	Model                       domain.PiModel
	EarlyBinding, Bound, Prompt bool
}

func TestPiConnectionFixture(t *testing.T) {
	sep := slices.Index(os.Args, "--")
	if sep < 0 {
		return
	}
	args := os.Args[sep+1:]
	arg := func(key string) string {
		if i := slices.Index(args, key); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	emit := func(frame any) {
		if err := json.NewEncoder(os.Stdout).Encode(frame); err != nil {
			os.Exit(10)
		}
	}
	verifierFixture := os.Getenv("PI_CONNECTION_FIXTURE_VERIFIER") == "1"
	original := os.Getenv("PI_CONNECTION_FIXTURE_SOURCE")
	home := os.Getenv("PI_CODING_AGENT_DIR")
	vendor, model := arg("--provider"), arg("--model")
	slowBareCheck := verifierFixture && model != "" && model == os.Getenv("PI_CONNECTION_FIXTURE_SLOW_BARE_CHECK")
	tmp := os.Getenv("TMPDIR")
	checkFile := filepath.Join(tmp, "fixture-account-check")
	const bindingEnv = "AW_MEMBER_MCP_BINDING_FILE"
	if args[0] == "auth" {
		if !slices.Equal(args, []string{"auth", "check", "--provider", vendor, "--model", model, "--json", "--no-refresh"}) ||
			home != original || os.Getenv("PI_OFFLINE") != "1" || os.Getenv(bindingEnv) != "" || os.Getenv("AW_MEMBER_MCP_URL") != "" ||
			os.Getenv("AW_MEMBER_MCP_TOKEN") != "" {
			os.Exit(11)
		}
		data, err := os.ReadFile(filepath.Join(home, "auth.json"))
		revoked := verifierFixture && string(data) == "{}"
		if err != nil || (string(data) != piFixtureAuth && !revoked) {
			os.Exit(12)
		}
		if revoked || vendor == "offline-unauthenticated" || vendor == "offline-missing" {
			emit(map[string]string{"status": "not_ready", "provider": vendor, "reason": "credentials_not_configured"})
			os.Exit(1)
		}
		verified := piFixtureVendor
		if os.Getenv("PI_CONNECTION_FIXTURE_OTHER_READY") == "1" && vendor == piFixtureOtherVendor && model == "another-model" {
			verified = vendor
		}
		ref := vendor + "/" + model
		if gates := os.Getenv("PI_CONNECTION_FIXTURE_ACCOUNT_CHECK_READY_AT"); gates != "" {
			var readyAt map[string]time.Time
			if json.Unmarshal([]byte(gates), &readyAt) != nil {
				os.Exit(23)
			}
			time.Sleep(time.Until(readyAt[ref]))
		}
		hold := os.Getenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK")
		prefix := os.Getenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK_PREFIX")
		if hold == ref || (hold == "1" && (vendor != piFixtureVendor || model != piFixtureModel)) ||
			(prefix != "" && strings.HasPrefix(ref, prefix)) {
			if err := os.WriteFile(checkFile, []byte(ref), 0600); err != nil {
				os.Exit(17)
			}
			for {
				if _, err := os.Stat(checkFile + ".release"); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		if slowBareCheck {
			time.Sleep(piFixtureSlowAccountCheck)
		}
		emit(map[string]string{"status": "ready", "provider": verified, "authType": "oauth"})
		os.Exit(0)
	}
	if slowBareCheck && vendor == "" {
		time.Sleep(piFixtureSlowModelResolution)
	}
	if model == "offline-one" {
		model = piFixtureModel
	}
	if vendor == "" && strings.HasPrefix(model, piFixtureOtherVendor+"/") {
		vendor, model = piFixtureOtherVendor, strings.TrimPrefix(model, piFixtureOtherVendor+"/")
	} else if vendor == "" && verifierFixture && strings.HasPrefix(model, piFixtureVendor+"/budget-") {
		vendor, model = piFixtureVendor, strings.TrimPrefix(model, piFixtureVendor+"/")
	} else if vendor == "" && (model == piFixtureOtherModel || model == "family/switched" || (verifierFixture && model == piFixtureBareModel)) {
		vendor = piFixtureVendor
	} else if vendor == "" && (model == "family/unmatched" || (verifierFixture && model == piFixtureVendor+"/family/unmatched")) {
		vendor, model = piFixtureVendor, piFixtureModel
	} else if vendor == "" || model == "" {
		vendor, model = "unknown", "unknown"
	}
	sessionDir := arg("--session-dir")
	sessionFile := ""
	if sessionDir != "" {
		sessionFile = filepath.Join(sessionDir, "fixture.jsonl")
	} else if _, err := os.Lstat(filepath.Join(home, "auth.json")); home == original || !os.IsNotExist(err) {
		os.Exit(16)
	}
	trace := piConnectionTrace{PID: os.Getpid(), SessionFile: sessionFile, Model: domain.PiModel{Provider: vendor, Model: model}}
	tracePath := filepath.Join(sessionDir, "fixture-trace.json")
	mcpURL := os.Getenv("AW_MEMBER_MCP_URL")
	verifying := verifierFixture && mcpURL == "http://"+DefaultAddress+domain.VerifierMCPPath
	verificationPath := filepath.Join(sessionDir, "fixture-verification.json")
	writeTrace := func() {
		data, err := json.Marshal(trace)
		if err != nil || os.WriteFile(tracePath, data, 0600) != nil {
			os.Exit(18)
		}
	}
	in := json.NewDecoder(os.Stdin)
	for {
		var frame struct{ ID, Type, Message string }
		if in.Decode(&frame) != nil {
			os.Exit(0)
		}
		var data any
		switch frame.Type {
		case "get_state":
			if sessionDir != "" && !trace.Bound {
				binding := os.Getenv(bindingEnv)
				_, err := os.Lstat(binding)
				trace.EarlyBinding = !filepath.IsAbs(binding) || !os.IsNotExist(err) || os.Getenv("AW_MEMBER_MCP_TOKEN") != ""
				writeTrace()
			}
			data = map[string]any{"sessionId": "fixture-native", "sessionFile": sessionFile,
				"model": map[string]string{"provider": vendor, "id": model}}
		case "get_session_stats":
			data = map[string]any{"sessionId": "fixture-native", "contextUsage": map[string]int{"tokens": 357, "contextWindow": 272000}}
		case "get_entries":
			data = map[string]any{"entries": []any{}}
		case "get_commands":
			data = map[string]any{"commands": []any{map[string]string{"name": "aw-member-rebind", "source": "extension"}}}
		case "prompt":
			binding, err := os.ReadFile(os.Getenv(bindingEnv))
			if sessionFile == "" || (mcpURL != "http://"+DefaultAddress+domain.MemberMCPPath && !verifying) || err != nil || len(binding) == 0 {
				os.Exit(13)
			}
			if frame.Message == "/aw-member-rebind" {
				digest := fmt.Sprintf("%x", sha256.Sum256(binding))
				if err := os.WriteFile(filepath.Join(tmp, "member-binding.ack"), []byte(digest), 0600); err != nil {
					os.Exit(20)
				}
				trace.Bound = true
				writeTrace()
				data = map[string]string{"disposition": "handled"}
				break
			}
			expectedPrompt := "只讨论离线验证"
			if verifierFixture {
				expectedPrompt = piFixtureWorkRequest
			}
			if !trace.Bound || (!verifying && !strings.Contains(frame.Message, expectedPrompt)) {
				os.Exit(21)
			}
			trace.Prompt = true
			writeTrace()
			if err := os.WriteFile(sessionFile, []byte("{\"type\":\"session\",\"id\":\"fixture-native\"}\n"), 0600); err != nil {
				os.Exit(14)
			}
			data = map[string]string{"disposition": "started"}
		default:
			os.Exit(15)
		}
		emit(map[string]any{"id": frame.ID, "type": "response", "command": frame.Type, "success": true, "data": data})
		if frame.Type == "prompt" && frame.Message != "/aw-member-rebind" {
			if verifying {
				proof, err := json.Marshal(map[string]string{"prompt": frame.Message, "binding": os.Getenv(bindingEnv)})
				if err != nil || os.WriteFile(verificationPath, proof, 0600) != nil {
					os.Exit(22)
				}
				for {
					if _, err := os.Stat(verificationPath + ".release"); err == nil {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			reported := model
			if model == "family/switched" {
				reported = piFixtureModel
			}
			reply := "离线执行完成"
			if generation := os.Getenv("PI_CONNECTION_FIXTURE_EXECUTABLE"); generation != "" {
				reply += " " + generation
			}
			emit(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "stop",
				"provider": vendor, "model": reported,
				"usage":   map[string]int{"input": 2, "output": 1, "cacheRead": 9, "cacheWrite": 3},
				"content": []any{map[string]string{"type": "text", "text": reply}}}})
			emit(map[string]any{"type": "agent_settled", "aborted": false})
		}
	}
}
