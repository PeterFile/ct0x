package platform_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func libraryAPI(t *testing.T, f fixture) *http.Server {
	t.Helper()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func libraryRequest(t *testing.T, server *http.Server, method, path, idem, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(body); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, "http://"+server.Addr+path, &raw)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	out := httptest.NewRecorder()
	server.Handler.ServeHTTP(out, req)
	return out
}

func libraryResponse[T any](t *testing.T, response *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var result T
	if response.Code != status || json.Unmarshal(response.Body.Bytes(), &result) != nil {
		t.Fatalf("HTTP %d, want %d: %s", response.Code, status, response.Body.String())
	}
	return result
}

func experiencePath(f fixture) string {
	return "/api/v1/projects/" + string(f.scope.ProjectID) + "/project-experiences"
}

func experienceMessages(t *testing.T, f fixture) (domain.Message, domain.Message) {
	t.Helper()
	origin := storedVerificationSource(t, f, domain.MessageInput{Content: "CSV-725 导出旧格式。"}, key("library origin"))
	confirmation := storedVerificationSource(t, f, domain.MessageInput{Content: "确认：适用旧导出器。", ReplyToMessageID: origin.ID}, key("library confirmation"))
	return origin, confirmation
}

func experienceInput(origin, confirm domain.Message, problem string) domain.ExperienceInput {
	return domain.ExperienceInput{ChannelID: origin.ChannelID, OriginalMessageID: origin.ID,
		ConfirmationMessageID: confirm.ID, Problem: problem, Decision: "保留旧版导出方式", Component: "csv",
		ApplicableVersion: "2026-Q4-CSV7"}
}

func TestLibraryAPIRetireExperiencesWithSameDecision(t *testing.T) {
	f := newFixture(t)
	server, path := libraryAPI(t, f), experiencePath(f)
	origin, confirmation := experienceMessages(t, f)
	first := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "first", "", experienceInput(origin, confirmation, "CSV-725 导出行数")), 201)
	second := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "second", "", experienceInput(origin, confirmation, "导出表头")), 201)
	retirement := f.message(t, domain.MessageInput{Content: "决定：同时停用旧版导出结论。", ReplyToMessageID: origin.ID}, key("library retirement")).Message
	input := domain.RetireExperienceInput{RetirementMessageID: retirement.ID}
	for _, item := range []domain.ProjectExperience{first, second} {
		retirePath := path + "/" + string(item.ID) + "/retire"
		response := libraryRequest(t, server, "POST", retirePath, "retire", "", input)
		if response.Code != http.StatusOK {
			t.Fatalf("retire %s with shared decision returned HTTP %d, want 200", item.Problem, response.Code)
		}
		retired := libraryResponse[domain.ProjectExperience](t, response, 200)
		replay := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", retirePath, "retire", "", input), 200)
		if retired.RetiredAt == nil || retired.Retirement == nil || retired.Retirement.RetirementMessageID != retirement.ID ||
			replay.RetiredAt == nil || !replay.RetiredAt.Equal(*retired.RetiredAt) {
			t.Fatal("retirement provenance or idempotent replay lost")
		}
	}
	page := libraryResponse[domain.Page[domain.ProjectExperience]](t, libraryRequest(t, server, "GET", path, "", "", nil), 200)
	if len(page.Items) != 2 || page.Items[0].Retirement == nil || page.Items[1].Retirement == nil {
		t.Fatal("both retired experiences should remain readable")
	}
}

