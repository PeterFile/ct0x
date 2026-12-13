package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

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
