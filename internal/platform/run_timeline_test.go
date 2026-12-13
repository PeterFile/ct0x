package platform_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestVerifierTimelineRecordsOnlyOpenedArtifactVersion(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	const openedBody = "已打开的样本文字不进运行日志"
	const unopenedBody = "另一份已钉选但未打开的样本文字"
	const newerBody = "未钉选的新版本样本文字"
	publish := func(body, mutation string, base domain.ArtifactVersion) domain.ArtifactVersion {
		t.Helper()
		in := fmt.Sprintf(`{"name":"核查样本","task_id":%q,"content":%q,"artifact_id":%q,"expected_version_id":%q}`,
			f.task.ID, body, base.ArtifactID, base.ID)
		return response[domain.ArtifactVersion](t, f.request("POST", channelAPI(f.scope)+"/artifacts", in, mutation, ""), http.StatusCreated)
	}
	opened := publish(openedBody, "opened", domain.ArtifactVersion{})
	unopened := publish(unopenedBody, "unopened", domain.ArtifactVersion{})
	ref := func(version domain.ArtifactVersion) domain.ArtifactRef {
		return domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	}
	sub := f.submitForVerification(t, owner, []domain.ArtifactRef{ref(opened), ref(unopened)})
	newer := publish(newerBody, "newer", opened)
	response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	verifier := f.next(t)
	if verifier.request.NetworkMode != domain.NetworkOffline {
		t.Fatalf("verification network mode = %q", verifier.request.NetworkMode)
	}
	release := verifier.release
	defer func() {
		if release != nil {
			close(release)
		}
	}()
	runPath := "/api/v1/me/agent-runs/" + string(verifier.request.SessionID)
	type receipt struct {
		domain.ArtifactRef
		ID        domain.ID `json:"id"`
		CreatedAt time.Time `json:"created_at"`
	}
	readRun := func(path string) []receipt {
		t.Helper()
		w := f.request("GET", path, "", "", "")
		view := response[struct {
			Reads []receipt `json:"artifact_reads"`
		}](t, w, http.StatusOK)
		for _, unwanted := range []string{openedBody, unopenedBody, newerBody, string(newer.ID)} {
			if strings.Contains(w.Body.String(), unwanted) {
				t.Fatalf("run detail exposes data outside the opened reference: %q", unwanted)
			}
		}
		return view.Reads
	}
	read := func(v domain.ArtifactVersion) string {
		return fmt.Sprintf(`{"artifact_id":%q,"version_id":%q}`, v.ArtifactID, v.ID)
	}
	pass := func() *httptest.ResponseRecorder {
		return f.tool(verifier, verifierMCP, "record_verification",
			`{"idempotency_key":"record","outcome":"passed","evidence":"已核对样本"}`)
	}
	requireRead := func() {
		t.Helper()
		problem := libraryToolPayload[domain.Problem](t, response[libraryRPCResult](t, pass(), http.StatusOK), true)
		if problem.Code != domain.PreconditionFailed {
			t.Fatalf("unread submitted versions returned %+v, want precondition_failed", problem)
		}
	}
	requireRead()
	denied := f.tool(verifier, verifierMCP, "read_artifact", read(newer))
	if denied.Code != http.StatusOK || !strings.Contains(denied.Body.String(), "forbidden") || strings.Contains(denied.Body.String(), newerBody) {
		t.Fatalf("unpinned version = %d %s", denied.Code, denied.Body.String())
	}
	if reads := readRun(runPath); len(reads) != 0 {
		t.Fatalf("pinned or denied artifacts already appear as opened: %+v", reads)
	}
	content := toolResponse[domain.ToolReadArtifactResult](t, f.tool(verifier, verifierMCP, "read_artifact", read(opened)))
	if content.ArtifactContent == nil || content.Content != openedBody || content.Version.ID != opened.ID {
		t.Fatalf("opened version = %+v", content)
	}
	reads := readRun(runPath)
	if len(reads) != 1 || reads[0].ArtifactRef != ref(opened) || reads[0].ID == "" || reads[0].CreatedAt.IsZero() {
		t.Fatalf("run detail after successful verifier read = %+v, want one receipt for %v", reads, ref(opened))
	}
	if ownerReads := readRun("/api/v1/me/agent-runs/" + string(owner.identity.TurnID)); len(ownerReads) != 0 {
		t.Fatalf("verifier reads attributed to owner = %+v", ownerReads)
	}
	requireRead()
	failed := failingMCPResponseWriter{flushErr: errors.New("connection reset")}
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_artifact","arguments":%s}}`, read(unopened))
	request := httptest.NewRequest(http.MethodPost, "http://"+f.server.Addr+verifierMCP, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Authorization", "Bearer "+verifier.request.MCPToken)
	f.server.Handler.ServeHTTP(&failed, request)
	if failed.status != http.StatusOK || !reflect.DeepEqual(readRun(runPath), reads) {
		t.Fatalf("failed response changed the read receipts for %s", unopened.ID)
	}
	requireRead()
	review := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
	response[any](t, f.request("POST", f.path()+"/reviews", review, "accept", ""), http.StatusConflict)
	content = toolResponse[domain.ToolReadArtifactResult](t, f.tool(verifier, verifierMCP, "read_artifact", read(unopened)))
	if content.ArtifactContent == nil || content.Content != unopenedBody || content.Version.ID != unopened.ID {
		t.Fatalf("second opened version = %+v", content)
	}
	reads = readRun(runPath)
	if len(reads) != 2 || reads[0].ArtifactRef != ref(unopened) || reads[1].ArtifactRef != ref(opened) {
		t.Fatalf("run detail after both verifier reads = %+v", reads)
	}
	recorded := toolResponse[domain.Verification](t, pass())
	if len(recorded.Artifacts) != 2 || !slices.Contains(recorded.Artifacts, ref(opened)) || !slices.Contains(recorded.Artifacts, ref(unopened)) {
		t.Fatalf("passing verification has unexpected artifact versions: %+v", recorded.Artifacts)
	}
	if replay := toolResponse[domain.Verification](t, pass()); replay.ID != recorded.ID {
		t.Fatalf("passing verification replay = %+v, want %s", replay, recorded.ID)
	}
	response[domain.Review](t, f.request("POST", f.path()+"/reviews", review, "accept", ""), http.StatusCreated)
	stale := f.tool(verifier, verifierMCP, "read_artifact", read(opened))
	if stale.Code != http.StatusOK || !strings.Contains(stale.Body.String(), "precondition_failed") || strings.Contains(stale.Body.String(), openedBody) {
		t.Fatalf("stale version = %d %s", stale.Code, stale.Body.String())
	}
	close(release)
	release = nil
	f.waitForSettled(t, verifier.request.SessionID)
	if refreshed := readRun(runPath); !reflect.DeepEqual(refreshed, reads) {
		t.Fatalf("refreshed detail receipts = %+v, want %+v", refreshed, reads)
	}
}

func TestVerifierPassUsesArtifactReadOrderAfterClockRollback(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	version := slicePublish(t, f.server.Handler, f.fixture, f.task, "已送达的钉选成果", domain.ArtifactVersion{})
	ref := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	sub := f.submitForVerification(t, owner, []domain.ArtifactRef{ref})
	response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	verifier := f.next(t)
	defer close(verifier.release)
	identity, err := f.s.AuthenticateVerifier(f.ctx, verifier.request.MCPToken)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	insertRead := func(id domain.ID, at time.Time) {
		t.Helper()
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.InsertAudit(domain.AuditEvent{ID: id, Scope: identity.Scope, ActorID: identity.MemberID,
				Type: "artifact_read", EntityType: "turn", EntityID: identity.TurnID, Payload: payload, CreatedAt: at})
		}); err != nil {
			t.Fatal(err)
		}
	}
	readAt := time.Now().UTC().Add(time.Hour)
	insertRead("read-before-clock-rollback", readAt)
	toolResponse[domain.ToolReadArtifactResult](t, f.tool(verifier, verifierMCP, "read_artifact", string(payload)))
	pass := func() domain.Verification {
		t.Helper()
		return toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification",
			`{"idempotency_key":"pass-after-clock-rollback","outcome":"passed","evidence":"已复核固定成果"}`))
	}
	verdict := pass()
	if !verdict.CreatedAt.Before(readAt) || !slices.Equal(verdict.Artifacts, []domain.ArtifactRef{ref}) {
		t.Fatalf("verdict %+v should cover %v and have an earlier wall time than %s", verdict, ref, readAt)
	}
	toolResponse[domain.ToolReadArtifactResult](t, f.tool(verifier, verifierMCP, "read_artifact", string(payload)))
	lateAt := verdict.CreatedAt.Add(-time.Minute)
	insertRead("read-after-clock-rollback", lateAt)
	if replay := pass(); !reflect.DeepEqual(replay, verdict) {
		t.Fatalf("verdict replay = %+v, want %+v", replay, verdict)
	}
	type timeline struct {
		domain.RunActivity
		ArtifactReads []struct {
			ID              domain.ID `json:"id"`
			CreatedAt       time.Time `json:"created_at"`
			SupportsVerdict bool      `json:"supports_verdict"`
			VerdictPosition string    `json:"verdict_position"`
		} `json:"artifact_reads"`
	}
	runPath := "/api/v1/me/agent-runs/" + string(identity.TurnID)
	readActivity := func(path string) timeline {
		t.Helper()
		return response[timeline](t, f.request("GET", path, "", "", ""), http.StatusOK)
	}
	detail := readActivity(runPath)
	if len(detail.ArtifactReads) != 4 || detail.ArtifactReads[0].ID != "read-after-clock-rollback" || !detail.ArtifactReads[0].CreatedAt.Equal(lateAt) ||
		detail.ArtifactReads[3].ID != "read-before-clock-rollback" || !detail.ArtifactReads[3].CreatedAt.Equal(readAt) {
		t.Fatalf("timeline lost a read receipt or changed its wall time: %+v", detail.ArtifactReads)
	}
	query := url.Values{"limit": {"1"}}
	positions := []string{"after", "after", "before", "before"}
	for i, read := range detail.ArtifactReads {
		if read.VerdictPosition != positions[i] || read.SupportsVerdict != (i == len(positions)-1) {
			t.Fatalf("read %d = %+v, want verdict position %q", i, read, positions[i])
		}
		page := readActivity(runPath + "/activity?" + query.Encode())
		if len(page.ArtifactReads) != 1 || page.ArtifactReads[0] != read || page.Verification == nil || page.Verification.ID != verdict.ID ||
			(page.NextCursor == "") != (i == len(positions)-1) {
			t.Fatalf("activity page %d = %+v, want read %+v and verdict %s", i, page, read, verdict.ID)
		}
		query.Set("before", page.NextCursor)
	}
	review := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
	response[domain.Review](t, f.request("POST", f.path()+"/reviews", review, "accept-after-clock-rollback", ""), http.StatusCreated)
}

