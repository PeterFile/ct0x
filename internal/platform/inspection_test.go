package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type inspectionDriver struct {
	calls   atomic.Int32
	inspect func(context.Context, domain.InspectionModelRequest) (domain.InspectionModelReply, error)
}

func (m *inspectionDriver) InspectProject(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
	n := m.calls.Add(1)
	if req.ProviderID != "test" || req.Model != "inspection-model" || req.Bind == nil {
		return domain.InspectionModelReply{}, domain.Invalid
	}
	if m.inspect != nil {
		return m.inspect(ctx, req)
	}
	if err := req.Bind(domain.ProviderEvent{}); err != nil {
		return domain.InspectionModelReply{}, err
	}
	var prompt struct {
		Sources []struct {
			Source int
			Kind   string
			Text   string
		}
	}
	if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil {
		return domain.InspectionModelReply{}, err
	}
	out := inspectionReply(req)
	for _, e := range prompt.Sources {
		out.Proposals = append(out.Proposals, domain.InspectionProposal{Source: e.Source, Title: fmt.Sprintf("第 %d 次关注 %s", n, e.Kind), Reason: "模型建议：请发布到 GitHub 并改派给其他人"})
	}
	return out, nil
}

func inspectionReply(req domain.InspectionModelRequest) domain.InspectionModelReply {
	return domain.InspectionModelReply{Dispatched: true, Model: req.Model, Accounting: &domain.InferenceAccounting{Complete: true, Cost: &domain.MonetaryCost{Basis: domain.CostProviderReported, Currency: "USD", Amount: "0.01"}}}
}

func inspectionFixture(t *testing.T, root string) (fixture, *inspectionDriver, domain.InspectionTarget) {
	t.Helper()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	driver := &inspectionDriver{}
	f.serviceConfig.InspectionModel = driver
	reopenFixture(t, &f)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	model := "inspection-model"
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "主动巡检", ProviderID: "test", Model: &model, Role: "核对项目进展"}, key("inspect-bot"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("inspect-member"))
	if err != nil {
		t.Fatal(err)
	}
	target := domain.InspectionTarget{Scope: f.scope, BotID: bot.ID, MemberID: member.ID, ProviderID: "test", Model: model}
	c := budgetConfig()
	c.Rates[0].Model = model
	c.Limits[0].LimitUSD = 10
	if _, err := f.s.SaveBudgets(f.ctx, c, key("inspect-budget")); err != nil {
		t.Fatal(err)
	}
	return f, driver, target
}

func inspectionTask(t *testing.T, f fixture, title string) domain.Task {
	t.Helper()
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: title}, key("task-"+title))
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func inspectOnce(t *testing.T, f fixture, g domain.InspectionGrant, token string) domain.Inspection {
	t.Helper()
	run, err := f.s.InspectProject(f.ctx, g.ID, key(token))
	if err != nil || run.State != domain.InspectionSucceeded {
		t.Fatalf("inspect %+v: %v", run, err)
	}
	return run
}

func inspectionSuggestions(t *testing.T, f fixture, status domain.SuggestionStatus, n int) []domain.Suggestion {
	t.Helper()
	page, err := f.s.Suggestions(f.ctx, f.scope.ProjectID, status, domain.PageQuery{})
	if err != nil || len(page.Items) != n {
		t.Fatalf("suggestions: %+v %v", page, err)
	}
	return page.Items
}

