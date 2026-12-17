package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestSkillCatalogRefreshChangesLaterTurnsAndPreservesPinnedResources(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db, err := store.Open(filepath.Join(root, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	releaseRun := make(chan struct{})
	provider := &testProvider{runs: make(chan domain.RunRequest, 2)}
	provider.run = func(ctx context.Context, _ domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := events(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case <-releaseRun:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Text: "已读取技能", Process: process}, nil
	}
	dataDir := filepath.Join(root, "data")
	s, err := platform.New(platform.Config{DataDir: dataDir, MaxActive: 2, MessageRouter: testMessageRouter(fixtureDiscussion), MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath}, db, provider)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	setupProject := func(name string) domain.Scope {
		t.Helper()
		project, err := s.CreateProject(ctx, domain.ProjectInput{Name: name}, key(name))
		if err != nil {
			t.Fatal(err)
		}
		channel, err := s.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "技能协作"}, key(name+"频道"))
		if err != nil {
			t.Fatal(err)
		}
		return domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	}
	scope := setupProject("当前项目")
	const name = "hot-refresh-skill"
	write := func(from domain.Scope, description, resource string) string {
		t.Helper()
		dir := filepath.Join(dataDir, "project-skills", string(from.ProjectID), name)
		if err := os.MkdirAll(filepath.Join(dir, "resources"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skillMarkdown(name, description)), 0600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "resources", "example.txt")
		if err := os.WriteFile(path, []byte(resource), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	resourcePath := write(scope, "中文热刷新", "原固定资源")
	member, err := s.SaveMember(ctx, scope, "", domain.MemberInput{
		Name: "技能成员", Role: "协作", ProviderID: "test", Lifecycle: domain.Permanent,
		Skills: []string{name}, Tools: []domain.ToolName{domain.ToolLoadSkill},
	}, key("refresh member"))
	if err != nil {
		t.Fatal(err)
	}

	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	other := setupProject("启动后新增项目")
	created, err := s.Events().Subscribe(ctx, domain.Scope{ProjectID: other.ProjectID}, "")
	if err != nil {
		t.Fatal(err)
	}
	write(other, "其他项目专属", "隔离内容")
	otherID := waitForSkillRefreshEvent(t, created, func(event domain.Event) bool {
		return event.ProjectID == other.ProjectID
	})
	if _, err := s.Skill(ctx, scope, otherID); !errors.Is(err, domain.NotFound) {
		t.Fatalf("new-project search scope = %v", err)
	}
	f := fixture{ctx: ctx, s: s, db: db, p: provider, scope: scope}
	page, err := s.Skills(ctx, scope, "中文热刷新", domain.PageQuery{})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("initial catalog: %+v, %v", page, err)
	}
	original := page.Items[0]
	checkSnapshot := func(req domain.RunRequest, want domain.ID) {
		t.Helper()
		var packet struct {
			IDs         []domain.ID     `json:"skill_snapshot_ids"`
			Permissions json.RawMessage `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		if len(packet.IDs) != 1 || packet.IDs[0] != want || packet.Permissions != nil {
			t.Fatalf("技能快照编号应为 %s，收到 %v，权限字段为 %s", want, packet.IDs, packet.Permissions)
		}
	}
	sent := f.message(t, domain.MessageInput{Content: "讨论技能示例", RecipientMemberIDs: []domain.ID{member.ID}}, key("refresh first turn"))
	request := nextRun(t, provider)
	checkSnapshot(request, original.ID)
	var first domain.AgentRun
	waitFor(t, func() bool {
		runs, err := s.AgentRuns(ctx, sent.Message.Scope, member.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunRunning {
			return false
		}
		first, err = s.AgentRun(ctx, runs.Items[0].ID)
		return err == nil
	})
	if len(first.Skills) != 1 || first.Skills[0].ID != original.ID {
		t.Fatalf("first turn skills = %+v, want %s", first.Skills, original.ID)
	}

	changes, err := s.Events().Subscribe(ctx, domain.Scope{ProjectID: scope.ProjectID}, "")
	if err != nil {
		t.Fatal(err)
	}
	isolated, err := s.Events().Subscribe(ctx, domain.Scope{ProjectID: other.ProjectID}, "")
	if err != nil {
		t.Fatal(err)
	}
	updatedFile := filepath.Join(root, "updated-resource")
	if err := os.WriteFile(updatedFile, []byte("新资源"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(updatedFile, resourcePath); err != nil {
		t.Fatal(err)
	}
	updatedID := waitForSkillRefreshEvent(t, changes, func(event domain.Event) bool {
		return event.ProjectID == scope.ProjectID && event.EntityID != original.ID
	})
	if _, err := s.Skill(ctx, other, updatedID); !errors.Is(err, domain.NotFound) {
		t.Fatalf("other project read = %v", err)
	}
	select {
	case event := <-isolated:
		t.Fatalf("other project received refresh event %+v", event)
	default:
	}
	updated, err := s.Skill(ctx, scope, updatedID)
	if err != nil || updated.ContentSHA256 == original.ContentSHA256 || updated.Description != original.Description {
		t.Fatalf("resource-only snapshot = %+v, %v", updated, err)
	}
	rpc := libraryRequest(t, libraryAPI(t, f), http.MethodPost, domain.MemberMCPPath, "", request.MCPToken,
		map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
			"name": domain.ToolLoadSkill, "arguments": map[string]any{"snapshot_id": original.ID, "resource": "resources/example.txt"},
		}})
	loaded := libraryToolPayload[domain.ToolLoadSkillResult](t, libraryResponse[libraryRPCResult](t, rpc, http.StatusOK), false)
	if loaded.Skill.ID != original.ID || loaded.Content != "原固定资源" {
		t.Fatalf("in-flight archive = %+v", loaded)
	}

	close(releaseRun)
	waitFor(t, func() bool {
		run, err := s.AgentRun(ctx, first.ID)
		return err == nil && run.State == domain.RunSucceeded
	})
	sent = f.message(t, domain.MessageInput{Content: "讨论更新后的技能", RecipientMemberIDs: []domain.ID{member.ID}}, key("refresh second turn"))
	checkSnapshot(nextRun(t, provider), updatedID)
	waitFor(t, func() bool {
		runs, err := s.AgentRuns(ctx, sent.Message.Scope, member.ID, domain.PageQuery{})
		if err != nil {
			return false
		}
		for _, item := range runs.Items {
			if item.Trigger != nil && item.Trigger.ID == sent.Message.ID && item.State == domain.RunSucceeded {
				run, err := s.AgentRun(ctx, item.ID)
				if err != nil {
					return false
				}
				if len(run.Skills) != 1 || run.Skills[0].ID != updatedID {
					t.Fatalf("later turn skills = %+v, want %s", run.Skills, updatedID)
				}
				return true
			}
		}
		return false
	})

	markdown := filepath.Join(filepath.Dir(filepath.Dir(resourcePath)), "SKILL.md")
	if err := os.Remove(markdown); err != nil {
		t.Fatal(err)
	}
	waitForSkillRefreshEvent(t, changes, func(event domain.Event) bool { return event.EntityID == updatedID })
	archived, err := s.Skill(ctx, scope, original.ID)
	if err != nil || !archived.SourceMissing || archived.Content != original.Content {
		t.Fatalf("deleted source archive = %+v, %v", archived, err)
	}
	if err := os.WriteFile(markdown, []byte(skillMarkdown(name, "中文热刷新")), 0600); err != nil {
		t.Fatal(err)
	}
	waitForSkillRefreshEvent(t, changes, func(event domain.Event) bool { return event.EntityID == updatedID })
	restored, err := s.Skill(ctx, scope, updatedID)
	if err != nil || restored.SourceMissing || !restored.CreatedAt.Equal(updated.CreatedAt) {
		t.Fatalf("restored source snapshot = %+v, %v", restored, err)
	}
	if err := os.WriteFile(markdown, []byte("未写完的技能文档"), 0600); err != nil {
		t.Fatal(err)
	}
	const marker = "refresh-loop-marker"
	markerDir := filepath.Join(dataDir, "project-skills", string(scope.ProjectID), marker)
	if err := os.Mkdir(markerDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(markerDir, "SKILL.md"), []byte(skillMarkdown(marker, "确认同一根目录已经扫描")), 0600); err != nil {
		t.Fatal(err)
	}
	waitForSkillRefreshEvent(t, changes, func(event domain.Event) bool {
		if event.EntityID == updatedID {
			t.Fatal("the restored snapshot emitted another change while its source was uncertain")
		}
		skill, err := s.Skill(ctx, scope, event.EntityID)
		return err == nil && skill.Name == marker
	})
	retained, err := s.Skill(ctx, scope, updatedID)
	if err != nil || retained.SourceMissing || !retained.ObservedAt.Equal(restored.ObservedAt) {
		t.Fatalf("uncertain source changed its last observation: %+v, %v", retained, err)
	}
	archivedProject := true
	if _, err := s.UpdateProject(ctx, scope.ProjectID, domain.ScopeUpdate{Archived: &archivedProject}, key("archive skills project")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dataDir, "project-skills"), filepath.Join(root, "previous-project-skills")); err != nil {
		t.Fatal(err)
	}
	waitForSkillRefreshEvent(t, isolated, func(event domain.Event) bool { return event.EntityID == otherID })
	archivedSnapshot, err := s.Skill(ctx, scope, updatedID)
	if err != nil || archivedSnapshot.SourceMissing || !archivedSnapshot.ObservedAt.Equal(retained.ObservedAt) {
		t.Fatalf("scan changed archived project's skill: %+v, %v", archivedSnapshot, err)
	}
	archivedProject = false
	if _, err := s.UpdateProject(ctx, scope.ProjectID, domain.ScopeUpdate{Archived: &archivedProject}, key("restore skills project")); err != nil {
		t.Fatal(err)
	}
	waitForSkillRefreshEvent(t, changes, func(event domain.Event) bool { return event.EntityID == updatedID })
	restoredSnapshot, err := s.Skill(ctx, scope, updatedID)
	if err != nil || !restoredSnapshot.SourceMissing {
		t.Fatalf("restored project was not reconciled: %+v, %v", restoredSnapshot, err)
	}
}

func waitForSkillRefreshEvent(t *testing.T, events <-chan domain.Event, accept func(domain.Event) bool) domain.ID {
	t.Helper()
	timeout := time.NewTimer(6 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("skill event stream closed")
			}
			if event.Type == domain.EventSkill && accept(event) {
				return event.EntityID
			}
		case <-timeout.C:
			t.Fatal("skill catalog did not refresh")
		}
	}
}