func TestLegacyVerifierVerdictCannotUseLateReadsAfterClockRollback(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	version := slicePublish(t, f.server.Handler, f.fixture, f.task, "可复核的固定内容", domain.ArtifactVersion{})
	ref := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	sub := f.submitForVerification(t, owner, []domain.ArtifactRef{ref})
	pending := response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	legacy := f.next(t)
	legacyRelease := legacy.release
	defer func() {
		if legacyRelease != nil {
			close(legacyRelease)
		}
	}()
	identity, err := f.s.AuthenticateVerifier(f.ctx, legacy.request.MCPToken)
	if err != nil {
		t.Fatal(err)
	}
	old := pending
	old.ID, old.Outcome, old.Evidence = "legacy-verdict", domain.VerificationPassed, "旧通过说明"
	old.TurnID, old.AttemptID, old.CreatedAt = identity.TurnID, identity.AttemptID, time.Now().UTC().Add(time.Hour)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		request, err := tx.Verification(identity.Scope, pending.ID)
		if err != nil {
			return err
		}
		old.PolicyID = request.PolicyID
		return tx.InsertVerification(identity.Scope, old)
	}); err != nil {
		t.Fatal(err)
	}
	review := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
	accept := func(status int) domain.Review {
		t.Helper()
		return response[domain.Review](t, f.request("POST", f.path()+"/reviews", review, "accept", ""), status)
	}
	read := func(run taskRun) {
		t.Helper()
		result := toolResponse[domain.ToolReadArtifactResult](t, f.tool(run, verifierMCP, "read_artifact",
			fmt.Sprintf(`{"artifact_id":%q,"version_id":%q}`, ref.ArtifactID, ref.VersionID)))
		if result.ArtifactContent == nil || result.Version.ID != ref.VersionID {
			t.Fatalf("verifier did not read the pinned version: %+v", result)
		}
	}
	accept(http.StatusConflict)
	read(legacy)
	runPath := "/api/v1/me/agent-runs/" + string(identity.TurnID)
	activity := response[domain.AgentRun](t, f.request("GET", runPath, "", "", ""), http.StatusOK)
	if len(activity.ArtifactReads) != 1 || !activity.ArtifactReads[0].CreatedAt.Before(old.CreatedAt) {
		t.Fatalf("late read %+v should carry an earlier wall time than the old verdict at %s", activity.ArtifactReads, old.CreatedAt)
	}
	accept(http.StatusConflict)
	close(legacyRelease)
	legacyRelease = nil
	f.waitForSettled(t, identity.TurnID)

	redo := response[domain.Verification](t, f.request("POST", f.path()+"/verification-requests",
		fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, sub.ID, f.child.ID), "new-verification", ""), http.StatusCreated)
	current := f.next(t)
	defer close(current.release)
	pass := func() *httptest.ResponseRecorder {
		return f.tool(current, verifierMCP, "record_verification",
			`{"idempotency_key":"new-verdict","outcome":"passed","evidence":"已核对本轮固定版本"}`)
	}
	problem := libraryToolPayload[domain.Problem](t, response[libraryRPCResult](t, pass(), http.StatusOK), true)
	if problem.Code != domain.PreconditionFailed {
		t.Fatalf("prior-turn read counted as current evidence: %+v", problem)
	}
	read(current)
	verified := toolResponse[domain.Verification](t, pass())
	if verified.RequestID != redo.ID || verified.TurnID == old.TurnID {
		t.Fatalf("new verdict was not bound to a new verification turn: %+v", verified)
	}
	accepted := accept(http.StatusCreated)
	if replay := accept(http.StatusCreated); !reflect.DeepEqual(replay, accepted) {
		t.Fatalf("review replay = %+v, want %+v", replay, accepted)
	}
	if replay := toolResponse[domain.Verification](t, pass()); !reflect.DeepEqual(replay, verified) {
		t.Fatalf("verdict replay after acceptance = %+v, want %+v", replay, verified)
	}
	history := response[domain.Page[domain.Verification]](t, f.request("GET", f.path()+"/verifications", "", "", ""), http.StatusOK)
	for _, record := range history.Items {
		if record.ID == old.ID && record.Outcome == old.Outcome && record.Evidence == old.Evidence {
			return
		}
	}
	t.Fatal("legacy verdict was changed or removed from history")
}

