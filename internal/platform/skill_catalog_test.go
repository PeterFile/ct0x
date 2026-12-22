package platform_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

type catalogSkillDriver struct {
	fixtureAgentDriver
	dir string
}

func (d catalogSkillDriver) Spec() domain.DriverSpec {
	spec := d.fixtureAgentDriver.Spec()
	spec.NativeSkillDir = d.dir
	return spec
}

func TestProjectSkillCatalogAfterDraftRemoval(t *testing.T) {
	const name = "draft-removal"
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("HOME", root)
	dataDir := filepath.Join(root, "data")
	const nativePath = ".fixture/skills"
	declaredPath := nativePath
	open := func() (fixture, func()) {
		t.Helper()
		db, err := store.Open(filepath.Join(root, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		p := &testProvider{runs: make(chan domain.RunRequest, 1)}
		registry := newGenericEvidenceRegistry(t)
		if err := registry.Register(catalogSkillDriver{fixtureAgentDriver{p}, declaredPath}); err != nil {
			t.Fatal(err)
		}
		s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: dataDir, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath}, db, registry)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		close := func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}
		return fixture{ctx: ctx, s: s, p: p}, close
	}
	f, closeFirst := open()
	defer func() {
		if closeFirst != nil {
			closeFirst()
		}
	}()
	project, err := f.s.CreateProject(ctx, domain.ProjectInput{Name: "技能草稿项目"}, key("draft removal project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "协作"}, key("draft removal channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	scope := f.scope
	run := func(f fixture, selectSkill, label string) domain.AgentRun {
		t.Helper()
		member, err := f.s.SaveMember(ctx, scope, "", domain.MemberInput{
			Name: label, Role: "协作", ProviderID: "test", Lifecycle: domain.Permanent, Skills: []string{selectSkill},
		}, key(label))
		if err != nil {
			t.Fatal(err)
		}
		trigger := f.message(t, domain.MessageInput{Content: "讨论 " + label, RecipientMemberIDs: []domain.ID{member.ID}}, key("message "+label)).Message
		nextRun(t, f.p)
		var out domain.AgentRun
		waitFor(t, func() bool {
			runs, err := f.s.AgentRuns(ctx, trigger.Scope, member.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunSucceeded {
				return false
			}
			out, err = f.s.AgentRun(ctx, runs.Items[0].ID)
			return err == nil
		})
		return out
	}
	body := skillMarkdown(name, "项目草稿")
	projectsDir := filepath.Join(dataDir, "project-skills")
	projectDir := filepath.Join(projectsDir, string(project.ID))
	draftDir := filepath.Join(projectDir, name)
	draftFile := filepath.Join(draftDir, "SKILL.md")
	if err := os.MkdirAll(draftDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(draftFile, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	const nativeName = "uninstalled-native"
	nativeDir := filepath.Join(root, nativePath)
	nativeTargetPath := filepath.Join(".installed", nativeName)
	nativeTargetDir := filepath.Join(nativeDir, nativeTargetPath)
	nativeFile := filepath.Join(nativeTargetDir, "SKILL.md")
	if err := os.MkdirAll(nativeTargetDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(nativeTargetPath, filepath.Join(nativeDir, nativeName)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeFile, []byte(skillMarkdown(nativeName, "原生技能")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	prior := run(f, name, "删除前")
	if len(prior.Skills) != 1 || prior.Skills[0].Source != domain.ProjectDraftSkill {
		t.Fatalf("initial run skills = %+v, want project draft", prior.Skills)
	}
	draft := prior.Skills[0]
	priorNative := run(f, nativeName, "卸载原生技能前")
	if len(priorNative.Skills) != 1 || priorNative.Skills[0].Source != domain.NativeSkill {
		t.Fatalf("initial run skills = %+v, want native skill", priorNative.Skills)
	}
	native := priorNative.Skills[0]
	user, err := f.s.SaveSkill(ctx, domain.SkillInput{Name: name, Content: skillMarkdown(name, "用户技能")}, key("same-name user skill"))
	if err != nil {
		t.Fatal(err)
	}
	read := func(f fixture, id domain.ID) domain.SkillSnapshot {
		t.Helper()
		path := "/api/v1/skills/" + string(id) + "?project_id=" + string(scope.ProjectID) + "&channel_id=" + string(scope.ChannelID)
		return libraryResponse[domain.SkillSnapshot](t,
			libraryRequest(t, libraryAPI(t, f), http.MethodGet, path, "", "", nil), http.StatusOK)
	}
	if !read(f, user.ID).Conflict {
		t.Fatal("the two current sources did not report a conflict")
	}
	const savedName = "saved-skill-draft"
	saved, err := f.s.SaveSkill(ctx, domain.SkillInput{ProjectID: project.ID, Name: savedName, Content: skillMarkdown(savedName, "库内草稿")}, key("saved draft without directory"))
	if err != nil {
		t.Fatal(err)
	}
	closeFirst()
	closeFirst = nil

	restart := func(check func(fixture)) {
		t.Helper()
		f, shutdown := open()
		defer shutdown()
		f.scope = scope
		if err := f.s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		check(f)
	}
	if err := os.WriteFile(draftFile, []byte("未写完的草稿"), 0600); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) {
		if !read(f, user.ID).Conflict {
			t.Fatal("an incomplete draft scan discarded its last observation")
		}
	})
	if err := os.Remove(draftFile); err != nil {
		t.Fatal(err)
	}
	checkMissing := func(missing fixture, label string) {
		t.Helper()
		if archived := read(missing, draft.ID); !archived.SourceMissing || archived.Content == "" {
			t.Errorf("%s hides the archived draft status or body over REST: %+v", label, archived)
		}
		if read(missing, user.ID).Conflict {
			t.Errorf("%s still conflicts with the existing user skill after restart", label)
		}
		next := run(missing, name, label+"按名称加载")
		if len(next.Skills) != 1 || next.Skills[0].ID != user.ID {
			t.Errorf("name-based run loaded %+v, want the existing user skill %s", next.Skills, user.ID)
		}
		explicit := run(missing, string(draft.ID), label+"加载历史版本")
		if len(explicit.Skills) != 1 || explicit.Skills[0].ID != draft.ID {
			t.Errorf("explicit run loaded %+v, want archived draft %s", explicit.Skills, draft.ID)
		}
		pinned, err := missing.s.AgentRun(ctx, prior.ID)
		if err != nil || len(pinned.Skills) != 1 || pinned.Skills[0].ID != draft.ID {
			t.Fatalf("historical run lost pinned draft %s: %+v, %v", draft.ID, pinned.Skills, err)
		}
		stored := run(missing, savedName, label+"加载库内草稿")
		if len(stored.Skills) != 1 || stored.Skills[0].ID != saved.ID {
			t.Errorf("%s affected the saved draft: %+v", label, stored.Skills)
		}
	}
	restart(func(f fixture) { checkMissing(f, "删除草稿后") })
	if err := os.Remove(nativeFile); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(projectDir, nativeName, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(replacement), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacement, []byte(skillMarkdown(nativeName, "当前项目技能")), 0600); err != nil {
		t.Fatal(err)
	}
	checkNativeMissing := func(f fixture, label string) {
		t.Helper()
		archived := read(f, native.ID)
		if !archived.SourceMissing || archived.Conflict || archived.Content != native.Content {
			t.Errorf("%s did not show the native skill as a readable archive: %+v", label, archived)
		}
		current := run(f, nativeName, label+"按名称加载")
		if len(current.Skills) != 1 || current.Skills[0].Source != domain.ProjectDraftSkill {
			t.Errorf("%s loaded %+v by name, want the new project draft", label, current.Skills)
		}
		explicit := run(f, string(native.ID), label+"加载历史原生技能")
		if len(explicit.Skills) != 1 || explicit.Skills[0].ID != native.ID {
			t.Errorf("explicit run loaded %+v, want archived native skill %s", explicit.Skills, native.ID)
		}
	}
	restart(func(f fixture) { checkNativeMissing(f, "原生技能文件删除后") })
	if err := os.WriteFile(nativeFile, []byte(skillMarkdown(nativeName, "原生技能")), 0600); err != nil {
		t.Fatal(err)
	}
	checkNativeCurrent := func(f fixture) {
		t.Helper()
		restored := read(f, native.ID)
		if restored.SourceMissing || !restored.Conflict {
			t.Errorf("restored native skill did not reactivate its existing snapshot: %+v", restored)
		}
	}
	restart(checkNativeCurrent)
	declaredPath = ""
	restart(func(f fixture) { checkNativeMissing(f, "撤销原生技能目录声明后") })
	declaredPath = nativePath
	restart(checkNativeCurrent)
	entryBackup := filepath.Join(root, "saved-native-entry")
	if err := os.Rename(nativeTargetDir, entryBackup); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) { checkNativeMissing(f, "原生技能入口链接失效后") })
	if err := os.Rename(entryBackup, nativeTargetDir); err != nil {
		t.Fatal(err)
	}
	restart(checkNativeCurrent)
	if err := os.Rename(nativeTargetDir, entryBackup); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeTargetDir, []byte("普通文件"), 0600); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) { checkNativeMissing(f, "原生技能入口链接指向普通文件后") })
	if err := os.Remove(nativeTargetDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(entryBackup, nativeTargetDir); err != nil {
		t.Fatal(err)
	}
	restart(checkNativeCurrent)
	linkedDir := filepath.Join(root, "native-skills")
	if err := os.Rename(nativeDir, linkedDir); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) { checkNativeMissing(f, "原生技能根目录移除后") })
	if err := os.Symlink(linkedDir, nativeDir); err != nil {
		t.Fatal(err)
	}
	restart(checkNativeCurrent)
	backupDir := linkedDir + "-saved"
	if err := os.Rename(linkedDir, backupDir); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) { checkNativeMissing(f, "原生技能根链接失效后") })
	if err := os.Rename(backupDir, linkedDir); err != nil {
		t.Fatal(err)
	}
	restart(checkNativeCurrent)
	if err := os.Rename(linkedDir, backupDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(linkedDir, []byte("普通文件"), 0600); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) { checkNativeMissing(f, "原生技能根链接指向普通文件后") })
	if err := os.WriteFile(draftFile, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) {
		returned := read(f, draft.ID)
		if !returned.Conflict || !read(f, user.ID).Conflict || !returned.CreatedAt.Equal(draft.CreatedAt) {
			t.Fatalf("restored draft did not reactivate its existing snapshot: %+v", returned)
		}
	})
	for _, target := range []struct{ dir, label string }{
		{projectDir, "替换项目草稿根后"},
		{projectsDir, "替换草稿根的父目录后"},
	} {
		backup := target.dir + "-saved"
		if err := os.Rename(target.dir, backup); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), target.dir); err != nil {
			t.Fatal(err)
		}
		restart(func(f fixture) {
			if !read(f, user.ID).Conflict {
				t.Errorf("following the symlink at %s discarded the last draft observation", target.dir)
			}
		})
		if err := os.Remove(target.dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target.dir, []byte("普通文件"), 0600); err != nil {
			t.Fatal(err)
		}
		restart(func(f fixture) { checkMissing(f, target.label) })
		if err := os.Remove(target.dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backup, target.dir); err != nil {
			t.Fatal(err)
		}
		restart(func(f fixture) {
			if !read(f, draft.ID).Conflict || !read(f, user.ID).Conflict {
				t.Errorf("restoring the directory at %s did not reactivate its draft", target.dir)
			}
		})
	}
	if err := os.RemoveAll(projectsDir); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) { checkMissing(f, "移除草稿根后") })

	mcp, shutdown := open()
	defer shutdown()
	mcp.scope = scope
	ready, stop := make(chan struct{}, 1), make(chan struct{})
	defer close(stop)
	mcp.p.run = func(ctx context.Context, _ domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := events(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		ready <- struct{}{}
		select {
		case <-stop:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}, nil
	}
	if err := mcp.s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	inspector, err := mcp.s.SaveMember(ctx, scope, "", domain.MemberInput{Name: "归档阅览", Role: "协作", ProviderID: "test",
		Lifecycle: domain.Permanent, Tools: []domain.ToolName{domain.ToolSearchSkills, domain.ToolLoadSkill}}, key("archive inspector"))
	if err != nil {
		t.Fatal(err)
	}
	mcp.message(t, domain.MessageInput{Content: "讨论归档技能", RecipientMemberIDs: []domain.ID{inspector.ID}}, key("inspect archive"))
	request := nextRun(t, mcp.p)
	select {
	case <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("the archive fixture did not expose an active MCP identity")
	}
	server := libraryAPI(t, mcp)
	call := func(tool domain.ToolName, input any) libraryRPCResult {
		t.Helper()
		return libraryResponse[libraryRPCResult](t, libraryRequest(t, server, http.MethodPost, domain.MemberMCPPath, "", request.MCPToken,
			map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": tool, "arguments": input}}), http.StatusOK)
	}
	listed := libraryToolPayload[domain.Page[domain.SkillSnapshot]](t, call(domain.ToolSearchSkills, map[string]any{"query": name}), false)
	skipped := true
	for _, skill := range listed.Items {
		if skill.ID == draft.ID {
			skipped = false
			if !skill.SourceMissing || skill.Content != "" {
				t.Errorf("MCP skill search did not expose archive metadata only: %+v", skill)
			}
		}
	}
	if skipped {
		t.Error("MCP skill search omitted the archived draft")
	}
	loaded := libraryToolPayload[domain.ToolLoadSkillResult](t,
		call(domain.ToolLoadSkill, map[string]any{"snapshot_id": draft.ID}), false)
	if !loaded.Skill.SourceMissing || loaded.Skill.ID != draft.ID || loaded.Content != draft.Content {
		t.Errorf("MCP load by snapshot ID did not preserve the archived draft: %+v", loaded)
	}
}