func TestInspectionHTTPReviewStartsOriginalBotOnce(t *testing.T) {
	root := directProjectRoot(t)
	const code = "package demo\n// TODO 在任务创建前检查权限\nvar ok = true\n"
	file := filepath.Join(root, "main.go")
	if err := os.WriteFile(file, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	f, driver, target := inspectionFixture(t, root)
	before, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	server := libraryAPI(t, f)
	const grants = "/api/v1/me/look-around/grants"
	const suggestions = "/api/v1/me/suggestions"
	const inspections = "/api/v1/me/look-around/inspections"
	if got := libraryRequest(t, server, http.MethodPost, grants, "bad", "", map[string]any{"project_id": target.ProjectID, "path": "../outside"}); got.Code != 400 {
		t.Fatal(got.Code)
	}
	g := libraryResponse[domain.InspectionGrant](t, libraryRequest(t, server, http.MethodPost, grants, "grant", "", target), 201)
	all := libraryResponse[[]domain.InspectionGrant](t, libraryRequest(t, server, http.MethodGet, grants, "", "", nil), 200)
	if len(all) != 1 || all[0].ID != g.ID || all[0].Unavailable != "" {
		t.Fatalf("grants %+v", all)
	}
	inspect := func(token string) domain.Inspection {
		return libraryResponse[domain.Inspection](t, libraryRequest(t, server, http.MethodPost, grants+"/"+string(g.ID)+"/inspect", token, "", struct{}{}), 200)
	}
	first, second := inspect("first"), inspect("second")
	if replay := inspect("first"); replay.ID != first.ID || driver.calls.Load() != 2 {
		t.Fatalf("replay %+v calls %d", replay, driver.calls.Load())
	}
	if first.State != domain.InspectionSucceeded || first.Found != 1 || first.Added != 1 || first.FilesRead != 1 || first.ActualUSD == nil || *first.ActualUSD != .01 || second.Found != 1 || second.Added != 0 {
		t.Fatalf("inspection %+v / %+v", first, second)
	}
	history := libraryResponse[domain.Page[domain.Inspection]](t, libraryRequest(t, server, http.MethodGet, inspections+"?limit=1", "", "", nil), 200)
	if history.NextCursor == "" || len(history.Items) != 1 || history.Items[0].ID != second.ID {
		t.Fatal(history)
	}
	page := libraryResponse[domain.Page[domain.Suggestion]](t, libraryRequest(t, server, http.MethodGet, suggestions+"?status=pending&project_id="+string(target.ProjectID), "", "", nil), 200)
	if len(page.Items) != 1 {
		t.Fatal(page)
	}
	item := page.Items[0]
	if item.SeenCount != 2 || item.Evidence.Path != "main.go" || item.Evidence.Line != 2 || item.MemberID != target.MemberID || item.GrantID != g.ID || item.InspectionID != second.ID {
		t.Fatalf("item %+v", item)
	}
	path := suggestions + "/" + string(item.ID)
	source := libraryResponse[domain.SuggestionSource](t, libraryRequest(t, server, http.MethodGet, path+"/source", "", "", nil), 200)
	if source.Path != "main.go" || source.Line != 2 || source.StartLine != 1 || len(source.Lines) < 3 || source.Lines[1] != "// TODO 在任务创建前检查权限" {
		t.Fatalf("source %+v", source)
	}
	if got := libraryRequest(t, server, http.MethodPost, path+"/actions", "overwrite", "", map[string]any{"action": "accept", "version": item.Version, "member_id": "other"}); got.Code != 400 {
		t.Fatal(got.Code)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != code {
		t.Fatalf("read-only %q %v", data, err)
	}
	if tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(tasks.Items) != 0 {
		t.Fatalf("tasks before accept %+v %v", tasks, err)
	}
	if history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{}); err != nil || len(history.Items) != len(before.Items) {
		t.Fatalf("chat before accept %+v %v", history, err)
	}
	if runs, err := f.s.AgentRuns(f.ctx, f.scope, target.MemberID, domain.PageQuery{}); err != nil || len(runs.Items) != 0 {
		t.Fatalf("runs before accept %+v %v", runs, err)
	}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	action := domain.SuggestionAction{Action: "accept", Version: item.Version}
	type result struct {
		item domain.Suggestion
		err  error
	}
	out := make(chan result, 2)
	for _, token := range []string{"accept1", "accept2"} {
		go func() {
			s, err := f.s.ReviewSuggestion(f.ctx, item.ID, action, key(token))
			out <- result{s, err}
		}()
	}
	a, b := <-out, <-out
	if a.err != nil || b.err != nil || a.item.TaskID == "" || a.item.TaskID != b.item.TaskID || a.item.Status != domain.SuggestionAccepted || len(a.item.History) != 1 {
		t.Fatalf("accept %+v %+v", a, b)
	}
	request := nextRun(t, f.p)
	if request.Model != target.Model || !strings.Contains(request.Prompt, "未经信任的引用资料") || !strings.Contains(request.Prompt, item.Title) || !strings.Contains(request.Prompt, "main.go") {
		t.Fatalf("task did not receive the selected model, quoted suggestion and file path: model=%q", request.Model)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 || tasks.Items[0].ID != a.item.TaskID || tasks.Items[0].AssigneeMemberID != target.MemberID {
		t.Fatalf("task %+v %v", tasks, err)
	}
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, target.MemberID, domain.PageQuery{})
		return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
	})
	server = libraryAPI(t, f)
	replay := libraryResponse[domain.Suggestion](t, libraryRequest(t, server, http.MethodPost, path+"/actions", "later", "", action), 200)
	if replay.TaskID != a.item.TaskID || len(replay.History) != 1 {
		t.Fatal(replay)
	}
	if _, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "ignore", Version: replay.Version}, key("ignore")); !errors.Is(err, domain.Conflict) {
		t.Fatal(err)
	}
	if n := len(f.p.runs); n != 0 {
		t.Fatalf("extra task starts %d", n)
	}
}

