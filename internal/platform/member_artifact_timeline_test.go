package platform_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMemberTimelineRecordsAuthorizedArtifactReads(t *testing.T) {
	f := collaborationSetup(t, false)
	member := f.next(t)
	defer close(member.release)
	h := f.server.Handler
	scope := member.identity.Scope
	source := sliceChannel(t, f.fixture, true)
	upstream := sliceTask(t, h, source, "跨项目成果来源", nil)
	const localBody = "当前任务的成果初版正文"
	const sharedBody = "跨项目只授权的成果正文"
	const newerBody = "未授权的跨项目新版正文"
	local := slicePublish(t, h, f.fixture, f.task, localBody, domain.ArtifactVersion{})
	shared := slicePublish(t, h, source, upstream, sharedBody, domain.ArtifactVersion{})
	newer := slicePublish(t, h, source, upstream, newerBody, shared)
	localRef := domain.ArtifactRef{ArtifactID: local.ArtifactID, VersionID: local.ID}
	sharedRef := domain.ArtifactRef{ArtifactID: shared.ArtifactID, VersionID: shared.ID}
	newerRef := domain.ArtifactRef{ArtifactID: newer.ArtifactID, VersionID: newer.ID}

	read := func(ref domain.ArtifactRef, grant domain.ID) *httptest.ResponseRecorder {
		t.Helper()
		args, err := json.Marshal(domain.ToolReadArtifactInput{ArtifactRef: ref, ReadGrantID: grant})
		if err != nil {
			t.Fatal(err)
		}
		return f.tool(member, domain.MemberMCPPath, "read_artifact", string(args))
	}
	denied := func(action string, ref domain.ArtifactRef, grant domain.ID, code string) {
		t.Helper()
		result := read(ref, grant)
		body := result.Body.String()
		if result.Code != http.StatusOK || !strings.Contains(body, `"isError":true`) || !strings.Contains(body, code) ||
			strings.Contains(body, sharedBody) || strings.Contains(body, newerBody) {
			t.Fatalf("%s = %d %s, want MCP %s with no content", action, result.Code, body, code)
		}
	}
	runPath := "/api/v1/me/agent-runs/" + string(member.identity.TurnID)
	readTimeline := func() []domain.ArtifactRead {
		t.Helper()
		var run domain.AgentRun
		body := sliceRequest(t, h, "GET", runPath, nil, "", http.StatusOK, &run)
		if run.Scope != scope || run.MemberID != f.owner.ID || len(run.Operations) != 0 {
			t.Fatalf("run detail has the wrong scope, actor or workspace operations: %+v", run)
		}
		for _, unwanted := range []string{localBody, sharedBody, newerBody, string(newer.ID)} {
			if strings.Contains(body, unwanted) {
				t.Fatalf("run detail includes data outside the actual read references: %q", unwanted)
			}
		}
		return run.ArtifactReads
	}
	grantPath := channelAPI(f.scope) + "/artifact-read-grants"
	saveGrant := func(thread, recipient domain.ID, mutation string) domain.ArtifactReadGrant {
		t.Helper()
		in := domain.ArtifactReadGrantInput{ThreadID: thread, RecipientMemberID: recipient, ArtifactID: shared.ArtifactID, VersionID: shared.ID,
			SourceChannel: domain.SourceChannel{SourceProjectID: source.scope.ProjectID, SourceChannelID: source.scope.ChannelID}}
		var grant domain.ArtifactReadGrant
		sliceRequest(t, h, "POST", grantPath, in, mutation, http.StatusCreated, &grant)
		return grant
	}
	otherThread := f.message(t, domain.MessageInput{Content: "话题：其他样本核对", Routing: domain.RoutePublic}, key("other thread")).Message.ThreadID
	if otherThread == scope.ThreadID || otherThread == "" {
		t.Fatal("the wrong-scope grant requires another existing thread")
	}
	wrongThread := saveGrant(otherThread, f.owner.ID, "wrong thread")
	wrongMember := saveGrant(scope.ThreadID, f.child.ID, "wrong member")
	active := saveGrant(scope.ThreadID, f.owner.ID, "exact cross-project grant")
	denied("read without a cross-project grant", sharedRef, "", "not_found")
	denied("read using a grant for another thread", sharedRef, wrongThread.ID, "not_found")
	denied("read using a grant for another member", sharedRef, wrongMember.ID, "forbidden")
	denied("read of the newer version using the old pin", newerRef, active.ID, "not_found")
	if reads := readTimeline(); len(reads) != 0 {
		t.Fatalf("denied reads appear as successful: %+v", reads)
	}

	checkRead := func(ref domain.ArtifactRef, grant domain.ID, body string) {
		t.Helper()
		result := toolResponse[domain.ToolReadArtifactResult](t, read(ref, grant))
		if result.ArtifactContent == nil || result.Version.ArtifactID != ref.ArtifactID ||
			result.Version.ID != ref.VersionID || result.Content != body {
			t.Fatalf("read yielded the wrong fixed version: %+v", result)
		}
	}
	checkRead(localRef, "", localBody)
	checkRead(sharedRef, active.ID, sharedBody)
	reads := readTimeline()
	if len(reads) != 2 || reads[0].ArtifactRef != sharedRef || reads[1].ArtifactRef != localRef ||
		reads[0].ID == "" || reads[1].ID == "" || reads[0].ID == reads[1].ID ||
		reads[0].CreatedAt.IsZero() || reads[1].CreatedAt.IsZero() || reads[0].CreatedAt.Before(reads[1].CreatedAt) {
		t.Fatalf("run detail after two successful member reads = %+v, want cross-project then task receipt", reads)
	}
	sliceRequest(t, h, "DELETE", grantPath+"/"+string(active.ID), nil, "revoke read", http.StatusOK, nil)
	denied("read after revocation", sharedRef, active.ID, "not_found")
	if refreshed := readTimeline(); !reflect.DeepEqual(refreshed, reads) {
		t.Fatalf("run detail after revocation = %+v, want original receipts %+v", refreshed, reads)
	}

	project, err := f.s.Project(f.ctx, scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(project.RootPath, "workspace.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, receipt := range reads {
		var raw string
		row := db.QueryRowContext(f.ctx, `SELECT payload_json FROM audit_events WHERE id=? AND entity_type='turn' AND entity_id=?
			AND event_type='artifact_read' AND project_id=? AND channel_id=? AND actor_id=?`,
			receipt.ID, member.identity.TurnID, scope.ProjectID, scope.ChannelID, f.owner.ID)
		if err := row.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var payload map[string]domain.ID
		want := map[string]domain.ID{"artifact_id": receipt.ArtifactID, "version_id": receipt.VersionID}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil || !reflect.DeepEqual(payload, want) {
			t.Fatalf("persisted audit payload = %q, want only the exact artifact reference", raw)
		}
	}
}