func TestTextVerifierVerdictCanBeAcceptedWithoutArtifactReads(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	sub := f.submitForVerification(t, owner, []domain.ArtifactRef{})
	checkSubmission := func(review domain.ReviewOutcome, verification ...domain.VerificationOutcome) {
		t.Helper()
		run, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
		if err != nil || run.Submission == nil || run.Submission.SubmissionID != sub.ID || !slices.Equal(run.Submission.Verifications, verification) || run.Submission.Review != review {
			t.Fatalf("submission receipt: %+v err=%v", run.Submission, err)
		}
	}
	checkSubmission("")
	request := response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	checkSubmission("", domain.VerificationPending)
	verifier := f.next(t)
	defer close(verifier.release)
	verdict := toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification",
		`{"idempotency_key":"text-verdict","outcome":"passed","evidence":"已核对文字交付"}`))
	if verdict.RequestID != request.ID || len(verdict.Artifacts) != 0 {
		t.Fatalf("text verdict = %+v", verdict)
	}
	checkSubmission("", domain.VerificationPassed)
	review := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
	response[domain.Review](t, f.request("POST", f.path()+"/reviews", review, "accept-text-verdict", ""), http.StatusCreated)
	checkSubmission(domain.ReviewAccepted, domain.VerificationPassed)
}