func TestLibraryAPIRetireExperienceProvenanceBoundary(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "执行成员", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	server, path := libraryAPI(t, f), experiencePath(f)
	origin, confirmation := experienceMessages(t, f)
	scope := origin.Scope
	first := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "exp-1", "", experienceInput(origin, confirmation, "纯文字停用边界")), 201)
	second := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "exp-2", "", experienceInput(origin, confirmation, "仅决定消息停用")), 201)
	retirement := storedVerificationSource(t, f, domain.MessageInput{Content: "决定：停用旧版导出结论。", ReplyToMessageID: origin.ID}, key("retire boundary decision"))

	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Tier: domain.ChatOnly, Enabled: true,
		AllowPreparation: true, AllowAutoText: true}, key("allow provenance text tasks")); err != nil {
		t.Fatal(err)
	}
	completeTask := func(goalText, label string, artifacts []domain.ArtifactRef) (domain.ID, domain.Submission, domain.Review) {
		t.Helper()
		work := f.routedMessage(t, domain.MessageInput{Content: "请完成：" + goalText, ReplyToMessageID: origin.ID},
			key(label+"-start"), fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goalText, SpeakerNames: []string{member.Name}})
		if work.Task == nil {
			t.Fatalf("%s task was not opened: %+v", label, work.Message.Route)
		}
		_ = nextRun(t, f.p)
		var attemptID domain.ID
		waitFor(t, func() bool {
			page, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range page.Items {
				if item.TaskID == work.Task.ID && item.State == domain.RunSucceeded && item.Attempt != nil {
					attemptID = item.Attempt.ID
					return true
				}
			}
			return false
		})
		sub, err := f.s.Submit(f.ctx, scope, work.Task.ID, domain.SubmissionInput{
			AttemptID: attemptID, Summary: "验收提交：" + goalText, Artifacts: artifacts,
		}, key(label+"-sub"))
		if err != nil {
			t.Fatal(err)
		}
		rev, err := f.s.Review(f.ctx, scope, work.Task.ID, domain.ReviewInput{
			SubmissionID: sub.ID, Outcome: domain.ReviewAccepted,
		}, key(label+"-rev"))
		if err != nil {
			t.Fatal(err)
		}
		return work.Task.ID, sub, rev
	}

	textTaskID, textSub, textReview := completeTask("只输出文字结论", "text", nil)

	artBody := "新版导出实现"
	artVersion, err := f.s.PublishArtifact(f.ctx, scope, domain.PublishInput{Name: "exporter.go", Content: &artBody}, key("art-v1"))
	if err != nil {
		t.Fatal(err)
	}
	unrelatedBody := "无关文档"
	unrelatedVersion, err := f.s.PublishArtifact(f.ctx, scope, domain.PublishInput{Name: "other.md", Content: &unrelatedBody}, key("art-other"))
	if err != nil {
		t.Fatal(err)
	}
	pinned := domain.ArtifactRef{ArtifactID: artVersion.ArtifactID, VersionID: artVersion.ID}
	artTaskID, artSub, artReview := completeTask("产出新版导出文件", "art", []domain.ArtifactRef{pinned})

	retireFirst := path + "/" + string(first.ID) + "/retire"
	for _, tc := range []struct {
		name, key string
		input     domain.RetireExperienceInput
	}{
		{
			name: "text-only submission without artifact",
			key:  "bad-text-only",
			input: domain.RetireExperienceInput{
				RetirementMessageID: retirement.ID,
				ReplacementVersion:  "v2",
				TaskID:              textTaskID,
				SubmissionID:        textSub.ID,
				ReviewID:            textReview.ID,
			},
		},
		{
			name: "artifact provenance with blank replacement version",
			key:  "bad-blank-version",
			input: domain.RetireExperienceInput{
				RetirementMessageID: retirement.ID,
				ReplacementVersion:  "   ",
				TaskID:              artTaskID,
				SubmissionID:        artSub.ID,
				ReviewID:            artReview.ID,
				Artifact:            &pinned,
			},
		},
		{
			name: "artifact not pinned by submission",
			key:  "bad-unpinned-artifact",
			input: domain.RetireExperienceInput{
				RetirementMessageID: retirement.ID,
				ReplacementVersion:  "v2",
				TaskID:              artTaskID,
				SubmissionID:        artSub.ID,
				ReviewID:            artReview.ID,
				Artifact:            &domain.ArtifactRef{ArtifactID: unrelatedVersion.ArtifactID, VersionID: unrelatedVersion.ID},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := libraryRequest(t, server, "POST", retireFirst, tc.key, "", tc.input)
			if resp.Code != http.StatusBadRequest {
				t.Fatalf("status = %d (%s), want 400", resp.Code, resp.Body.String())
			}
			var body struct {
				Error domain.Problem `json:"error"`
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode problem: %v (%s)", err, resp.Body.String())
			}
			if !strings.Contains(body.Error.Message, "替代版本") || !strings.Contains(body.Error.Message, "成果版本") {
				t.Errorf("problem message = %q, want clear Chinese requirement for replacement version and artifact version", body.Error.Message)
			}
		})
	}

	complete := domain.RetireExperienceInput{
		RetirementMessageID: retirement.ID,
		ReplacementVersion:  "v2",
		TaskID:              artTaskID,
		SubmissionID:        artSub.ID,
		ReviewID:            artReview.ID,
		Artifact:            &pinned,
	}
	retiredFirst := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", retireFirst, "complete", "", complete), 200)
	if retiredFirst.Retirement == nil || retiredFirst.Retirement.Artifact == nil || *retiredFirst.Retirement.Artifact != pinned || retiredFirst.Retirement.ReplacementVersion != "v2" {
		t.Fatalf("complete retirement not saved: %+v", retiredFirst.Retirement)
	}

	retireSecond := path + "/" + string(second.ID) + "/retire"
	retiredSecond := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", retireSecond, "message-only", "",
		domain.RetireExperienceInput{RetirementMessageID: retirement.ID}), 200)
	if retiredSecond.Retirement == nil || retiredSecond.Retirement.RetirementMessageID != retirement.ID || retiredSecond.Retirement.TaskID != "" {
		t.Fatalf("message-only retirement not saved: %+v", retiredSecond.Retirement)
	}
}

