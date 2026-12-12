package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const (
	piFixtureBareModel           = "offline-bare"
	piFixtureSlowModelResolution = 7 * time.Second
	piFixtureSlowAccountCheck    = 9 * time.Second
)

const (
	piFixtureCandidateRequestTimeout = 12 * time.Second
	piFixtureWorkAcceptance          = "交付一份可独立验证的固定样本"
	piFixtureWorkRequest             = "请开始准备样本。验收条件是" + piFixtureWorkAcceptance
)

type piVerifierCase struct {
	name, defaultVendor string
	registry            bool
	account             domain.AccountState
	verifierModel       domain.PiModel
}

func TestRESTPiVerifierUsesConfiguredAccount(t *testing.T) {
	const unavailableVendor = "offline-unauthenticated"
	testRESTPiVerifierCases(t, []piVerifierCase{
		{"unknown_default", unavailableVendor, false, domain.AccountUnknown, domain.PiModel{Provider: piFixtureVendor, Model: piFixtureOtherModel}},
		{"logged_out_default", unavailableVendor, true, domain.AccountLoggedOut, domain.PiModel{Provider: piFixtureVendor, Model: piFixtureOtherModel}},
		{"revoked_default", piFixtureVendor, true, domain.AccountLoggedIn, domain.PiModel{Provider: piFixtureVendor, Model: piFixtureModel}},
	})
}

func TestRESTPiVerifierUsesExplicitAccount(t *testing.T) {
	testRESTPiVerifierCases(t, []piVerifierCase{
		{"ready_default", piFixtureVendor, true, domain.AccountLoggedIn, domain.PiModel{Provider: piFixtureOtherVendor, Model: "another-model"}},
		{"ready_default_bare_slash", piFixtureVendor, true, domain.AccountLoggedIn, domain.PiModel{Provider: piFixtureVendor, Model: piFixtureOtherModel}},
		{"ready_default_bare", piFixtureVendor, true, domain.AccountLoggedIn, domain.PiModel{Provider: piFixtureVendor, Model: piFixtureBareModel}},
	})
}

func TestRESTPiVerifierCandidateChecks(t *testing.T) {
	testRESTPiVerifierCases(t, []piVerifierCase{
		{"request_slow_bare_account", piFixtureVendor, true, domain.AccountLoggedIn, domain.PiModel{}},
		{"candidate_slow_account", piFixtureVendor, true, domain.AccountLoggedIn, domain.PiModel{}},
		{"candidate_default_aliases", piFixtureVendor, true, domain.AccountLoggedIn, domain.PiModel{}},
		{"candidate_budget", piFixtureVendor, false, domain.AccountLoggedIn, domain.PiModel{}},
		{"candidate_pages", piFixtureVendor, false, domain.AccountLoggedIn, domain.PiModel{}},
	})
}