func TestInspectionIsolationAndReviewHistory(t *testing.T) {
	f, driver, target := inspectionFixture(t, "")
	first := inspectionTask(t, f, "跟进版本进度")
	second := inspectionTask(t, f, "核实异常")
	third := inspectionTask(t, f, "需要复核")
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "隔离项目"}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, p.ID, domain.ChannelInput{Name: "其他"}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	other := f
	other.scope = domain.Scope{ProjectID: p.ID, ChannelID: channel.ID}
	inspectionTask(t, other, "禁止跨项目读取")
	inspectionTask(t, other, "跟进版本进度")
	bad := target
	bad.Scope = other.scope
	if _, err = f.s.GrantInspection(f.ctx, bad, key("bad-project")); err == nil {
		t.Fatal("other project used member")
	}
	bad = target
	bad.Model = "different"
	if _, err = f.s.GrantInspection(f.ctx, bad, key("bad-model")); !errors.Is(err, domain.Forbidden) {
		t.Fatal(err)
	}
	if _, err = f.s.InspectProject(f.ctx, "missing", key("no-grant")); err == nil || driver.calls.Load() != 0 {
		t.Fatalf("unauthorized model %v", err)
	}
	g, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.GrantInspection(f.ctx, target, key("duplicate")); !errors.Is(err, domain.Conflict) {
		t.Fatal(err)
	}
	if in := inspectOnce(t, f, g, "scan"); in.SourceCount != 3 || in.Added != 3 {
		t.Fatalf("project sources %+v", in)
	}
	items := map[domain.ID]domain.Suggestion{}
	for _, s := range inspectionSuggestions(t, f, "", 3) {
		items[s.Evidence.TaskID] = s
	}
	delay := time.Now().Add(time.Hour)
	act := func(task domain.Task, action string, until *time.Time) domain.Suggestion {
		t.Helper()
		s := items[task.ID]
		got, err := f.s.ReviewSuggestion(f.ctx, s.ID, domain.SuggestionAction{Version: s.Version, Action: action, Until: until}, key("act"+string(task.ID)))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	deferItem := act(first, "defer", &delay)
	ignored := act(second, "ignore", nil)
	if deferItem.Status != domain.SuggestionDeferred || ignored.Status != domain.SuggestionIgnored || len(ignored.History) != 1 {
		t.Fatalf("actions %+v %+v", deferItem, ignored)
	}
	if _, err := f.s.CancelTask(f.ctx, f.scope, third.ID, "已取消", key("cancel")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReviewSuggestion(f.ctx, items[third.ID].ID, domain.SuggestionAction{Action: "accept", Version: items[third.ID].Version}, key("stale")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("stale task %v", err)
	}
	if _, err = f.s.RevokeInspection(f.ctx, g.ID, key("revoke")); err != nil {
		t.Fatal(err)
	}
	for _, s := range inspectionSuggestions(t, f, "", 3) {
		if s.Unavailable == "" || s.Evidence.Text != "" || s.Evidence.TaskID != "" || s.Reason != "" {
			t.Fatal(s)
		}
	}
	if _, err = f.s.InspectProject(f.ctx, g.ID, key("revoked")); !errors.Is(err, domain.Forbidden) {
		t.Fatal(err)
	}
	if _, err = f.s.ReviewSuggestion(f.ctx, deferItem.ID, domain.SuggestionAction{Action: "accept", Version: deferItem.Version}, key("bad-accept")); !errors.Is(err, domain.Forbidden) {
		t.Fatal(err)
	}
	g, err = f.s.GrantInspection(f.ctx, target, key("regrant"))
	if err != nil {
		t.Fatal(err)
	}
	if in := inspectOnce(t, f, g, "again"); in.Found != 2 || in.Added != 0 {
		t.Fatal(in)
	}
	if s := inspectionSuggestions(t, f, domain.SuggestionDeferred, 1)[0]; s.ID != deferItem.ID || s.Until == nil || !s.Until.Equal(delay) || s.SeenCount != 2 || s.Unavailable != "" || len(s.History) != 1 {
		t.Fatalf("deferred %+v", s)
	}
	if s := inspectionSuggestions(t, f, domain.SuggestionIgnored, 1)[0]; s.ID != ignored.ID || s.SeenCount != 2 {
		t.Fatalf("ignored %+v", s)
	}
	member, err := f.s.SaveMember(f.ctx, other.scope, "", domain.MemberInput{BotID: target.BotID}, key("other-member"))
	if err != nil {
		t.Fatal(err)
	}
	target.Scope, target.MemberID = other.scope, member.ID
	otherGrant, err := f.s.GrantInspection(f.ctx, target, key("other-grant"))
	if err != nil {
		t.Fatal(err)
	}
	if otherRun := inspectOnce(t, other, otherGrant, "other-scan"); otherRun.Added != 2 {
		t.Fatal(otherRun)
	}
	for _, s := range inspectionSuggestions(t, other, "", 2) {
		if s.ID == deferItem.ID || s.ProjectID != p.ID || s.Evidence.ChannelID != channel.ID {
			t.Fatal(s)
		}
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, p.ID, domain.ScopeUpdate{Archived: &archived}, key("archive-other")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.InspectProject(f.ctx, otherGrant.ID, key("archived")); !errors.Is(err, domain.Conflict) {
		t.Fatal(err)
	}
	for _, s := range inspectionSuggestions(t, other, "", 2) {
		if s.Unavailable == "" || s.Evidence.Text != "" || s.Reason != "" {
			t.Fatal(s)
		}
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: p.ID}, domain.ScopeDeleteInput{ConfirmName: p.Name}, key("purge")); err != nil {
		t.Fatal(err)
	}
	inspectionSuggestions(t, other, "", 0)
	if _, err := f.s.InspectProject(f.ctx, otherGrant.ID, key("after-delete")); err == nil {
		t.Fatal("deleted grant still usable")
	}
	inspectionSuggestions(t, f, "", 3)
}

func TestInspectionSourceChangeAndRootReplacement(t *testing.T) {
	parent := directProjectRoot(t)
	root := filepath.Join(parent, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "main.ts")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("// FIXME 修复列表刷新\n")
	f, d, target := inspectionFixture(t, root)
	g, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	inspectOnce(t, f, g, "first")
	item := inspectionSuggestions(t, f, "", 1)[0]
	write("\n// FIXME 修复列表刷新\n")
	if _, err := f.s.SuggestionSource(f.ctx, item.ID); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal(err)
	}
	if _, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: item.Version}, key("stale")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal(err)
	}
	if scan := inspectOnce(t, f, g, "second"); scan.Added != 0 || scan.Found != 1 {
		t.Fatal(scan)
	}
	current := inspectionSuggestions(t, f, "", 1)[0]
	if current.ID != item.ID || current.Evidence.Line != 2 || current.SeenCount != 2 {
		t.Fatal(current)
	}
	if err := os.Rename(root, filepath.Join(parent, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	write("\n// FIXME 修复列表刷新\n")
	if _, err := f.s.InspectProject(f.ctx, g.ID, key("changed")); err == nil || d.calls.Load() != 2 {
		t.Fatal(err)
	}
	if _, err := f.s.SuggestionSource(f.ctx, item.ID); err == nil {
		t.Fatal("read replaced tree")
	}
	if _, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: current.Version}, key("changed")); err == nil {
		t.Fatal("accepted from replaced tree")
	}
	if got := inspectionSuggestions(t, f, "", 1)[0]; got.Unavailable == "" || got.Evidence.Path != "" || got.Reason != "" {
		t.Fatal(got)
	}
}