func TestRunTimelinePagesMemberSpeechAfterTwoHundred(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	path := "/api/v1/me/agent-runs/" + string(identity.TurnID)
	send := func(n int) domain.Message {
		t.Helper()
		text := fmt.Sprintf("本轮记录 %03d", n)
		out, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{
			Name: domain.ToolSendMessage, PayloadSHA256: key(text).PayloadSHA256,
			Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: text}, Content: text},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out.(domain.MessageResult).Message
	}
	type view struct {
		Messages []domain.Message `json:"messages"`
		Next     string           `json:"activity_next_cursor"`
	}
	var messages []domain.Message
	for i := 1; i <= 200; i++ {
		messages = append(messages, send(i))
	}
	checkPage := func(page view, end, start int) {
		t.Helper()
		if len(page.Messages) != end-start+1 {
			t.Fatalf("message page has %d entries, want %d", len(page.Messages), end-start+1)
		}
		for i, message := range page.Messages {
			want := messages[end-i-1]
			if message.ID != want.ID || message.Scope != identity.Scope || message.Sequence != want.Sequence ||
				message.Content != want.Content || message.SenderID != identity.MemberID || message.SourceKind != domain.SourceMember {
				t.Fatalf("message %d = %+v, want %+v", i, message, want)
			}
		}
	}
	var complete view
	consoleREST(t, f, path, &complete)
	checkPage(complete, 200, 1)
	if complete.Next != "" {
		t.Fatalf("exactly 200 entries already have a continuation: %s", complete.Next)
	}
	messages = append(messages, send(201))
	f.message(t, domain.MessageInput{Content: "同话题的其他发言"}, key("unrelated speech"))
	var latest view
	consoleREST(t, f, path, &latest)
	checkPage(latest, 201, 2)
	if latest.Next == "" {
		t.Fatal("run detail omits the continuation for the 201st member message")
	}
	messages = append(messages, send(202))
	var earlier view
	consoleREST(t, f, path+"/activity?before="+url.QueryEscape(latest.Next), &earlier)
	checkPage(earlier, 1, 1)
	if earlier.Next != "" {
		t.Fatalf("oldest page has a continuation: %s", earlier.Next)
	}
}