func testRESTPiVerifierCases(t *testing.T, cases []piVerifierCase) {
	t.Helper()
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := fmt.Sprintf(`{"defaultProvider":%q,"defaultModel":%q}`, tc.defaultVendor, piFixtureModel)
			fixture := newPiConnectionFixture(t, settings)
			fixture.router = piFixtureRouter{requestWork: true}
			t.Setenv("PI_CONNECTION_FIXTURE_VERIFIER", "1")
			t.Setenv("PI_CONNECTION_FIXTURE_OTHER_READY", "1")
			var server *http.Server
			var project domain.Project
			var channel domain.Channel
			var owner domain.Member
			var channelURL string
			call := func(method, path, body, key string, status int, out any) {
				t.Helper()
				piConnectionCall(t, server, method, path, body, key, status, out)
			}
			member := func(name, ref string) domain.Member {
				t.Helper()
				var result domain.Member
				call("POST", channelURL+"/members", fmt.Sprintf(`{"name":%q,"provider_id":"pi","model":%q}`, name, ref), name, 201, &result)
				return result
			}
			fixture.beforeStart = func(initial *http.Server) {
				server = initial
				call("POST", "/api/v1/projects", `{"name":"离线验证项目"}`, "project", 201, &project)
				channelPrefix := "/api/v1/projects/" + string(project.ID) + "/channels"
				call("POST", channelPrefix, `{"name":"交付频道"}`, "channel", 201, &channel)
				channelURL = channelPrefix + "/" + string(channel.ID)
				ownerModel := piFixtureVendor + "/" + piFixtureOtherModel
				if tc.account == domain.AccountLoggedIn {
					ownerModel = ""
				}
				owner = member("交付成员", ownerModel)
			}
			server, _, closeServer := fixture.open(t, tc.registry)
			fixture.beforeStart = nil
			if tc.account == domain.AccountLoggedOut {
				body := fmt.Sprintf(`{"provider":%q,"model":%q}`, tc.defaultVendor, piFixtureModel)
				piConnectionCall(t, server, http.MethodPost, "/api/v1/providers/pi/connection", body, "connect", 200, nil)
			}
			requested := sendPiConnectionMessage(t, server, channelURL, fmt.Sprintf(`{"content":%q}`, piFixtureWorkRequest), "start-work")
			routed := waitPiConnectionRoute(t, server, channelURL, requested.ID)
			if routed.Route.Status != domain.MessageRouteClarification || routed.Scope != (domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}) {
				t.Fatalf("the routed work request did not reach its channel decision: scope=%+v route=%+v", routed.Scope, *routed.Route)
			}
			var decisions domain.Page[domain.Decision]
			call("GET", "/api/v1/me/pending-decisions?project_id="+string(project.ID)+"&channel_id="+string(channel.ID), "", "", 200, &decisions)
			if len(decisions.Items) != 1 {
				t.Fatalf("the request must create one durable decision: %+v", decisions)
			}
			decision := decisions.Items[0]
			if decision.SourceMessageID != requested.ID || decision.Kind != domain.AuthorizationDecision ||
				decision.Question.Action != domain.AuthorizeWork || decision.Question.RequestedTask == nil ||
				decision.Question.RequestedTask.Acceptance != piFixtureWorkAcceptance {
				t.Fatalf("the authorization decision did not bind the request and its acceptance text: %+v", decision)
			}
			choice := slices.IndexFunc(decision.Question.Options, func(option domain.DecisionOption) bool {
				return option.Effect == "authorize" && option.GrantID == ""
			})
			if choice == -1 {
				t.Fatalf("the work request did not offer one-time text authority: %+v", decision)
			}
			var tasks domain.Page[domain.Task]
			call("GET", channelURL+"/tasks", "", "", 200, &tasks)
			if len(tasks.Items) != 0 {
				t.Fatalf("the model suggestion created a task before the user's answer: %+v", tasks)
			}
			call("POST", "/api/v1/me/decisions/"+string(decision.ID)+"/answer",
				fmt.Sprintf(`{"version":%d,"option_index":%d,"member_id":%q}`, decision.Version, choice, owner.ID), "authorize-work", 200, nil)
			call("GET", channelURL+"/tasks", "", "", 200, &tasks)
			if len(tasks.Items) != 1 || tasks.Items[0].AssigneeMemberID != owner.ID ||
				tasks.Items[0].Acceptance != piFixtureWorkAcceptance || tasks.Items[0].WorkspaceWrite {
				t.Fatalf("the human decision did not authorize exactly the owner's text task: %+v", tasks)
			}
			task := tasks.Items[0]
			ownerRun := waitPiConnectionRunMatch(t, server, func(run domain.AgentRun) bool {
				return run.MemberID == owner.ID && run.Attempt != nil && run.Attempt.TaskID == task.ID
			})
			if ownerRun.State != domain.RunSucceeded || ownerRun.AcceptedAt == nil {
				t.Fatalf("the owner's ordinary Pi run failed: %+v", ownerRun)
			}
			taskURL := channelURL + "/tasks/" + string(task.ID)
			var artifact domain.ArtifactVersion
			call("POST", channelURL+"/artifacts",
				fmt.Sprintf(`{"name":"固定样本","content":"固定样本正文","task_id":%q}`, task.ID), "publish", 201, &artifact)
			var other domain.ArtifactVersion
			call("POST", channelURL+"/artifacts",
				fmt.Sprintf(`{"name":"未提交样本","content":"未提交样本正文","task_id":%q}`, task.ID), "publish-other", 201, &other)
			var sub domain.Submission
			call("POST", taskURL+"/submissions", fmt.Sprintf(`{"attempt_id":%q,"summary":"样本已交付","artifacts":[{"artifact_id":%q,"version_id":%q}]}`,
				ownerRun.Attempt.ID, artifact.ArtifactID, artifact.ID), "submit", 201, &sub)

			if tc.name == "request_slow_bare_account" {
				testPiVerifierRequestSlowBareAccount(t, fixture, server, taskURL, sub.ID, member)
				return
			}

			if tc.name == "candidate_slow_account" {
				testPiVerifierCandidateSlowAccount(t, fixture, server, taskURL, sub.ID, member)
				return
			}

			if tc.name == "candidate_default_aliases" {
				testPiVerifierCandidateDefaultAliases(t, fixture, server, taskURL, sub.ID, member)
				return
			}

			if tc.name == "candidate_budget" {
				testPiVerifierCandidateBudget(t, fixture, server, channelURL, taskURL, sub.ID, member)
				return
			}

			if tc.name == "candidate_pages" {
				testPiVerifierCandidatePages(t, server, channelURL, taskURL, sub.ID, member)
				return
			}

			defaultMember := member("默认成员", "")
			defaultModelMember := member("默认裸型号成员", piFixtureModel)
			model := tc.verifierModel.Provider + "/" + tc.verifierModel.Model
			if tc.name == "ready_default_bare_slash" || tc.name == "ready_default_bare" {
				model = tc.verifierModel.Model
			}
			verifier := member("独立验证者", model)
			twin := member("同型号的备选验证者", model)
			missing := member("没有凭据的验证者", "offline-missing/another-model")
			mismatched := member("凭据厂商不符的验证者", "offline-mismatched/another-model")
			var wrongModel, unknownBare domain.Member
			if tc.account == domain.AccountLoggedIn {
				wrongModel = member("实际型号不符的验证者", piFixtureVendor+"/family/unmatched")
				unknownBare = member("未知裸型号", "missing-model")
			}
			candidatePath := taskURL + "/verification-candidates?submission_id=" + string(sub.ID)
			candidates := func() *httptest.ResponseRecorder {
				t.Helper()
				return callHTTP(t, server, http.MethodGet, candidatePath, "", nil)
			}
			assertCandidates := func(w *httptest.ResponseRecorder, want ...domain.ID) {
				t.Helper()
				var got []domain.ID
				for {
					var page domain.Page[domain.Member]
					if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 {
						t.Fatalf("candidate list returned %d %s", w.Code, w.Body)
					}
					for _, record := range page.Items {
						got = append(got, record.ID)
					}
					if page.NextCursor == "" {
						break
					}
					w = callHTTP(t, server, http.MethodGet, candidatePath+"&before="+page.NextCursor, "", nil)
				}
				slices.Sort(got)
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("candidate members = %v, want %v", got, want)
				}
			}
			request := func(id domain.ID, key string, status int, out any) {
				t.Helper()
				body := fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, sub.ID, id)
				call("POST", taskURL+"/verification-requests", body, key, status, out)
			}
			auth := func(text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(fixture.host, "auth.json"), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before := piConnectionStatus(t, server, fixture.executable, tc.account)
			want := []domain.ID{verifier.ID, twin.ID}
			if tc.account == domain.AccountLoggedIn {
				want = append(want, defaultMember.ID, defaultModelMember.ID)
			}
			assertCandidates(candidates(), want...)
			if tc.name == "unknown_default" {
				afterExit := piVerifierAccountCheckWhileMemberLeaves(t, fixture, server, channelURL, twin.ID, tc.verifierModel, candidates)
				assertCandidates(afterExit, verifier.ID)
				departing := member("请求期间退出的验证者", model)
				refused := piVerifierAccountCheckWhileMemberLeaves(t, fixture, server, channelURL, departing.ID, tc.verifierModel, func() *httptest.ResponseRecorder {
					body := fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, sub.ID, departing.ID)
					return callHTTP(t, server, "POST", taskURL+"/verification-requests", body, http.Header{"Idempotency-Key": {"verifier-leaves"}})
				})
				if refused.Code != 403 {
					t.Fatalf("verification scheduled after member exited: %d %s", refused.Code, refused.Body)
				}
			}
			request(owner.ID, "reject-owner", 403, nil)
			request(missing.ID, "reject-missing-credentials", 403, nil)
			request(mismatched.ID, "reject-other-vendor-credentials", 403, nil)
			if tc.account == domain.AccountLoggedIn {
				request(wrongModel.ID, "reject-model-mismatch", 403, nil)
				request(unknownBare.ID, "reject-unknown-bare", 403, nil)
			}
			auth(`{}`)
			if tc.name == "revoked_default" {
				assertCandidates(candidates())
			}
			request(verifier.ID, "verify", 403, nil)
			auth(piFixtureAuth)
			var pending domain.Verification
			request(verifier.ID, "verify", 201, &pending)
			if pending.Outcome != domain.VerificationPending || pending.VerifierID != verifier.ID || pending.SubmissionID != sub.ID {
				t.Fatalf("verification request = %+v", pending)
			}
			prompt, headers, release := waitPiVerifierPrompt(t, fixture)
			if !strings.Contains(prompt, "你负责独立验证此提交") || !strings.Contains(prompt, string(sub.ID)) ||
				!strings.Contains(prompt, string(artifact.ID)) || strings.Contains(prompt, string(other.ID)) {
				t.Fatalf("unbound verification prompt: %s", prompt)
			}
			listRequest := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
			w := callHTTP(t, server, "POST", domain.MemberMCPPath, listRequest, headers)
			if w.Code != 401 {
				t.Fatalf("verifier session accessed member tools: %d", w.Code)
			}
			w = callHTTP(t, server, "POST", domain.VerifierMCPPath, listRequest, headers)
			var list struct {
				Result struct {
					Tools []struct{ Name string }
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != 200 || len(list.Result.Tools) != 2 ||
				list.Result.Tools[0].Name != "read_artifact" || list.Result.Tools[1].Name != "record_verification" {
				t.Fatalf("verifier tool catalog = %d %s", w.Code, w.Body)
			}
			tool := func(name, args, want string) {
				t.Helper()
				body := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
				w := callHTTP(t, server, "POST", domain.VerifierMCPPath, body, headers)
				if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
					t.Fatalf("verifier tool %s returned %d %s", name, w.Code, w.Body)
				}
			}
			ref := func(v domain.ArtifactVersion) string {
				return fmt.Sprintf(`{"artifact_id":%q,"version_id":%q}`, v.ArtifactID, v.ID)
			}
			tool("read_artifact", ref(artifact), "固定样本正文")
			tool("read_artifact", ref(other), `"isError":true`)
			tool("record_verification", `{"idempotency_key":"verdict","outcome":"passed","evidence":"核对了固定样本正文"}`, `"isError":false`)

			var queued, replay domain.Verification
			request(verifier.ID, "next-verification", 201, &queued)
			auth(`{}`)
			request(verifier.ID, "next-verification", 201, &replay)
			if replay.ID != queued.ID {
				t.Fatalf("verification replay = %s, want %s", replay.ID, queued.ID)
			}
			release()
			deadline := time.Now().Add(8 * time.Second)
			for {
				var checks domain.Page[domain.Verification]
				call("GET", taskURL+"/verifications", "", "", 200, &checks)
				i := slices.IndexFunc(checks.Items, func(check domain.Verification) bool { return check.ID == queued.ID })
				if i >= 0 && checks.Items[i].ExecutionState == domain.RunNotStarted {
					passed := slices.ContainsFunc(checks.Items, func(check domain.Verification) bool {
						return check.RequestID == pending.ID && check.Outcome == domain.VerificationPassed &&
							check.VerifierID == verifier.ID && check.Evidence == "核对了固定样本正文"
					})
					if len(checks.Items) != 3 || checks.Items[i].VerdictID != "" || !passed {
						t.Fatalf("credential loss changed verification verdicts: %+v", checks.Items)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("queued verifier's lost credentials did not block launch: %+v", checks.Items)
				}
				time.Sleep(20 * time.Millisecond)
			}
			success := waitPiConnectionRunMatch(t, server, func(run domain.AgentRun) bool {
				return run.MemberID == verifier.ID && run.State == domain.RunSucceeded
			})
			refused := waitPiConnectionRunMatch(t, server, func(run domain.AgentRun) bool {
				return run.MemberID == verifier.ID && run.ID != success.ID
			})
			if success.Receipt == nil || success.Receipt.Provider == nil || success.Receipt.Provider.PiModel != tc.verifierModel ||
				success.Receipt.Provider.Selection != before.Selection() || success.Attempt == nil || success.Attempt.ID == ownerRun.Attempt.ID ||
				refused.State != domain.RunNotStarted || refused.Process.PID != 0 || refused.AcceptedAt != nil || refused.Receipt == nil || refused.Receipt.Provider != nil {
				t.Fatalf("verifier receipts after credential loss: success %+v, refusal %+v", success, refused)
			}
			after := piConnectionStatus(t, server, fixture.executable, tc.account)
			if after.PiResolvedModel != before.PiResolvedModel || after.PiAccountProvider != before.PiAccountProvider ||
				after.Connectivity != before.Connectivity {
				t.Fatalf("verifier model changed default account evidence: before %+v, after %+v", before, after)
			}

			auth(piFixtureAuth)
			closeServer()
			fixture.mcpURL = ""
			server, _, _ = fixture.open(t, tc.registry)
			assertCandidates(candidates())
			request(verifier.ID, "without-mcp-context", 403, nil)
		})
	}
}