func TestLibraryAPIExperienceSearchCombinesKeywords(t *testing.T) {
	f := newFixture(t)
	server, path := libraryAPI(t, f), experiencePath(f)
	origin, confirmation := experienceMessages(t, f)
	want := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "first", "", experienceInput(origin, confirmation, "CSV-725 导出行数")), 201)
	page := libraryResponse[domain.Page[domain.ProjectExperience]](t, libraryRequest(t, server, "GET",
		path+"?q=CSV-725+%E5%AF%BC%E5%87%BA+q4", "", "", nil), 200)
	if len(page.Items) != 1 || page.Items[0].ID != want.ID {
		t.Fatalf("issue, keyword and version search returned %d results, want 1", len(page.Items))
	}
}

func skillMarkdown(name, text string) string {
	return "---\nname: " + name + "\ndescription: " + text + "\n---\n# " + text + "\n"
}

func TestLibraryAPIScansProjectSkillDraft(t *testing.T) {
	f := newFixture(t)
	project, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(project.RootPath, "data", "project-skills", string(project.ID), "disk-draft")
	if err := os.MkdirAll(entry, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entry, "SKILL.md"), []byte(skillMarkdown("disk-draft", "磁盘草稿")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	server := libraryAPI(t, f)
	base := "/api/v1/skills"
	filter := "?q=disk-draft"
	scoped := "?project_id=" + string(project.ID)
	page := libraryResponse[domain.Page[domain.SkillSnapshot]](t, libraryRequest(t, server, "GET", base+scoped+"&"+filter[1:], "", "", nil), 200)
	if len(page.Items) != 1 || page.Items[0].Source != domain.ProjectDraftSkill || page.Items[0].ProjectID != project.ID {
		t.Fatalf("project-scoped API returned %d disk drafts, want 1", len(page.Items))
	}
	detail := libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "GET", base+"/"+string(page.Items[0].ID)+scoped, "", "", nil), 200)
	if !strings.Contains(detail.Content, "磁盘草稿") {
		t.Fatal("disk draft body is unavailable")
	}
	global := libraryResponse[domain.Page[domain.SkillSnapshot]](t, libraryRequest(t, server, "GET", base+filter, "", "", nil), 200)
	if len(global.Items) != 0 {
		t.Fatal("project draft leaked to global API")
	}
}

