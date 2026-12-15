package platform_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMemberTimelineRecordsOnlyAuthorizedWorkspaceReads(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "读取成员", domain.Permanent)
	task, grant := f.authorizeWrite(t, owner, t.TempDir())
	other := f.member(t, "其他成员", domain.Permanent)
	private := writeGrant(t, f, other.ID, "private directory")
	unassigned := writeGrant(t, f, owner.ID, "outside mandate")
	foreign := sliceChannel(t, f, true)
	cross := writeGrant(t, foreign, foreign.member(t, "其他项目成员", domain.Permanent).ID, "other project")
	for _, g := range []domain.WorkspaceGrant{grant, private, unassigned, cross} {
		if err := os.WriteFile(filepath.Join(g.Root, "sample.txt"), []byte("限定内容 "+string(g.ID)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := startOfflineTask(t, f, task.ID)
	api := libraryAPI(t, f)
	read := func(id domain.ID) (domain.ToolReadWorkspaceFileResult, error) {
		return policyMCP[domain.ToolReadWorkspaceFileResult](t, api, run.request.MCPToken, domain.ToolReadWorkspaceFile,
			domain.ToolReadWorkspaceFileInput{ReadGrantID: id, Path: "sample.txt"})
	}
	history := func() []domain.WorkspaceRead {
		t.Helper()
		var detail domain.AgentRun
		body := sliceRequest(t, api.Handler, http.MethodGet, "/api/v1/me/agent-runs/"+string(run.identity.TurnID), nil, "", http.StatusOK, &detail)
		if detail.Scope != f.scope || detail.MemberID != owner.ID || strings.Contains(body, "限定内容") || len(detail.Operations) != 0 {
			t.Fatalf("运行记录的作用域、成员或文件内容不符")
		}
		return detail.Reads
	}
	deny := func(id domain.ID) {
		t.Helper()
		got, err := read(id)
		if !errors.Is(err, domain.Forbidden) || got.Text != nil || got.Base64 != nil {
			t.Fatalf("越权读取未被拒绝 %v", err)
		}
	}
	deny(private.ID)
	deny(unassigned.ID)
	deny(cross.ID)
	if len(history()) != 0 {
		t.Fatal("被拒绝的读取出现在成功记录中")
	}
	want := "限定内容 " + string(grant.ID)
	for range 2 {
		got, err := read(grant.ID)
		if err != nil || got.Text == nil || *got.Text != want {
			t.Fatalf("读取授权内容不符 %v", err)
		}
	}
	reads := history()
	if len(reads) != 2 || reads[0].ID == reads[1].ID || reads[0].CreatedAt.Before(reads[1].CreatedAt) {
		t.Fatalf("两次读取的顺序或标识错误 %+v", reads)
	}
	owner.Tools = []domain.ToolName{domain.ToolSendMessage}
	if _, err := f.s.SaveMember(f.ctx, f.scope, owner.ID, owner.MemberInput, key("remove read access")); err != nil {
		t.Fatal(err)
	}
	deny(grant.ID)
	if !reflect.DeepEqual(history(), reads) {
		t.Fatal("撤权更改了已保存的读取记录")
	}
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, receipt := range reads {
		if receipt.ID == "" || receipt.CreatedAt.IsZero() || receipt.Path != "sample.txt" || receipt.GrantID != grant.ID ||
			receipt.SHA256 != key(want).PayloadSHA256 || receipt.Size != int64(len(want)) {
			t.Fatal("读取记录与实际文件不符")
		}
		var raw string
		row := db.QueryRowContext(t.Context(), `SELECT payload_json FROM audit_events WHERE id=? AND entity_type='turn' AND entity_id=?
			AND event_type='workspace_read' AND project_id=? AND channel_id=? AND actor_id=?`, receipt.ID, run.identity.TurnID, f.scope.ProjectID, f.scope.ChannelID, owner.ID)
		if err := row.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var saved domain.WorkspaceRead
		if err := json.Unmarshal([]byte(raw), &saved); err != nil || strings.Contains(raw, "限定内容") || saved.SHA256 != receipt.SHA256 ||
			saved.Path != receipt.Path || saved.GrantID != receipt.GrantID || saved.Size != receipt.Size {
			t.Fatal("持久化审计记录缺少来源或泄漏正文")
		}
	}
}