func waitPiVerifierPrompt(t *testing.T, fixture piConnectionFixture) (string, http.Header, func()) {
	t.Helper()
	pattern := filepath.Join(fixture.root, "data", "providers", "pi-sessions", "*", "fixture-verification.json")
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 1 {
			var proof struct{ Prompt, Binding string }
			if data, err := os.ReadFile(files[0]); err == nil && json.Unmarshal(data, &proof) == nil {
				token, err := os.ReadFile(proof.Binding)
				if err != nil || len(token) != 64 {
					t.Fatal("fixture did not receive the single-use verifier binding")
				}
				headers := http.Header{"Accept": {"application/json, text/event-stream"}, "Authorization": {"Bearer " + string(token)},
					"Mcp-Protocol-Version": {domain.MemberMCPVersion}}
				return proof.Prompt, headers, func() {
					t.Helper()
					if err := os.WriteFile(files[0]+".release", nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the offline Pi process did not receive a verifier prompt")
	return "", nil, nil
}

func piVerifierAccountCheckWhileMemberLeaves(t *testing.T, fixture piConnectionFixture, server *http.Server, channel string,
	member domain.ID, model domain.PiModel, request func() *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK", model.Provider+"/"+model.Model)
	defer t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK", "")
	requested := make(chan *httptest.ResponseRecorder, 1)
	go func() { requested <- request() }()
	exited := make(chan *httptest.ResponseRecorder, 1)
	fixture.observeAccountCheck(t, model, false, func() {
		go func() {
			exited <- callHTTP(t, server, "DELETE", channel+"/members/"+string(member), "", http.Header{"Idempotency-Key": {"leave"}})
		}()
		select {
		case w := <-exited:
			if w.Code != 200 {
				t.Errorf("member failed to leave during verifier account check: %d %s", w.Code, w.Body)
			}
		case <-time.After(3 * time.Second):
			t.Error("member exit was blocked by the verifier account check")
		}
	})
	select {
	case w := <-requested:
		return w
	case <-time.After(3 * time.Second):
		t.Fatal("verification request did not return after releasing the single account check")
		return nil
	}
}

func testPiVerifierCandidateSlowAccount(t *testing.T, fixture piConnectionFixture, server *http.Server, taskURL string, submission domain.ID,
	member func(string, string) domain.Member) {
	t.Helper()
	fast := member("默认型号", "")
	slow := member("核验较慢的其他厂商", piFixtureOtherVendor+"/another-model")
	late := member("接近请求期限的成员", piFixtureOtherModel)
	member("账户不可用的成员", "offline-missing/another-model")
	setReadyTimes := func(started time.Time) {
		data, err := json.Marshal(map[string]time.Time{
			slow.Model: started.Add(8500 * time.Millisecond),
			piFixtureVendor + "/" + piFixtureOtherModel: started.Add(9250 * time.Millisecond),
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("PI_CONNECTION_FIXTURE_ACCOUNT_CHECK_READY_AT", string(data))
	}

	var direct domain.Verification
	body := fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, submission, late.ID)
	started := time.Now()
	setReadyTimes(started)
	piConnectionCall(t, server, http.MethodPost, taskURL+"/verification-requests", body, "slow-verification", http.StatusCreated, &direct)
	if direct.VerifierID != late.ID || direct.Outcome != domain.VerificationPending {
		t.Fatalf("direct verification = %+v, want the late member's pending request", direct)
	}
	t.Logf("direct verification request accepted the late account in %s", time.Since(started))

	started = time.Now()
	setReadyTimes(started)
	var page struct {
		domain.Page[domain.Member]
		ChecksIncomplete bool            `json:"checks_incomplete"`
		PendingItems     []domain.Member `json:"pending_items"`
	}
	pageURL := taskURL + "/verification-candidates?submission_id=" + string(submission)
	piConnectionCall(t, server, http.MethodGet, pageURL, "", "", http.StatusOK, &page)
	contains := func(id domain.ID) bool {
		return slices.ContainsFunc(page.Items, func(candidate domain.Member) bool { return candidate.ID == id })
	}
	if len(page.Items) != 2 || !contains(fast.ID) || !contains(slow.ID) || !page.ChecksIncomplete || page.NextCursor != "" {
		t.Fatalf("candidate page after %s returned %d members (fast %t, slow %t, late %t), incomplete %t, cursor %q",
			time.Since(started), len(page.Items), contains(fast.ID), contains(slow.ID), contains(late.ID), page.ChecksIncomplete, page.NextCursor)
	}
	if len(page.PendingItems) != 1 || page.PendingItems[0].ID != late.ID {
		t.Fatalf("pending candidates = %+v, want just the late member %s", page.PendingItems, late.ID)
	}
	t.Logf("partial candidate page contained both confirmed accounts and the pending account in %s", time.Since(started))

	if err := os.WriteFile(filepath.Join(fixture.host, "auth.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	w := callHTTP(t, server, http.MethodGet, pageURL, "", nil)
	var revoked domain.Page[domain.Member]
	if err := json.Unmarshal(w.Body.Bytes(), &revoked); err != nil || w.Code != http.StatusOK || len(revoked.Items) != 0 ||
		strings.Contains(w.Body.String(), `"pending_items"`) || strings.Contains(w.Body.String(), `"checks_incomplete"`) {
		t.Fatalf("candidate page after revocation returned %d %s", w.Code, w.Body)
	}
	piConnectionCall(t, server, http.MethodPost, taskURL+"/verification-requests", body, "revoked-verification", http.StatusForbidden, nil)
}

func testPiVerifierRequestSlowBareAccount(t *testing.T, fixture piConnectionFixture, server *http.Server, taskURL string, submission domain.ID,
	member func(string, string) domain.Member) {
	t.Helper()
	fast := member("默认型号", "")
	slow := member("核验较慢的裸型号", piFixtureBareModel)
	bad := member("未知裸型号", "missing-model")
	live := httptest.NewUnstartedServer(server.Handler)
	live.Config = server
	live.Start()
	t.Cleanup(live.Close)
	client := live.Client()
	client.Timeout = 36 * time.Second
	if server.WriteTimeout != 15*time.Second {
		t.Fatalf("default response write timeout = %s, want 15s", server.WriteTimeout)
	}

	request := func(ctx context.Context, method, path, body, key string) *http.Request {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, live.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = server.Addr
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", key)
		}
		return req
	}
	verification := func(ctx context.Context, member domain.ID, key string) *http.Request {
		body := fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, submission, member)
		return request(ctx, http.MethodPost, taskURL+"/verification-requests", body, key)
	}
	call := func(req *http.Request, want int, out any) {
		t.Helper()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", req.Method, req.URL.Path, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s returned %d %s, want %d: %v", req.Method, req.URL.Path, resp.StatusCode, body, want, err)
		}
		if out != nil {
			if err := json.Unmarshal(body, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	call(verification(t.Context(), bad.ID, "unknown-bare-account"), http.StatusForbidden, nil)

	ref := domain.PiModel{Provider: piFixtureVendor, Model: piFixtureBareModel}
	t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK", ref.Provider+"/"+ref.Model)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelled := make(chan error, 1)
	post := verification(ctx, slow.ID, "cancel-slow-bare-account")
	go func() {
		resp, err := client.Do(post)
		if resp != nil {
			resp.Body.Close()
		}
		cancelled <- err
	}()
	checkFile := fixture.waitAccountCheck(t, ref)
	cancel()
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request = %v", err)
	}
	until := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(checkFile); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil || time.Now().After(until) {
			t.Fatalf("account check survived HTTP client cancellation: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	var checks domain.Page[domain.Verification]
	call(request(t.Context(), http.MethodGet, taskURL+"/verifications", "", ""), http.StatusOK, &checks)
	if len(checks.Items) != 0 {
		t.Fatal("the cancelled request queued a verification")
	}
	t.Log("client cancellation stopped the running account subprocess without queuing verification")
	t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK", "")

	t.Setenv("PI_CONNECTION_FIXTURE_SLOW_BARE_CHECK", slow.Model)
	var candidates domain.VerificationCandidatePage
	started := time.Now()
	path := taskURL + "/verification-candidates?submission_id=" + string(submission)
	call(request(t.Context(), http.MethodGet, path, "", ""), http.StatusOK, &candidates)
	if elapsed := time.Since(started); elapsed >= 10*time.Second || len(candidates.Items) != 1 || candidates.Items[0].ID != fast.ID ||
		!candidates.ChecksIncomplete || len(candidates.PendingItems) != 1 || candidates.PendingItems[0].ID != slow.ID {
		t.Fatalf("candidate GET in %s returned %+v", elapsed, candidates)
	}
	t.Logf("GET listed the bare model as pending in %s", time.Since(started))

	var admitted domain.Verification
	started = time.Now()
	call(verification(t.Context(), candidates.PendingItems[0].ID, "verify-slow-bare-account"), http.StatusCreated, &admitted)
	if elapsed := time.Since(started); elapsed < piFixtureSlowModelResolution+piFixtureSlowAccountCheck || admitted.VerifierID != slow.ID ||
		admitted.Outcome != domain.VerificationPending {
		t.Fatalf("verification response in %s returned %+v", elapsed, admitted)
	}
	t.Logf("POST completed model resolution and fresh account validation in %s", time.Since(started))

	t.Setenv("PI_CONNECTION_FIXTURE_SLOW_BARE_CHECK", "")
	if err := os.WriteFile(filepath.Join(fixture.host, "auth.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	call(verification(t.Context(), slow.ID, "revoked-slow-bare-account"), http.StatusForbidden, nil)
}

func testPiVerifierCandidateDefaultAliases(t *testing.T, fixture piConnectionFixture, server *http.Server, taskURL string,
	submission domain.ID, member func(string, string) domain.Member) {
	t.Helper()
	const defaultRef = piFixtureVendor + "/" + piFixtureModel
	const sameVendorRef = piFixtureVendor + "/" + piFixtureOtherModel
	const otherVendorRef = piFixtureOtherVendor + "/another-model"
	members := []domain.ID{
		member("默认型号", "").ID,
		member("默认型号短名", piFixtureModel).ID,
		member("默认型号全名", defaultRef).ID,
	}
	t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK_PREFIX", "offline-")
	path := taskURL + "/verification-candidates?submission_id=" + string(submission)
	pattern := filepath.Join(fixture.tmp, "agent-workspace-probe-*", "fixture-account-check")
	check := func(wantProbes ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), piFixtureCandidateRequestTimeout)
		defer cancel()
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://"+server.Addr+path, nil)
			w := httptest.NewRecorder()
			server.Handler.ServeHTTP(w, req)
			result <- w
		}()
		seen := make(map[string]bool)
		var probes []string
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case w := <-result:
				var page domain.VerificationCandidatePage
				if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
					t.Fatalf("candidate list returned %d %s", w.Code, w.Body)
				}
				slices.Sort(probes)
				slices.Sort(wantProbes)
				if !slices.Equal(probes, wantProbes) {
					t.Fatalf("candidate account checks = %v, want %v", probes, wantProbes)
				}
				var got []domain.ID
				for _, record := range page.Items {
					got = append(got, record.ID)
				}
				slices.Sort(got)
				slices.Sort(members)
				if page.ChecksIncomplete || page.NextCursor != "" || !slices.Equal(got, members) {
					t.Fatalf("candidate page returned %v with continuation %t and incomplete checks %t, want %v on one page", got, page.NextCursor != "", page.ChecksIncomplete, members)
				}
				t.Logf("candidate account checks = %v, confirmed %d candidates on one page", probes, len(got))
				return
			case <-tick.C:
				files, err := filepath.Glob(pattern)
				if err != nil {
					t.Fatal(err)
				}
				for _, file := range files {
					if seen[file] {
						continue
					}
					if data, err := os.ReadFile(file); err == nil && len(data) != 0 {
						seen[file] = true
						probes = append(probes, string(data))
						if err := os.WriteFile(file+".release", nil, 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
			case <-ctx.Done():
				t.Fatal("candidate request did not return")
			}
		}
	}
	check(defaultRef)
	members = append(members, member("同厂商的其他型号", piFixtureOtherModel).ID, member("其他厂商", otherVendorRef).ID)
	check(defaultRef, sameVendorRef, otherVendorRef)
}

func testPiVerifierCandidateBudget(t *testing.T, fixture piConnectionFixture, server *http.Server, channelURL, taskURL string,
	submission domain.ID, member func(string, string) domain.Member) {
	t.Helper()
	const prefix = piFixtureVendor + "/budget-"
	const readyRef = prefix + "ready"
	defaultMember := member("默认型号", "")
	slots := make([]domain.Member, 8)
	for i := range slots {
		slots[i] = member(fmt.Sprintf("验证账户-%d", i), "")
	}
	slices.SortFunc(slots, func(a, b domain.Member) int { return strings.Compare(string(b.ID), string(a.ID)) })
	for i, slot := range slots {
		ref := prefix + "slow"
		if i == 1 || i == 2 {
			ref = readyRef
		}
		path := channelURL + "/members/" + string(slot.ID)
		body := fmt.Sprintf(`{"name":%q,"provider_id":"pi","model":%q}`, slot.Name, ref)
		piConnectionCall(t, server, http.MethodPatch, path, body, fmt.Sprintf("configure-%d", i), 200, nil)
	}

	t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK_PREFIX", prefix)
	const deadline = 6 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	defer cancel()
	path := taskURL + "/verification-candidates?submission_id=" + string(submission)
	result := make(chan *httptest.ResponseRecorder, 1)
	started := time.Now()
	go func() {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://"+server.Addr+path, nil)
		w := httptest.NewRecorder()
		server.Handler.ServeHTTP(w, r)
		result <- w
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(deadline + time.Second)
	defer timeout.Stop()
	pattern := filepath.Join(fixture.tmp, "agent-workspace-probe-*", "fixture-account-check")
	peak := 0
	released := false
	for {
		select {
		case w := <-result:
			t.Logf("candidate request returned %d in %s on its %s request deadline; peak %d simultaneous offline checks", w.Code, time.Since(started), deadline, peak)
			if w.Code != http.StatusOK || ctx.Err() != nil {
				t.Fatalf("a blocked account discarded the candidate page: %d %s", w.Code, w.Body)
			}
			var page domain.Page[domain.Member]
			if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
			var got []domain.ID
			for _, candidate := range page.Items {
				got = append(got, candidate.ID)
			}
			want := []domain.ID{defaultMember.ID, slots[1].ID, slots[2].ID}
			slices.Sort(got)
			slices.Sort(want)
			if !released || !slices.Equal(got, want) {
				t.Fatalf("candidate page lost verified accounts or included pending accounts: got %v, want %v", got, want)
			}
			if peak < 2 || peak > 4 {
				t.Fatalf("want two to four simultaneous offline account checks, observed %d", peak)
			}
			return
		case <-tick.C:
			files, err := filepath.Glob(pattern)
			if err != nil {
				t.Fatal(err)
			}
			peak = max(peak, len(files))
			var ready []string
			for _, file := range files {
				if data, err := os.ReadFile(file); err == nil && string(data) == readyRef {
					ready = append(ready, file)
				}
			}
			if len(ready) > 1 {
				t.Fatal("members with the same account triggered simultaneous duplicate checks")
			}
			if !released && len(ready) == 1 && len(files) >= 2 {
				if err := os.WriteFile(ready[0]+".release", nil, 0600); err != nil {
					t.Fatal(err)
				}
				released = true
			}
		case <-timeout.C:
			t.Fatal("candidate request could not complete after cancellation")
		}
	}
}

func testPiVerifierCandidatePages(t *testing.T, server *http.Server, channelURL, taskURL string,
	submission domain.ID, member func(string, string) domain.Member) {
	t.Helper()
	const prefix = piFixtureVendor + "/budget-"
	slots := make([]domain.Member, 9)
	for i := range slots {
		slots[i] = member(fmt.Sprintf("验证账户-%d", i), "")
	}
	slices.SortFunc(slots, func(a, b domain.Member) int { return strings.Compare(string(b.ID), string(a.ID)) })
	healthy := slots[len(slots)-1].ID
	for i, slot := range slots {
		ref := fmt.Sprintf("%sslow-%d", prefix, i)
		if slot.ID == healthy {
			ref = piFixtureOtherVendor + "/another-model"
		}
		path := channelURL + "/members/" + string(slot.ID)
		body := fmt.Sprintf(`{"name":%q,"model":%q,"provider_id":"pi"}`, slot.Name, ref)
		piConnectionCall(t, server, http.MethodPatch, path, body, fmt.Sprintf("configure-%d", i), 200, nil)
	}

	t.Setenv("PI_CONNECTION_FIXTURE_HOLD_ACCOUNT_CHECK_PREFIX", prefix)
	path := taskURL + "/verification-candidates?submission_id=" + string(submission)
	before := ""
	for i := range slots {
		ctx, cancel := context.WithTimeout(t.Context(), piFixtureCandidateRequestTimeout)
		pagePath := path
		if before != "" {
			pagePath += "&before=" + before
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://"+server.Addr+pagePath, nil)
		w := httptest.NewRecorder()
		server.Handler.ServeHTTP(w, req)
		canceled := ctx.Err()
		cancel()
		if w.Code != http.StatusOK || canceled != nil {
			t.Fatalf("a blocked account discarded candidate page %d: %d %s", i+1, w.Code, w.Body)
		}
		var page struct {
			domain.Page[domain.Member]
			ChecksIncomplete bool `json:"checks_incomplete"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if i == 0 && (!page.ChecksIncomplete || page.NextCursor == "") {
			t.Fatalf("the first page did not offer navigation or disclose unfinished account checks: %s", w.Body)
		}
		for _, candidate := range page.Items {
			if candidate.ID != healthy {
				t.Fatalf("unchecked account appeared as eligible: %s", candidate.ID)
			}
			t.Logf("healthy later account was available on page %d", i+1)
			return
		}
		if page.NextCursor == "" || page.NextCursor == before {
			t.Fatal("the cursor did not reach the healthy later account")
		}
		before = page.NextCursor
	}
	t.Fatal("the cursor did not terminate")
}