func TestLibraryAPISkillConflictReflectsVisibleSources(t *testing.T) {
	f := newFixture(t)
	server := libraryAPI(t, f)
	path, name := "/api/v1/skills", "same-name"
	for _, text := range []string{"原版", "更新"} {
		libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "POST", path, text, "", domain.SkillInput{
			Name: name, Content: skillMarkdown(name, text),
		}), 201)
	}
	libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "POST", path, "draft", "", domain.SkillInput{
		Name: name, Content: skillMarkdown(name, "频道草稿"), ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
	}), 201)
	filter := "?q=" + name
	global := libraryResponse[domain.Page[domain.SkillSnapshot]](t, libraryRequest(t, server, "GET", path+filter, "", "", nil), 200)
	if len(global.Items) != 2 || global.Items[0].Conflict || global.Items[1].Conflict {
		t.Fatal("versions of one visible source should not conflict")
	}
	for _, item := range global.Items {
		detail := libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "GET", path+"/"+string(item.ID), "", "", nil), 200)
		if detail.Conflict {
			t.Fatal("global detail reported a conflict with a hidden source or another version")
		}
	}
	scope := "?project_id=" + string(f.scope.ProjectID) + "&channel_id=" + string(f.scope.ChannelID)
	visible := libraryResponse[domain.Page[domain.SkillSnapshot]](t, libraryRequest(t, server, "GET", path+scope+"&q="+name, "", "", nil), 200)
	if len(visible.Items) != 3 {
		t.Fatalf("scoped list returned %d skills, want 3", len(visible.Items))
	}
	for _, item := range visible.Items {
		if !item.Conflict {
			t.Fatalf("visible %s skill missing same-name conflict", item.Source)
		}
		detail := libraryResponse[domain.SkillSnapshot](t, libraryRequest(t, server, "GET", path+"/"+string(item.ID)+scope, "", "", nil), 200)
		if !detail.Conflict {
			t.Fatalf("visible %s detail missing same-name conflict", item.Source)
		}
	}
	pagePath := path + scope + "&q=" + name + "&limit=1"
	cursor := ""
	for i, want := range visible.Items {
		page := libraryResponse[domain.Page[domain.SkillSnapshot]](t, libraryRequest(t, server, "GET", pagePath+cursor, "", "", nil), 200)
		if len(page.Items) != 1 || page.Items[0].ID != want.ID || !page.Items[0].Conflict {
			t.Fatalf("page %d lost a visible version or its conflict: %+v", i, page)
		}
		if (page.NextCursor != "") != (i+1 < len(visible.Items)) {
			t.Fatalf("page %d has unexpected next cursor %q", i, page.NextCursor)
		}
		cursor = "&before=" + page.NextCursor
	}
}

