package platform_test

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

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
		for _, unwanted := range []string{openedBody, unopenedBody, newerBody, string(unopened.ID), string(newer.ID)} {
			if strings.Contains(w.Body.String(), unwanted) {
				t.Fatalf("run detail exposes data outside the opened reference: %q", unwanted)
			}
		}
		return view.Reads
	}
	read := func(v domain.ArtifactVersion) string {
		return fmt.Sprintf(`{"artifact_id":%q,"version_id":%q}`, v.ArtifactID, v.ID)
	}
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
	toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification",
		`{"idempotency_key":"record","outcome":"passed","evidence":"已核对样本"}`))
	response[domain.Review](t, f.request("POST", f.path()+"/reviews",
		fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID), "accept", ""), http.StatusCreated)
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
	f.message(t, domain.MessageInput{ThreadID: identity.ThreadID, Content: "同话题的其他发言", Routing: domain.RoutePublic}, key("unrelated speech"))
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
