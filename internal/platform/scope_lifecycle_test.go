package platform_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestProjectChannelLifecycleHTTP(t *testing.T) {
	f := newFixture(t)
	service := libraryAPI(t, f)
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	channel := project + "/channels/" + string(f.scope.ChannelID)
	call := func(method, path, key string, payload any, status int) string {
		t.Helper()
		response := libraryRequest(t, service, method, path, key, "", payload)
		if response.Code != status {
			t.Fatalf("%s %s status %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		return response.Body.String()
	}
	patch := func(path, key string, payload any, status int) string {
		t.Helper()
		return call(http.MethodPatch, path, key, payload, status)
	}
	msg := domain.MessageInput{Content: "历史依然可查"}
	call(http.MethodPost, channel+"/messages", "old-message", msg, http.StatusCreated)
	updated := patch(project, "edit-project", map[string]any{"name": "  改名项目  ", "description": "项目描述"}, http.StatusOK)
	if strings.Contains(updated, "  改名项目  ") || !strings.Contains(updated, "项目描述") {
		t.Fatalf("project edit: %s", updated)
	}
	patch(channel, "edit-channel", map[string]any{"name": "改名频道", "description": "频道描述"}, http.StatusOK)
	body := map[string]bool{"archived": true}
	archived := patch(channel, "archive-channel", body, http.StatusOK)
	if !strings.Contains(archived, "archived_at") || patch(channel, "archive-channel", body, http.StatusOK) != archived {
		t.Fatalf("archive did not preserve the original receipt: %s", archived)
	}
	if history := call(http.MethodGet, channel+"/messages", "", nil, http.StatusOK); !strings.Contains(history, "历史依然可查") {
		t.Fatalf("missing retained history: %s", history)
	}
	if rejected := call(http.MethodPost, channel+"/messages", "archived-post", msg, http.StatusConflict); !strings.Contains(rejected, "已归档") {
		t.Fatalf("missing readable archive error: %s", rejected)
	}
	call(http.MethodPost, channel+"/messages", "archived-route", map[string]string{"content": "请运行新任务"}, http.StatusConflict)
	call(http.MethodPost, channel+"/tasks", "archived-task", map[string]string{"title": "任务", "requirement": "确认"}, http.StatusConflict)
	patch(project, "archive-project", body, http.StatusOK)
	call(http.MethodPost, project+"/channels", "archived-channel-create", map[string]string{"name": "新频道"}, http.StatusConflict)
	patch(channel, "restore-while-project-archived", map[string]bool{"archived": false}, http.StatusConflict)
	patch(project, "restore-project", map[string]bool{"archived": false}, http.StatusOK)
	stillArchived := call(http.MethodGet, channel, "", nil, http.StatusOK)
	if !strings.Contains(stillArchived, "archived_at") {
		t.Fatalf("restoring the project restored an independently archived channel: %s", stillArchived)
	}
	patch(channel, "restore-channel", map[string]bool{"archived": false}, http.StatusOK)
	call(http.MethodPost, channel+"/messages", "resumed-post", domain.MessageInput{Content: "恢复后发言"}, http.StatusCreated)
	audit, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer audit.Close()
	var edits, archives, restores, changedNames int
	err = audit.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE event_type LIKE '%_edited'),
		count(*) FILTER (WHERE event_type LIKE '%_archived'),
		count(*) FILTER (WHERE event_type LIKE '%_restored'),
		count(*) FILTER (WHERE json_extract(payload_json,'$.after.name') IN ('改名项目','改名频道'))
		FROM audit_events WHERE project_id=? AND actor_id=? AND entity_type IN ('project','channel')`, f.scope.ProjectID, domain.LocalUser).
		Scan(&edits, &archives, &restores, &changedNames)
	if err != nil || edits != 2 || archives != 2 || restores != 2 || changedNames != 6 {
		t.Fatalf("audit edits=%d archives=%d restores=%d names=%d: %v", edits, archives, restores, changedNames, err)
	}
}

func TestScopeArchiveRejectsActiveRunAndLeavesSiblingAvailable(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "运行成员", domain.Permanent)
	sibling, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "独立频道"}, key("sibling"))
	if err != nil {
		t.Fatal(err)
	}
	running, finish := make(chan struct{}), make(chan struct{})
	defer close(finish)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "scope-test"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		close(running)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, NativeSessionID: "scope-test"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "运行中", RecipientMemberIDs: []domain.ID{member.ID}}, key("running"))
	select {
	case <-running:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture run never entered the active state")
	}
	service := libraryAPI(t, f)
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	archive := map[string]bool{"archived": true}
	for _, path := range []string{project, project + "/channels/" + string(f.scope.ChannelID)} {
		resp := libraryRequest(t, service, http.MethodPatch, path, "deny-active", "", archive)
		if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "活跃运行") {
			t.Fatalf("active archive: HTTP %d %s", resp.Code, resp.Body)
		}
	}
	resp := libraryRequest(t, service, http.MethodPatch, project+"/channels/"+string(sibling.ID), "archive-sibling", "", archive)
	if resp.Code != http.StatusOK {
		t.Fatalf("unrelated channel archive: HTTP %d %s", resp.Code, resp.Body)
	}
}

func TestScopeArchivePreservesUnreconciledWorktreeApplication(t *testing.T) {
	f := newFixture(t)
	record := func(state domain.WorktreeApplicationState) {
		t.Helper()
		err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.InsertAudit(domain.AuditEvent{ID: domain.ID(state), Scope: f.scope, ActorID: domain.LocalUser,
				Type: "worktree_application", EntityType: "worktree", EntityID: "attempt", CreatedAt: time.Now().UTC(),
				Payload: []byte(`{"state":"` + string(state) + `"}`)})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	record(domain.WorktreeApplicationConfirmed)
	h := sliceRoutes(t, f)
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	channel := channelAPI(f.scope)
	body := map[string]bool{"archived": true}
	sliceRequest(t, h, http.MethodPatch, project, body, "deny-unsettled-project", http.StatusConflict, nil)
	sliceRequest(t, h, http.MethodPatch, channel, body, "deny-unsettled-channel", http.StatusConflict, nil)
	record(domain.WorktreeApplicationApplied)
	sliceRequest(t, h, http.MethodPatch, channel, body, "archive-settled-channel", http.StatusOK, nil)
}

func TestInheritedScopeArchiveSuspendsPendingWakeup(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "待派工成员", domain.Permanent)
	f.routedMessage(t, domain.MessageInput{Content: "待发送", RecipientMemberIDs: []domain.ID{member.ID}}, key("prepare wakeup"), fixtureRouteSpec{})
	wakeups := func() []domain.Wakeup {
		t.Helper()
		var rows []domain.Wakeup
		err := f.db.View(f.ctx, func(tx domain.Reader) error {
			var err error
			rows, err = tx.WakeupQueue(10, domain.Wakeup{})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	first := wakeups()
	if len(first) != 1 {
		t.Fatalf("expected one scheduled wakeup, got %v", first)
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive project with queue")); err != nil {
		t.Fatal(err)
	}
	if rows := wakeups(); len(rows) != 0 {
		t.Fatalf("archived channel is still dispatchable: %v", rows)
	}
	archived = false
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("restore project with queue")); err != nil {
		t.Fatal(err)
	}
	rows := wakeups()
	if len(rows) != 1 || rows[0].ID != first[0].ID {
		t.Fatalf("restore did not preserve pending wakeup %q: %v", first[0].ID, rows)
	}
}

func TestChannelAdministratorCreationTransferAndRecovery(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "受限", Role: "写入", ProviderID: "test", PermissionRequirements: []domain.GrantScope{domain.ReadWrite}}, key("restricted preset")); err != nil {
		t.Fatal(err)
	}
	noCandidate := f.fixtureChannel(t, "暂无人选", "empty channel")
	if c, err := f.s.Channel(f.ctx, noCandidate); err != nil || c.DefaultChatMemberID != "" {
		t.Fatalf("不应授予受限预设管理权 %+v %v", c, err)
	}
	preset, err := f.s.SaveProfile(f.ctx, "", domain.ProfileInput{Name: "协调", Role: "讨论", ProviderID: "test"}, key("usable preset"))
	if err != nil {
		t.Fatal(err)
	}
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "新项目", CreateDefaultChannel: true}, key("create project with channel"))
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []domain.Scope{{ProjectID: project.ID, ChannelID: project.DefaultChannelID}, f.fixtureChannel(t, "独立频道", "independent channel")} {
		c, err := f.s.Channel(f.ctx, scope)
		if err != nil || c.DefaultChatMemberID == "" {
			t.Fatalf("缺少管理员 %+v %v", c, err)
		}
		p, err := f.s.Policy(f.ctx, scope)
		if err != nil || p.CoordinatorMemberID != c.DefaultChatMemberID || p.ID != "" || p.Enabled {
			t.Fatalf("身份或授权不符 %+v %v", p, err)
		}
		members, err := f.s.Members(f.ctx, scope, domain.PageQuery{})
		if err != nil || len(members.Items) != 1 || members.Items[0].ID != c.DefaultChatMemberID || members.Items[0].ProfileID != preset.ID {
			t.Fatalf("预设未复用 %+v %v", members, err)
		}
		grants, err := f.s.Grants(f.ctx, scope, domain.PageQuery{})
		if err != nil || len(grants.Items) != 0 {
			t.Fatalf("管理权附带目录授权 %+v %v", grants, err)
		}
	}
	f.scope = noCandidate
	a, b := f.member(t, "首位可用成员", domain.Permanent), f.member(t, "另一位可用成员", domain.Permanent)
	verify := func(want domain.ID) {
		t.Helper()
		c, err := f.s.Channel(f.ctx, f.scope)
		if err != nil || c.DefaultChatMemberID != want {
			t.Fatalf("默认接话人 %+v %v", c, err)
		}
		p, err := f.s.Policy(f.ctx, f.scope)
		if err != nil || p.CoordinatorMemberID != want {
			t.Fatalf("管理员 %+v %v", p, err)
		}
	}
	verify(a.ID)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{CoordinatorMemberID: a.ID}, key("existing policy")); err != nil {
		t.Fatal(err)
	}
	setChatDefault(t, f, b.ID, "elect")
	verify(b.ID)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{CoordinatorMemberID: a.ID}, key("stale policy")); !errors.Is(err, domain.Conflict) {
		t.Fatal(err)
	}
	empty := domain.ID("")
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &empty}, key("clear")); !errors.Is(err, domain.Invalid) {
		t.Fatal(err)
	}
	verify(b.ID)
	archived := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &a.ID}, key("archived change")); !errors.Is(err, domain.Conflict) {
		t.Fatal(err)
	}
	archived = false
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("restore")); err != nil {
		t.Fatal(err)
	}
	verify(b.ID)
	if _, err := f.s.LeaveMember(f.ctx, f.scope, b.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	verify(a.ID)
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &b.ID}, key("left")); !errors.Is(err, domain.Invalid) {
		t.Fatal(err)
	}
	if _, err := f.s.SaveMember(f.ctx, f.scope, a.ID, domain.MemberInput{Name: a.Name, ProviderID: "gone"}, key("offline")); err != nil {
		t.Fatal(err)
	}
	verify("")
	d := f.member(t, "恢复", domain.Permanent)
	verify(d.ID)
}

func TestChannelAdministratorConcurrentChangesKeepAssignments(t *testing.T) {
	f := collaborationSetup(t, false)
	run := f.next(t)
	defer close(run.release)
	prior, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || prior.Assignment == nil || prior.Assignment.MemberID != f.owner.ID {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for _, member := range []domain.Member{f.child, f.owner} {
		go func() {
			_, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &member.ID}, key("choose "+member.Name))
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	c, err := f.s.Channel(f.ctx, f.scope)
	if err != nil || (c.DefaultChatMemberID != f.child.ID && c.DefaultChatMemberID != f.owner.ID) {
		t.Fatalf("改选后身份 %+v %v", c, err)
	}
	p, err := f.s.Policy(f.ctx, f.scope)
	if err != nil || p.CoordinatorMemberID != c.DefaultChatMemberID || p.Revision != prior.Mandate.PolicyRevision {
		t.Fatalf("改选后策略 %+v %v", p, err)
	}
	current, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || current.Assignment == nil || current.Assignment.ID != prior.Assignment.ID || current.Assignment.MemberID != f.owner.ID || current.Mandate.ID != prior.Mandate.ID {
		t.Fatalf("管理员改选影响现有分派 %+v %v", current, err)
	}
}

func TestChannelAdministratorHasNoWorkerPreferenceOrExemption(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	admin, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "只有发言工具", ProviderID: "test", Tools: []domain.ToolName{domain.ToolSendMessage}}, key("speaker"))
	if err != nil {
		t.Fatal(err)
	}
	offline, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "不可用", ProviderID: "gone"}, key("offline"))
	if err != nil {
		t.Fatal(err)
	}
	worker := f.member(t, "执行成员", domain.Permanent)
	in := domain.PolicyInput{Enabled: true, AllowPreparation: true, AllowAutoText: true, CoordinatorMemberID: admin.ID}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, in, key("allow text")); err != nil {
		t.Fatal(err)
	}
	check := func(member, want domain.ID) {
		t.Helper()
		got, err := f.s.PreviewPolicy(f.ctx, f.scope, domain.PolicyPreviewInput{Operation: domain.TextWork, MemberID: member})
		if err != nil || got.Eligible != (want != "") || got.MemberID != want || (!got.Eligible && got.Reason == "") {
			t.Fatalf("预览 %+v %v", got, err)
		}
	}
	check("", "")
	check(admin.ID, admin.ID)
	check(worker.ID, worker.ID)
	check(offline.ID, "")
	second := f.member(t, "复核成员", domain.Permanent)
	setChatDefault(t, f, worker.ID, "change")
	check("", "")
	check(second.ID, second.ID)
	in.CoordinatorMemberID = ""
	in.AllowedWorkerIDs = []domain.ID{second.ID}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, in, key("restrict")); err != nil {
		t.Fatal(err)
	}
	check(worker.ID, "")
	check("", second.ID)
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &worker.ID}, key("bypass")); !errors.Is(err, domain.Invalid) {
		t.Fatal(err)
	}
}

func TestChannelAdministratorProposesWorkForEligibleMembers(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		explicit, offline, write bool
	}{
		{name: "仅有建任务工具"},
		{name: "用户指名受限成员", explicit: true},
		{name: "用户指名的成员运行器失效", explicit: true, offline: true},
		{name: "只有队友有目标目录授权", write: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), t.TempDir())
			admin, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "接话人", ProviderID: "test", Tools: []domain.ToolName{domain.ToolCreateTask}}, key("proposer"))
			if err != nil {
				t.Fatal(err)
			}
			worker := f.member(t, "获准成员", domain.Permanent)
			setChatDefault(t, f, admin.ID, "choose")
			ready := budgetedDiscussionProvider(f)
			in := domain.MessageInput{Content: "请开始执行 CSV 核对，验收保留表头"}
			input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "proposal"}, Title: "核对 CSV", RequirementQuote: "保留表头"}
			if tc.explicit {
				in.RecipientMemberIDs = []domain.ID{admin.ID}
			}
			if tc.write {
				project, err := f.s.Project(f.ctx, f.scope.ProjectID)
				if err != nil {
					t.Fatal(err)
				}
				grantDirectoryForRoute(t, f, worker.ID, project.RootPath, "approved worker")
				in.Content = "允许本次写入当前项目目录，核对 CSV。验收保留表头"
				input.WorkspaceNeed = domain.WorkspaceWrite
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			msg := f.message(t, in, key("request"))
			actor := takeBudgetedDiscussionRuns(t, ready, f.scope, admin)[admin.ID]
			if tc.offline {
				edited := admin.MemberInput
				edited.ProviderID = "gone"
				if _, err := f.s.SaveMember(f.ctx, f.scope, admin.ID, edited, key("unavailable")); err != nil {
					t.Fatal(err)
				}
			}
			input.SourceMessageID = msg.Message.ID
			result, err := f.s.CallMemberTool(f.ctx, actor.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: input, PayloadSHA256: key("propose").PayloadSHA256})
			actor.finish <- ""
			if tc.offline {
				if !errors.Is(err, domain.Forbidden) {
					t.Fatalf("失效成员不应继续派工 %v", err)
				}
				tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
				if err != nil || len(tasks.Items) != 0 {
					t.Fatalf("不应改派其他人 %+v %v", tasks, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			received := result.(domain.MessageResult)
			want := admin.ID
			if tc.write {
				want = worker.ID
			}
			task := received.Task
			if task == nil || task.AssigneeMemberID != want {
				t.Fatalf("错误分派 %+v，待决 %+v", task, received.Decision)
			}
			details, err := f.s.Task(f.ctx, f.scope, task.ID)
			if err != nil || details.Assignment == nil || details.Assignment.MemberID != want || details.Mandate == nil || details.Mandate.AssigneeMemberID != want {
				t.Fatalf("分派与授权不符 %+v %v", details, err)
			}
		})
	}
}

func TestChannelAuthorizationRechecksWorkerCapability(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "原执行成员", domain.Permanent)
	result := f.routedMessage(t, domain.MessageInput{Content: "请写一份报告"}, key("request"), fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "写一份报告", SpeakerNames: []string{worker.Name}})
	if result.Decision == nil || result.Decision.Question.RequestedTask == nil || result.Decision.Question.RequestedTask.AssigneeMemberID != worker.ID {
		t.Fatalf("未生成待决 %+v", result)
	}
	edited := worker.MemberInput
	edited.ProviderID = "gone"
	if _, err := f.s.SaveMember(f.ctx, f.scope, worker.ID, edited, key("provider offline")); err != nil {
		t.Fatal(err)
	}
	option := 0
	if _, err := f.s.AnswerDecision(f.ctx, result.Decision.ID, domain.AnswerInput{Version: result.Decision.Version, OptionIndex: &option}, key("stale approval")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("已失效负责人仍可接单 %v", err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Fatalf("拒绝后遗留任务 %+v %v", tasks, err)
	}
}

func channelHandoverRequest(t *testing.T, f collaborationFixture) domain.Decision {
	t.Helper()
	request := f.message(t, domain.MessageInput{TaskID: f.task.ID, Content: "请你接管", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("handoff"))
	routeMessage(t, f.fixture, request.Message.ID, domain.MessageRouteClarification)
	page, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].Kind != domain.HandoverDecision {
		t.Fatalf("交接待决 %+v %v", page, err)
	}
	return page.Items[0]
}

func TestChannelHandoverPreservesToolRestrictions(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	edited := f.child.MemberInput
	edited.Tools = []domain.ToolName{domain.ToolListMembers}
	if _, err := f.s.SaveMember(f.ctx, f.scope, f.child.ID, edited, key("limit tools")); err != nil {
		t.Fatal(err)
	}
	d := channelHandoverRequest(t, f)
	choice := 0
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &choice}, key("accept")); err != nil {
		t.Fatal(err)
	}
	owner.outcome <- domain.RunSucceeded
	run := f.next(t)
	defer close(run.release)
	if run.identity.MemberID != f.child.ID || run.identity.TaskID != f.task.ID || run.identity.AssignmentID == d.AssignmentID {
		t.Fatal("未由接手成员按新分派执行原任务")
	}
	if _, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolListMembers, Input: domain.ToolPage{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolReadHistory, Input: domain.ToolReadHistoryInput{}}); err != nil {
		t.Fatal("接手成员无法检索频道原话", err)
	}
	if _, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolReadTaskProgress, Input: domain.ToolReadTaskProgressInput{TaskID: f.task.ID}}); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("接手后不得调用未授权工具 %v", err)
	}
}

func TestChannelHandoverRechecksWorkerCapability(t *testing.T) {
	f := collaborationSetup(t, false)
	run := f.next(t)
	defer close(run.release)
	d := channelHandoverRequest(t, f)
	edited := f.child.MemberInput
	edited.ProviderID = "gone"
	if _, err := f.s.SaveMember(f.ctx, f.scope, f.child.ID, edited, key("provider offline")); err != nil {
		t.Fatal(err)
	}
	choice := 0
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &choice}, key("accept")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("不应交接给运行器不可用的成员 %v", err)
	}
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Assignment == nil || task.Assignment.MemberID != f.owner.ID || task.Assignment.ID != d.AssignmentID {
		t.Fatalf("交接拒绝后原负责人变化 %+v %v", task.Assignment, err)
	}
}

func TestChannelAdministratorProposesAndApprovesWorkWithoutModelRouting(t *testing.T) {
	var calls atomic.Int32
	f := newFixtureWithRouter(t, testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
		calls.Add(1)
		return routeproposal.Proposal{}, domain.Unavailable
	}), "")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "原频道授权", CreateDefaultChannel: true}, key("new project"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}
	admin, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "接话人", ProviderID: "test", Tools: []domain.ToolName{domain.ToolCreateTask}}, key("proposer"))
	if err != nil {
		t.Fatal(err)
	}
	f.member(t, "另一位成员", domain.Permanent)
	c, err := f.s.Channel(f.ctx, f.scope)
	if err != nil || c.DefaultChatMemberID != admin.ID {
		t.Fatalf("未自动设置默认接话人 %+v %v", c, err)
	}
	sent := f.message(t, domain.MessageInput{Content: "请整理导出说明，验收需保留表头"}, key("request"))
	turn := takeBudgetedDiscussionRuns(t, ready, f.scope, admin)[admin.ID]
	input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "proposal"}, SourceMessageID: sent.Message.ID, Title: "整理导出说明", RequirementQuote: "保留表头"}
	for _, invalid := range []struct {
		quote string
		id    domain.ID
		want  domain.Code
	}{
		{quote: "自行增加的要求", want: domain.PreconditionFailed},
		{id: sent.Message.ID, want: domain.Invalid},
	} {
		bad := input
		bad.RequirementQuote, bad.RequirementMessageID = invalid.quote, invalid.id
		bad.IdempotencyKey = "invalid-" + string(bad.RequirementMessageID)
		_, err := f.s.CallMemberTool(f.ctx, turn.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: bad, PayloadSHA256: key(bad.IdempotencyKey).PayloadSHA256})
		if !errors.Is(err, invalid.want) {
			t.Fatalf("未拒绝无原话的补充要求 %v，应为 %v", err, invalid.want)
		}
	}
	raw, err := f.s.CallMemberTool(f.ctx, turn.id, domain.MemberCall{Name: domain.ToolCreateTask, Input: input, PayloadSHA256: key("proposal").PayloadSHA256})
	if err != nil {
		t.Fatal(err)
	}
	turn.finish <- ""
	proposal := raw.(domain.MessageResult)
	d := proposal.Decision
	if proposal.Task != nil || d == nil || d.SourceMessageID != sent.Message.ID || d.Question.Action != domain.AuthorizeWork || d.Question.RequestedTask == nil || d.Question.RequestedTask.AssigneeMemberID != admin.ID || d.Question.RequestedTask.Requirement != "保留表头" {
		t.Fatalf("提议未绑定原话、补充要求和可执行成员 %+v", d)
	}
	if tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(tasks.Items) != 0 {
		t.Fatalf("用户批准前已开工 %+v %v", tasks, err)
	}
	choice := 0
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &choice}, key("authorize")); err != nil {
		t.Fatal(err)
	}
	select {
	case run := <-ready:
		run.finish <- ""
		if run.id.MemberID != admin.ID || run.id.TaskID == "" || run.id.AttemptID == "" || calls.Load() != 0 {
			t.Fatalf("工作分派错误，成员 %q，任务 %q，调用选人 %d", run.id.MemberID, run.id.TaskID, calls.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("批准后没有启动任务")
	}
}