func TestLibraryMCPUsesBoundScopeAndExplicitWriteGrants(t *testing.T) {
	f := newFixture(t)
	server, path := libraryAPI(t, f), experiencePath(f)
	origin, confirmation := experienceMessages(t, f)
	ch, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "无关频道"}, key("isolated experiences"))
	if err != nil {
		t.Fatal(err)
	}
	foreign := f
	foreign.scope.ChannelID = ch.ID
	other := foreign.message(t, domain.MessageInput{Content: "无关导出尝试。"}, key("unrelated experience source")).Message
	libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "same", "", experienceInput(origin, confirmation, "同话题结论")), 201)
	libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "other", "", experienceInput(other, other, "异话题内容")), 201)

	ready, stop := make(chan struct{}, 1), make(chan struct{})
	t.Cleanup(func() { close(stop) })
	f.p.run = func(ctx context.Context, req domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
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
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	start := func(name string, tools ...domain.ToolName) string {
		t.Helper()
		member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: name, Role: "协作", ProviderID: "test",
			Lifecycle: domain.Permanent, Tools: tools}, key(name))
		if err != nil {
			t.Fatal(err)
		}
		f.message(t, domain.MessageInput{Content: "请核对目前结论",
			RecipientMemberIDs: []domain.ID{member.ID}}, key("trigger "+name))
		run := nextRun(t, f.p)
		select {
		case <-ready:
		case <-time.After(4 * time.Second):
			t.Fatal("stub run did not expose an active MCP identity")
		}
		return run.MCPToken
	}
	allowed := start("允许写入", "search_project_experiences", "record_project_experience", "create_skill_draft", "load_skill")
	ungranted := start("默认工具")
	original := map[string]any{"idempotency_key": "record", "problem": "人工确认的经验", "decision": "适用旧导出器",
		"component": "csv", "applicable_version": "v3", "original_message_id": origin.ID}
	draftContent := skillMarkdown("agent-draft", "成员生成草稿")
	draft := map[string]any{"idempotency_key": "draft", "name": "agent-draft", "content": draftContent}
	call := func(token, name string, args any) libraryRPCResult {
		t.Helper()
		return libraryResponse[libraryRPCResult](t, libraryRequest(t, server, "POST", domain.MemberMCPPath, "", token, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args},
		}), 200)
	}
	t.Run("search", func(t *testing.T) {
		reply := call(allowed, "search_project_experiences", map[string]any{"query": "csv q4"})
		results := libraryToolPayload[domain.Page[domain.ProjectExperience]](t, reply, false)
		if len(results.Items) != 1 || results.Items[0].Problem != "同话题结论" {
			t.Fatal("experience search did not limit matching records to the bound thread")
		}
	})
	t.Run("record", func(t *testing.T) {
		tool := "record_project_experience"
		proposed := libraryToolPayload[domain.ToolRecordExperienceResult](t, call(allowed, tool, original), false)
		proposedReplay := libraryToolPayload[domain.ToolRecordExperienceResult](t, call(allowed, tool, original), false)
		if proposed.ProjectExperience != nil || proposed.PendingConfirmation == nil || proposed.PendingConfirmation.ID == "" ||
			proposedReplay.PendingConfirmation == nil || proposed.PendingConfirmation.ID != proposedReplay.PendingConfirmation.ID ||
			proposed.PendingConfirmation.Scope != origin.Scope {
			t.Fatalf("propose record lost confirmation or replay identity: %+v / %+v", proposed, proposedReplay)
		}
		confirmed, err := f.s.AnswerDecision(f.ctx, proposed.PendingConfirmation.ID,
			domain.AnswerInput{Version: proposed.PendingConfirmation.Version, OptionIndex: new(int)}, key("approve mcp experience"))
		if err != nil || confirmed.AnswerMessageID == "" {
			t.Fatalf("approve mcp experience = %+v %v", confirmed, err)
		}
		confirmedArgs := map[string]any{}
		for k, v := range original {
			confirmedArgs[k] = v
		}
		confirmedArgs["idempotency_key"], confirmedArgs["confirmation_message_id"] = "record-confirmed", confirmed.AnswerMessageID
		result := libraryToolPayload[domain.ProjectExperience](t, call(allowed, tool, confirmedArgs), false)
		replay := libraryToolPayload[domain.ProjectExperience](t, call(allowed, tool, confirmedArgs), false)
		if result.ID != proposed.PendingConfirmation.ID || result.ID != replay.ID || result.ProjectID != origin.ProjectID ||
			result.ChannelID != origin.ChannelID || result.ConfirmationMessageID != confirmed.AnswerMessageID {
			t.Fatal("record lost scope, confirmation, or replay identity")
		}
		denied := libraryToolPayload[domain.Problem](t, call(ungranted, tool, original), true)
		if denied.Code != domain.Forbidden {
			t.Fatalf("implicit write grant returned %s, want forbidden", denied.Code)
		}
		fake := map[string]any{}
		for k, v := range original {
			fake[k] = v
		}
		fake["idempotency_key"], fake["confirmation_message_id"] = "bad-evidence", other.ID
		if got := libraryToolPayload[domain.Problem](t, call(allowed, tool, fake), true); got.Code != domain.NotFound {
			t.Fatalf("foreign thread proof returned %s, want not_found", got.Code)
		}
	})
	t.Run("draft", func(t *testing.T) {
		tool := "create_skill_draft"
		project, err := f.s.Project(f.ctx, origin.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		dataDir := filepath.Join(project.RootPath, "data")
		files := libraryFileHashes(t, dataDir)
		first := call(allowed, tool, draft)
		record := libraryToolPayload[domain.SkillSnapshot](t, first, false)
		if record.ID == "" || record.ContentSHA256 == "" || record.ProjectID != origin.ProjectID || record.ChannelID != origin.ChannelID ||
			record.Source != domain.ProjectDraftSkill {
			t.Fatal("draft was not saved in the bound channel as a project draft")
		}
		files[filepath.Join("blobs", record.ContentSHA256)] = record.ContentSHA256
		skillPath := fmt.Sprintf("/api/v1/skills?project_id=%s&channel_id=%s&q=agent-draft", origin.ProjectID, origin.ChannelID)
		list := func() *httptest.ResponseRecorder { return libraryRequest(t, server, "GET", skillPath, "", "", nil) }
		initial := list()
		page := libraryResponse[domain.Page[domain.SkillSnapshot]](t, initial, http.StatusOK)
		if len(page.Items) != 1 || page.Items[0].ID != record.ID || page.Items[0].ContentSHA256 != record.ContentSHA256 {
			t.Fatalf("skill list does not contain exactly the accepted draft: %+v", page.Items)
		}
		checkStorage := func(t *testing.T) {
			t.Helper()
			if got := libraryFileHashes(t, dataDir); !maps.Equal(got, files) {
				t.Errorf("persistent files after draft request = %v, want %v", got, files)
			}
			if got := list(); got.Code != initial.Code || got.Body.String() != initial.Body.String() {
				t.Errorf("skill list after draft request = HTTP %d %s, want HTTP %d %s", got.Code, got.Body, initial.Code, initial.Body)
			}
		}
		checkStorage(t)
		t.Run("replay", func(t *testing.T) {
			for _, dir := range []string{dataDir, filepath.Join(dataDir, "blobs")} {
				if err := os.Chmod(dir, 0500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Chmod(dir, 0700); err != nil {
						t.Error(err)
					}
				})
			}
			reply := call(allowed, tool, draft)
			libraryToolPayload[domain.SkillSnapshot](t, reply, false)
			if reply.Result.Content[0].Text != first.Result.Content[0].Text {
				t.Fatal("replay did not return the original draft receipt")
			}
			checkStorage(t)
		})
		t.Run("conflict", func(t *testing.T) {
			changed := maps.Clone(draft)
			changed["content"] = skillMarkdown("agent-draft", "另一份合法草稿")
			if got := libraryToolPayload[domain.Problem](t, call(allowed, tool, changed), true); got.Code != domain.Conflict {
				t.Fatalf("same key with changed draft content returned %s, want conflict", got.Code)
			}
			checkStorage(t)
		})
		t.Run("retry after invalid archive", func(t *testing.T) {
			retry := maps.Clone(draft)
			retry["idempotency_key"] = "invalid-archive"
			retry["content"] = "# 缺少技能元数据"
			if got := call(allowed, tool, retry); got.Error.Code != -32602 {
				t.Fatalf("invalid skill archive returned RPC code %d, want -32602", got.Error.Code)
			}
			checkStorage(t)
			retry["content"] = draftContent
			reply := call(allowed, tool, retry)
			libraryToolPayload[domain.SkillSnapshot](t, reply, false)
			if reply.Result.Content[0].Text != first.Result.Content[0].Text {
				t.Fatal("retry after invalid archive did not return the existing draft receipt")
			}
			checkStorage(t)
		})
		loaded := libraryToolPayload[domain.ToolLoadSkillResult](t, call(allowed, "load_skill", map[string]any{
			"snapshot_id": record.ID, "resource": "SKILL.md",
		}), false)
		if loaded.Content != draftContent {
			t.Fatal("accepted draft archive is no longer readable")
		}
		if got := libraryToolPayload[domain.Problem](t, call(ungranted, tool, draft), true); got.Code != domain.Forbidden {
			t.Fatalf("implicit draft grant returned %s, want forbidden", got.Code)
		}
		delete(draft, "idempotency_key")
		if got := call(allowed, tool, draft); got.Error.Code != -32602 {
			t.Fatalf("write without idempotency key returned %d, want -32602", got.Error.Code)
		}
	})
	t.Run("large_draft_receipt", func(t *testing.T) {
		const tool = "create_skill_draft"
		const name = "large-agent-draft"
		const description = "成员生成的大草稿"
		body := strings.Repeat("<", 200_000) + "\n"
		input := domain.ToolCreateSkillDraftInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "large-draft"},
			Name: name, Content: skillMarkdown(name, description) + body}
		first := call(allowed, tool, input)
		replay := call(allowed, tool, input)

		scope := fmt.Sprintf("?project_id=%s&channel_id=%s", origin.ProjectID, origin.ChannelID)
		const skillPath = "/api/v1/skills"
		page := libraryResponse[domain.Page[domain.SkillSnapshot]](t,
			libraryRequest(t, server, http.MethodGet, skillPath+scope+"&q="+name, "", "", nil), http.StatusOK)
		if len(page.Items) != 1 || page.NextCursor != "" {
			t.Fatalf("found %d drafts after create and replay, want one", len(page.Items))
		}
		detail := libraryResponse[domain.SkillSnapshot](t,
			libraryRequest(t, server, http.MethodGet, skillPath+"/"+string(page.Items[0].ID)+scope, "", "", nil), http.StatusOK)
		if detail.ID == "" || len(detail.ContentSHA256) != sha256.Size*2 || detail.Name != name || detail.Description != description ||
			detail.Source != domain.ProjectDraftSkill || detail.ProjectID != origin.ProjectID || detail.ChannelID != origin.ChannelID ||
			detail.Content != "# "+description+"\n"+body {
			t.Fatal("stored draft did not preserve the body, fingerprint, metadata or bound scope")
		}
		fullResult, err := json.Marshal(detail)
		if err != nil {
			t.Fatal(err)
		}
		if len(fullResult) <= httpapi.MaxJSONBodyBytes {
			t.Fatalf("full draft response is %d bytes, want over %d", len(fullResult), httpapi.MaxJSONBodyBytes)
		}
		t.Logf("SKILL.md is %d bytes, full result is %d bytes and the MCP limit is %d bytes", len(input.Content), len(fullResult), httpapi.MaxJSONBodyBytes)
		want := detail
		want.Content = ""
		checkReceipt := func(t *testing.T, reply libraryRPCResult) {
			t.Helper()
			receipt := libraryToolPayload[domain.SkillSnapshot](t, reply, false)
			if !reflect.DeepEqual(receipt, want) {
				t.Fatal("draft receipt did not match the stored draft metadata and fingerprint")
			}
		}
		t.Run("create_and_replay", func(t *testing.T) {
			if first.Error.Code != 0 || replay.Error.Code != 0 {
				t.Fatalf("draft exists once but create RPC code is %d and same-key replay RPC code is %d, want both successful", first.Error.Code, replay.Error.Code)
			}
			checkReceipt(t, first)
			checkReceipt(t, replay)
			if first.Result.Content[0].Text != replay.Result.Content[0].Text {
				t.Fatal("same-key replay changed the draft receipt")
			}
			t.Logf("create and replay returned the same %d-byte receipt for one draft", len(first.Result.Content[0].Text))
		})

		identity, err := f.s.AuthenticateMember(f.ctx, allowed)
		if err != nil {
			t.Fatal(err)
		}
		t.Run("legacy_replay", func(t *testing.T) {
			legacy := input
			legacy.IdempotencyKey = "legacy-large-draft"
			payload, err := json.Marshal(legacy)
			if err != nil {
				t.Fatal(err)
			}
			record := domain.IdempotencyRecord{Operation: "mcp:" + tool, ActorID: identity.MemberID, ScopeID: identity.TurnID,
				Key: legacy.IdempotencyKey, PayloadSHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), Result: fullResult, CreatedAt: detail.CreatedAt}
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				if _, err := tx.ReserveIdempotency(record); err != nil {
					return err
				}
				return tx.CompleteIdempotency(record)
			}); err != nil {
				t.Fatal(err)
			}
			checkReceipt(t, call(allowed, tool, legacy))
		})
		value, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{Name: domain.ToolLoadSkill,
			Input: domain.ToolLoadSkillInput{SnapshotID: detail.ID, Resource: "SKILL.md"}})
		if err != nil {
			t.Fatal(err)
		}
		if loaded, ok := value.(domain.ToolLoadSkillResult); !ok || loaded.Content != input.Content {
			t.Fatal("load_skill did not read the original SKILL.md bytes from the archive")
		}
	})
	t.Run("sealed parameters", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args map[string]any
		}{{"search_project_experiences", map[string]any{"query": "csv"}},
			{"record_project_experience", original}, {"create_skill_draft", draft}} {
			for _, field := range []string{"project_id", "channel_id", "thread_id", "member_id", "grants", "promote_from"} {
				fake := make(map[string]any, len(tc.args)+1)
				for k, v := range tc.args {
					fake[k] = v
				}
				if tc.name != "search_project_experiences" {
					fake["idempotency_key"] = "forged"
				}
				fake[field] = "forged"
				if got := call(allowed, tc.name, fake); got.Error.Code != -32602 {
					t.Fatalf("%s accepted overridden %s", tc.name, field)
				}
			}
		}
	})
}