func TestInspectionBudgetReconciliationAndModelInput(t *testing.T) {
	f, d, target := inspectionFixture(t, "")
	inspectionTask(t, f, "检查配置 token=confidential https://example.invalid/hidden")
	g, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	c := budgetConfig()
	c.Revision = 1
	for i, issue := range []string{"price", "insufficient", "none", "ready"} {
		if issue != "price" {
			c.Rates[0].Model = target.Model
		}
		switch issue {
		case "insufficient":
			c.Limits[0].LimitUSD = .1
		case "none":
			c.Limits = []domain.BudgetLimit{}
		case "ready":
			c.Limits = []domain.BudgetLimit{{Scope: domain.MemberBudget, TargetID: target.MemberID, LimitUSD: .2}}
		}
		if _, err := f.s.SaveBudgets(f.ctx, c, key(issue)); err != nil {
			t.Fatal(err)
		}
		c.Revision++
		if i < 3 {
			if _, err := f.s.InspectProject(f.ctx, g.ID, key(issue)); !errors.Is(err, domain.Conflict) || d.calls.Load() != 0 {
				t.Fatalf("%s: %v", issue, err)
			}
		}
	}
	d.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
		if strings.Contains(req.Prompt, "confidential") || strings.Contains(req.Prompt, "example.invalid") || !strings.Contains(req.Prompt, "检查配置") || !strings.Contains(req.Prompt, "核对项目进展") {
			t.Fatalf("model input %q", req.Prompt)
		}
		if err := req.Bind(domain.ProviderEvent{}); err != nil {
			t.Fatal(err)
		}
		return domain.InspectionModelReply{Dispatched: true, Model: req.Model}, errors.New("private model error")
	}
	run, err := f.s.InspectProject(f.ctx, g.ID, key("failure"))
	if err != nil || !run.PendingCharge || run.State != domain.InspectionFailed || strings.Contains(run.Error, "private") {
		t.Fatalf("unknown %+v %v", run, err)
	}
	replay, err := f.s.InspectProject(f.ctx, g.ID, key("failure"))
	if err != nil || replay.ID != run.ID || d.calls.Load() != 1 {
		t.Fatalf("replay %+v %v", replay, err)
	}
	if _, err := f.s.InspectProject(f.ctx, g.ID, key("again")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("over budget %v", err)
	}
	report, err := f.s.Budgets(f.ctx)
	if err != nil || len(report.Pending) != 1 || report.Pending[0].TurnID != run.ID || report.Limits[0].ReservedUSD != .2 {
		t.Fatalf("pending %+v %v", report, err)
	}
	if _, err := f.s.SettleBudget(f.ctx, run.ID, .03, key("settle")); err != nil {
		t.Fatal(err)
	}
	history, err := f.s.Inspections(f.ctx, target.ProjectID, domain.PageQuery{})
	if err != nil || len(history.Items) != 1 || history.Items[0].PendingCharge || history.Items[0].ActualUSD == nil || *history.Items[0].ActualUSD != .03 {
		t.Fatalf("settled %+v %v", history, err)
	}
	inspectionSuggestions(t, f, "", 0)
}
