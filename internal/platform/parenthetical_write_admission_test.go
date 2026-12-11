package platform_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestParentheticalWorkspaceWriteAdmission(t *testing.T) {
	textOnly := fixtureRouteSpec{Intent: routeproposal.NewWork, Limit: routeproposal.ReadOnly}
	writeProject := fixtureRouteSpec{Intent: routeproposal.NewWork, Need: routeproposal.WorkspaceWrite, Target: routeproposal.CurrentProjectRoot}
	for _, tc := range []struct {
		name, content string
		proposal      fixtureRouteSpec
		wait          bool
	}{
		{"explicit hold", "请修改代码（先不要写入文件，等我确认后再写）", textOnly, true},
		{"inline ASCII hold", "请修改代码 (先不要写入文件) 恢复默认值。", textOnly, true},
		{"after neutral comma clause", "请修改代码（先给我看差异，不要写入文件）", textOnly, true},
		{"after neutral contrast clause", "请修改代码（先给我看差异但不要写入文件）", textOnly, true},
		{"between neutral clauses", "请修改代码 (先给我看差异; 不要写入文件; 逐项说明原因)。", textOnly, true},
		{"after neutral newline", "请修改代码（先给我看差异\n不要写入文件）", textOnly, true},
		{"after independent question", "请修改代码（差异准备好了吗？本轮不要写入文件）。", textOnly, true},
		{"nested after neutral clause", "请修改代码（先给我看差异（逐项说明，不要写入文件），再汇报）。", textOnly, true},
		{"top-level hold", "请修改代码。先给我看差异，不要写入文件。", textOnly, true},
		{"top-level attention", "请修改代码。注意：不要写入文件。", textOnly, true},
		{"reported rule", "请修改代码（值班人说：禁止修改任何文件是上次的规定）。", writeProject, false},
		{"reported rule after neutral clause", "请修改代码（逐项说明差异，值班人说，不要写入文件）。", writeProject, false},
		{"historical example", "请修改代码（旧例。禁止修改任何文件。）。", writeProject, false},
		{"current hold after historical example", "请修改代码（旧例。禁止修改任何文件。这次请不要写入文件）。", textOnly, true},
		{"current attention after historical example", "请修改代码（旧例。不要写入文件。提醒一下 : 本轮不要写入文件）。", textOnly, true},
		{"attention inside historical example", "请修改代码（旧例。注意：不要写入文件）。", writeProject, false},
		{"historical rule after neutral clause", "请修改代码（逐项说明差异，不要写入文件是上次的规定）。", writeProject, false},
		{"quoted example after neutral clause", "请修改代码（逐项说明差异，“不要写入文件”只是群里的例句）。", writeProject, false},
		{"nested example", "请修改代码（逐项说明差异（仅举例：不要写入文件），再汇报）。", writeProject, false},
		{"question after neutral clause", "请修改代码（先给我看差异，不要写入文件吗？）。", writeProject, false},
		{"positive write and explanation", "请修改代码（先给我看差异，逐项说明原因）。", writeProject, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, worker, grant, p := projectRootWriteFixture(t)
			api := libraryAPI(t, f)
			const path, original, updated = "settings.txt", "当前配置", "默认配置"
			file := filepath.Join(grant.Root, path)
			if err := os.WriteFile(file, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}

			channel := channelAPI(f.scope)
			post := libraryRequest(t, routeFixtureAPI(f, api, tc.proposal), http.MethodPost, channel+"/messages", "chat-request", "",
				domain.MessageInput{Content: tc.content})
			sent := libraryResponse[domain.MessageResult](t, post, http.StatusCreated)
			if sent.Message.Content != tc.content {
				t.Fatalf("message content = %q, want %q", sent.Message.Content, tc.content)
			}
			status := domain.MessageRouteResolved
			if tc.wait {
				status = domain.MessageRouteClarification
			}
			if sent.Message.Route == nil || sent.Message.Route.Status != status || len(sent.Deliveries) != 0 {
				t.Fatalf("route did not record task admission or awaiting authorization without chat delivery: %+v", sent)
			}
			t.Logf("POST /messages HTTP %d, task=%t, decision=%t", post.Code, sent.Task != nil, sent.Decision != nil)
			want := original
			if sent.Task != nil {
				work := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, channel+"/tasks/"+string(sent.Task.ID), "", "", nil), http.StatusOK)
				if work.Mandate == nil {
					t.Fatal("admitted task is missing a mandate")
				}
				t.Logf("persisted workspace_write=%t, mandate grants=%d", work.WorkspaceWrite, len(work.Mandate.GrantIDs))
				if tc.wait {
					t.Error("write hold should wait for text-only authorization")
				}
				if sent.Decision != nil || !sent.Task.WorkspaceWrite || !work.WorkspaceWrite || work.Mandate.AuthorityKind != domain.PolicyAuthority ||
					work.Mandate.OriginMessageID != sent.Message.ID || work.Mandate.PolicyRevision != p.Revision ||
					!slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) || work.Assignment == nil || work.Assignment.MemberID != worker.ID {
					t.Fatal("explicit write did not pin the message, policy, directory, and member")
				}
				run := startOfflineTask(t, f, work.ID)
				replacement := updated
				version, err := policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
					domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "fixture-write"},
						PublishInput: domain.PublishInput{Name: path, Content: &replacement, WriteGrantID: grant.ID, WritePath: path,
							ExpectedHash: key(original).PayloadSHA256}})
				if err != nil || version.SourceOperationID == "" {
					t.Fatalf("authorized fixture write failed: %v", err)
				}
				want = updated
			} else {
				if !tc.wait || sent.Decision == nil {
					t.Fatal("expected the write to be admitted or a hold to produce a pending authorization")
				}
				pending := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scopedDecisionList(sent.Message.Scope), "", "", nil), http.StatusOK)
				if len(pending.Items) != 1 {
					t.Fatalf("pending decisions = %d, want 1", len(pending.Items))
				}
				d := pending.Items[0]
				if d.ID != sent.Decision.ID || d.Kind != domain.AuthorizationDecision || d.Status != domain.DecisionOpen ||
					d.SourceMessageID != sent.Message.ID || d.Question.PolicyOperation != domain.TextWork || d.Question.RequestedTask == nil ||
					d.Question.RequestedTask.WorkspaceWrite || slices.ContainsFunc(d.Question.Options, func(option domain.DecisionOption) bool {
					return option.GrantID != ""
				}) {
					t.Fatalf("expected an open text-only authorization without a workspace grant: %+v", d)
				}
				t.Logf("pending decision status=%s, operation=%s, workspace_write=%t", d.Status, d.Question.PolicyOperation, d.Question.RequestedTask.WorkspaceWrite)
			}
			disk, err := os.ReadFile(file)
			if err != nil || string(disk) != want {
				t.Fatalf("%s = %q, want %q: %v", path, disk, want, err)
			}
			t.Logf("%s=%q", path, disk)
		})
	}
}