func libraryFileHashes(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = fmt.Sprintf("%x", sha256.Sum256(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

type libraryRPCResult struct {
	Result struct {
		Content []struct{ Text string }
		IsError bool
	}
	Error struct{ Code int }
}

func libraryToolPayload[T any](t *testing.T, response libraryRPCResult, failed bool) T {
	t.Helper()
	var result T
	if response.Error.Code != 0 || response.Result.IsError != failed || len(response.Result.Content) != 1 {
		t.Fatalf("MCP returned RPC code %d and isError=%t, want payload with isError=%t", response.Error.Code, response.Result.IsError, failed)
	}
	if err := json.Unmarshal([]byte(response.Result.Content[0].Text), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestLibraryAPISharesSelectedExperienceWithChannelMember(t *testing.T) {
	f := newFixture(t)
	server, path := libraryAPI(t, f), experiencePath(f)
	origin, confirmation := experienceMessages(t, f)
	unrelated := storedVerificationSource(t, f, domain.MessageInput{Content: "同频道的日常交流。"}, key("unrelated history"))
	selected := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "shared", "", experienceInput(origin, confirmation, "要交接的旧版结论")), 201)
	active := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "active", "", experienceInput(origin, confirmation, "仍可使用的结论")), 201)
	retirement := storedVerificationSource(t, f, domain.MessageInput{Content: "决定：旧版结论已停用。", ReplyToMessageID: origin.ID}, key("retirement"))
	libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path+"/"+string(selected.ID)+"/retire", "retire", "",
		domain.RetireExperienceInput{RetirementMessageID: retirement.ID}), 200)
	member := f.member(t, "接手人", domain.Permanent)
	outside := f
	outside.scope = f.fixtureChannel(t, "其他频道", "other channel")
	other := storedVerificationSource(t, outside, domain.MessageInput{Content: "来自其他频道的原话。"}, key("other channel message"))
	ready, release := make(chan struct{}, 1), make(chan struct{}, 1)
	t.Cleanup(func() { close(release) })
	f.p.run = func(ctx context.Context, req domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := events(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		ready <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "native", AcceptedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	share := fmt.Sprintf("%s/%s/share", path, selected.ID)
	body := func(channel domain.ID) map[string]domain.ID {
		return map[string]domain.ID{"channel_id": channel, "recipient_member_id": member.ID}
	}
	response := libraryRequest(t, server, "POST", share, "share", "", body(f.scope.ChannelID))
	if response.Code != 201 {
		t.Fatalf("share selected experience returned HTTP %d, want 201", response.Code)
	}
	result := libraryResponse[domain.MessageResult](t, response, 201)
	replay := libraryResponse[domain.MessageResult](t, libraryRequest(t, server, "POST", share, "share", "", body(f.scope.ChannelID)), 201)
	if len(result.Deliveries) != 1 || result.Deliveries[0].RecipientMemberID != member.ID || result.Message.ChannelID != f.scope.ChannelID ||
		replay.Message.ID != result.Message.ID {
		t.Fatal("share did not produce exactly one durable, targeted delivery")
	}
	foreign := libraryRequest(t, server, "POST", share, "foreign", "", body(outside.scope.ChannelID))
	if foreign.Code != 403 {
		t.Fatalf("foreign channel share returned HTTP %d, want 403", foreign.Code)
	}
	promptExperiences := func(req domain.RunRequest) []domain.ProjectExperience {
		t.Helper()
		var packet struct {
			ContextState struct {
				Experience []domain.ProjectExperience `json:"experience"`
			} `json:"context_state"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		return packet.ContextState.Experience
	}
	run := nextRun(t, f.p)
	shared := promptExperiences(run)
	if len(shared) != 2 || shared[0].ID != selected.ID || shared[1].ID != active.ID ||
		shared[0].Retirement == nil || shared[0].Retirement.RetirementMessageID != retirement.ID {
		t.Fatalf("shared prompt did not lead with the selected retired experience and keep active channel experience: %+v", shared)
	}
	if strings.Contains(run.Prompt, other.Content) {
		t.Fatal("shared prompt disclosed text from another channel")
	}
	select {
	case <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("share run did not expose an active MCP identity")
	}
	read := func(id domain.ID) domain.Page[domain.Message] {
		t.Helper()
		response := libraryResponse[libraryRPCResult](t, libraryRequest(t, server, "POST", domain.MemberMCPPath, "", run.MCPToken, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "read_history", "arguments": map[string]any{"message_id": id}},
		}), 200)
		return libraryToolPayload[domain.Page[domain.Message]](t, response, false)
	}
	if page := read(retirement.ID); len(page.Items) != 1 || page.Items[0].ID != retirement.ID {
		t.Fatal("shared retirement message could not be verified by exact ID")
	}
	if page := read(unrelated.ID); len(page.Items) != 1 || page.Items[0].ID != unrelated.ID {
		t.Fatal("ordinary same-channel history cannot be read during targeted sharing")
	}
	if page := read(other.ID); len(page.Items) != 0 {
		t.Fatal("share granted access to another channel")
	}
	release <- struct{}{}
	f.message(t, domain.MessageInput{Content: "请核对本频道的结论。",
		RecipientMemberIDs: []domain.ID{member.ID}}, key("ordinary reply"))
	ordinary := nextRun(t, f.p)
	ordinaryItems := promptExperiences(ordinary)
	if len(ordinaryItems) != 1 || ordinaryItems[0].ID != active.ID || ordinary.NativeSessionID != "" {
		t.Fatalf("ordinary run did not rebuild its context with only active channel experience: %+v", ordinaryItems)
	}
}