func TestRunTimelinePagesWorkspaceReads(t *testing.T) {
	f, member, grant := readInvestigationFixture(t)
	api := libraryAPI(t, f)
	routed := routeFixtureAPI(f, api, fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceRead, grant))
	start := readInvestigationChat(t, routed, f.scope, "workspace-reads", domain.MessageInput{Content: "请只读调查工作区里的导出样本。"})
	if start.Task == nil || start.Task.WorkspaceWrite || start.Decision != nil {
		t.Fatal("the workspace investigation was not admitted")
	}
	task, err := f.s.Task(f.ctx, f.scope, start.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Assignment == nil || task.Assignment.MemberID != member.ID || task.Mandate == nil ||
		!slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) || grant.Scope != domain.ReadOnly {
		t.Fatalf("unexpected workspace read assignment %v or mandate %v", task.Assignment, task.Mandate)
	}
	run := startOfflineTask(t, f, start.Task.ID)
	runPath := "/api/v1/me/agent-runs/" + string(run.identity.TurnID)
	evidence := func(n int) domain.WorkspaceRead {
		body := fmt.Sprintf("目录样本正文 %03d", n)
		return domain.WorkspaceRead{Path: fmt.Sprintf("sample-%03d.txt", n), GrantID: grant.ID, ResourceKey: grant.ResourceKey,
			SHA256: key(body).PayloadSHA256, Size: int64(len(body))}
	}
	readFile := func(n int) {
		t.Helper()
		file := evidence(n)
		body := fmt.Sprintf("目录样本正文 %03d", n)
		if err := os.WriteFile(filepath.Join(grant.Root, file.Path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		result, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, run.request.MCPToken, domain.ToolReadWorkspaceFile,
			domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: file.Path})
		if err != nil || result.Path != file.Path || result.Text == nil || *result.Text != body {
			t.Fatalf("reading %s via MCP returned %+v, %v", file.Path, result, err)
		}
	}
	get := func(path string) domain.AgentRun {
		t.Helper()
		raw := libraryRequest(t, api, http.MethodGet, path, "", "", nil)
		result := libraryResponse[domain.AgentRun](t, raw, http.StatusOK)
		if strings.Contains(raw.Body.String(), "目录样本正文") || strings.Contains(raw.Body.String(), "different-scope-read") {
			t.Fatal("timeline contains file contents or a read from outside the run")
		}
		return result
	}
	checkReads := func(reads []domain.WorkspaceRead, first, last int) {
		t.Helper()
		if len(reads) != last-first+1 {
			t.Fatalf("workspace read page contains %d entries, want %d", len(reads), last-first+1)
		}
		ids := make(map[domain.ID]bool, len(reads))
		for i, read := range reads {
			if read.ID == "" || read.CreatedAt.IsZero() || ids[read.ID] {
				t.Fatalf("invalid or duplicate workspace read receipt: %+v", read)
			}
			ids[read.ID] = true
			want := evidence(last - i)
			want.ID, want.CreatedAt = read.ID, read.CreatedAt
			if read != want {
				t.Fatalf("workspace read = %+v, want %+v", read, want)
			}
		}
	}
	for n := 1; n <= 200; n++ {
		readFile(n)
	}
	exact := get(runPath)
	checkReads(exact.Reads, 1, 200)
	if exact.NextCursor != "" {
		t.Fatal("exactly 200 workspace reads have a continuation")
	}
	readFile(201)
	otherChannel := sliceChannel(t, f, false)
	otherProject := sliceChannel(t, f, true)
	payload, err := json.Marshal(domain.WorkspaceRead{Path: "different-scope-read"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, event := range []domain.AuditEvent{
			{ID: "wrong-actor", Scope: run.identity.Scope, ActorID: domain.LocalUser, EntityID: run.identity.TurnID},
			{ID: "wrong-channel", Scope: otherChannel.scope, ActorID: member.ID, EntityID: run.identity.TurnID},
			{ID: "wrong-project", Scope: otherProject.scope, ActorID: member.ID, EntityID: run.identity.TurnID},
			{ID: "wrong-run", Scope: run.identity.Scope, ActorID: member.ID, EntityID: "other-turn"},
		} {
			event.Type, event.EntityType, event.Payload, event.CreatedAt = "workspace_read", "turn", payload, time.Now().UTC()
			if err := tx.InsertAudit(event); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	latest := get(runPath)
	checkReads(latest.Reads, 2, 201)
	if latest.Scope != run.identity.Scope || latest.MemberID != member.ID || len(latest.Messages) != 0 || len(latest.ArtifactReads) != 0 {
		t.Fatal("workspace-only detail has the wrong scope, actor, or activity")
	}
	if latest.NextCursor == "" {
		t.Fatal("run detail omits the continuation after the 201st workspace read")
	}
	oldPath := runPath + "/activity?before=" + url.QueryEscape(latest.NextCursor)
	assertOld := func() {
		t.Helper()
		old := get(oldPath)
		checkReads(old.Reads, 1, 1)
		if old.Reads[0] != exact.Reads[199] || old.NextCursor != "" || len(old.Messages) != 0 || len(old.ArtifactReads) != 0 {
			t.Fatal("the original cursor did not return the original oldest workspace read")
		}
	}
	assertOld()

	message, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, domain.ToolSendMessageInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "run-progress"}, Content: "已核查工作区样本",
	})
	if err != nil {
		t.Fatal(err)
	}
	version := slicePublish(t, api.Handler, f, *start.Task, "供调查核对的成果", domain.ArtifactVersion{})
	ref := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	result, err := policyMCP[domain.ToolReadArtifactResult](t, api, run.request.MCPToken, domain.ToolReadArtifact, domain.ToolReadArtifactInput{ArtifactRef: ref})
	if err != nil || result.ArtifactContent == nil || result.Version.ID != ref.VersionID {
		t.Fatalf("artifact read via MCP returned %+v, %v", result, err)
	}
	readFile(202)
	assertOld()
	mixedPath := runPath + "/activity?limit=2"
	mixed := get(mixedPath)
	checkReads(mixed.Reads, 202, 202)
	if len(mixed.Messages) != 0 || len(mixed.ArtifactReads) != 1 || mixed.ArtifactReads[0].ArtifactRef != ref || mixed.NextCursor == "" {
		t.Fatalf("mixed latest page contains %+v, want one workspace read and one artifact read", mixed.RunActivity)
	}
	previous := get(mixedPath + "&before=" + url.QueryEscape(mixed.NextCursor))
	checkReads(previous.Reads, 201, 201)
	if len(previous.Messages) != 1 || previous.Messages[0].ID != message.Message.ID || len(previous.ArtifactReads) != 0 ||
		previous.Reads[0] != latest.Reads[0] || previous.NextCursor == "" {
		t.Fatalf("mixed earlier page contains %+v, want the prior workspace read and member message", previous.RunActivity)
	}
	t.Log("REST returned workspace reads 002 through 201 and read 001 through the continuation. The cursor stayed valid after more activity, and mixed pages followed audit order.")
}
