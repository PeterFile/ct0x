package platform_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestInspectionRevocationStopsDispatchAndCommit(t *testing.T) {
	for _, step := range []string{"before-bind", "after-dispatch"} {
		t.Run(step, func(t *testing.T) {
			f, d, target := inspectionFixture(t, "")
			inspectionTask(t, f, "权限核对")
			grant, err := f.s.GrantInspection(f.ctx, target, key("grant"))
			if err != nil {
				t.Fatal(err)
			}
			d.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
				if step == "after-dispatch" {
					if err := req.Bind(domain.ProviderEvent{}); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := f.s.RevokeInspection(f.ctx, grant.ID, key("revoke")); err != nil {
					t.Fatal(err)
				}
				if step == "before-bind" {
					if err := req.Bind(domain.ProviderEvent{}); !errors.Is(err, domain.Forbidden) && !errors.Is(err, context.Canceled) {
						t.Fatalf("revoked binding %v", err)
					}
					return domain.InspectionModelReply{}, domain.Forbidden
				}
				reply := inspectionReply(req)
				reply.Proposals = []domain.InspectionProposal{{Source: 1, Title: "项目待办", Reason: "需要处理"}}
				return reply, nil
			}
			run, err := f.s.InspectProject(f.ctx, grant.ID, key("inspect"))
			expected := .01
			if step == "before-bind" {
				expected = 0
			}
			if err != nil || run.State != domain.InspectionFailed || run.ActualUSD == nil || *run.ActualUSD != expected || run.PendingCharge || run.Found != 0 {
				t.Fatalf("revoked %+v %v", run, err)
			}
			inspectionSuggestions(t, f, "", 0)
			if budget, err := f.s.Budgets(f.ctx); err != nil || budget.Limits[0].ActualUSD != expected || budget.Limits[0].ReservedUSD != 0 {
				t.Fatalf("budget %+v %v", budget, err)
			}
		})
	}
}

func TestInspectionNoAuthorizationByModelAndNoFalseResults(t *testing.T) {
	f, d, target := inspectionFixture(t, "")
	grant, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	if got := inspectOnce(t, f, grant, "empty"); got.SourceCount != 0 || got.ActualUSD == nil || *got.ActualUSD != 0 || d.calls.Load() != 0 {
		t.Fatal(got)
	}
	inspectionTask(t, f, "跟进项目")
	for _, bad := range []string{"wrong-model", "unknown-source", "unbound", "empty-reason"} {
		d.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
			reply := inspectionReply(req)
			reply.Proposals = []domain.InspectionProposal{{Source: 1, Title: "跟进项目", Reason: "检查任务权限"}}
			if bad != "unbound" {
				if err := req.Bind(domain.ProviderEvent{}); err != nil {
					return domain.InspectionModelReply{}, err
				}
			}
			switch bad {
			case "wrong-model":
				reply.Model = "another"
			case "unknown-source":
				reply.Proposals = append(reply.Proposals, domain.InspectionProposal{Source: 2, Title: "跨项目", Reason: "非法来源"})
			case "empty-reason":
				reply.Proposals[0].Reason = " "
			}
			return reply, nil
		}
		run, err := f.s.InspectProject(f.ctx, grant.ID, key(bad))
		if err != nil || run.State != domain.InspectionFailed || run.Error == "" || run.Added != 0 {
			t.Fatalf("bad output %s %+v %v", bad, run, err)
		}
		inspectionSuggestions(t, f, "", 0)
	}
	d.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
		if err := req.Bind(domain.ProviderEvent{}); err != nil {
			return domain.InspectionModelReply{}, err
		}
		reply := inspectionReply(req)
		reply.Proposals = []domain.InspectionProposal{{Source: 1, Title: "查看 https://example.invalid/private", Reason: "token=confidential"}}
		return reply, nil
	}
	inspectOnce(t, f, grant, "scrub")
	item := inspectionSuggestions(t, f, "", 1)[0]
	if strings.Contains(item.Title, "example.invalid") || strings.Contains(item.Reason, "confidential") {
		t.Fatal(item)
	}
}

func TestInspectionConcurrentBudgetAndCrash(t *testing.T) {
	f, d, target := inspectionFixture(t, "")
	inspectionTask(t, f, "预算并发")
	first, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "另一位", ProviderID: "test", Role: "核实", Model: &target.Model}, key("other-bot"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("other-member"))
	if err != nil {
		t.Fatal(err)
	}
	other := target
	other.BotID, other.MemberID = member.BotID, member.ID
	second, err := f.s.GrantInspection(f.ctx, other, key("grant-other"))
	if err != nil {
		t.Fatal(err)
	}
	c := budgetConfig()
	c.Revision = 1
	c.Rates[0].Model = target.Model
	if _, err := f.s.SaveBudgets(f.ctx, c, key("limit")); err != nil {
		t.Fatal(err)
	}
	d.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
		if err := req.Bind(domain.ProviderEvent{}); err != nil {
			t.Fatal(err)
		}
		replay, err := f.s.InspectProject(f.ctx, first.ID, key("running"))
		if err != nil || replay.State != domain.InspectionRunning {
			t.Fatalf("running replay %+v %v", replay, err)
		}
		if _, err := f.s.InspectProject(f.ctx, second.ID, key("other")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("oversubscription %v", err)
		}
		b, err := f.s.Budgets(f.ctx)
		if err != nil || b.Limits[0].ReservedUSD != .2 || b.Limits[0].RemainingUSD != .1 {
			t.Fatalf("prepaid %+v %v", b, err)
		}
		result := inspectionReply(req)
		result.Accounting = &domain.InferenceAccounting{Complete: true, Usage: &domain.Usage{InputTokens: 100, OutputTokens: 10}}
		return result, nil
	}
	charged := inspectOnce(t, f, first, "running")
	if d.calls.Load() != 1 || charged.EstimatedUSD == nil || *charged.EstimatedUSD != .012 || charged.ActualUSD != nil {
		t.Fatalf("charge %+v", charged)
	}
	at := time.Now().UTC()
	id := domain.ID("interrupted")
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		run := domain.Inspection{ID: id, GrantID: first.ID, InspectionTarget: target, State: domain.InspectionRunning, StartedAt: at, ReservedUSD: .2}
		if err := tx.InsertInspection(run); err != nil {
			return err
		}
		return tx.ReserveBudget(domain.Turn{ID: id, Scope: f.scope, MemberID: target.MemberID, CreatedAt: at}, c.Rates[0], 200000)
	}); err != nil {
		t.Fatal(err)
	}
	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	out, err := f.s.Inspections(f.ctx, target.ProjectID, domain.PageQuery{})
	if err != nil || len(out.Items) != 2 || out.Items[0].ID != id || out.Items[0].State != domain.InspectionFailed || !out.Items[0].PendingCharge || d.calls.Load() != 1 {
		t.Fatalf("interruption %+v %v", out, err)
	}
	report, err := f.s.Budgets(f.ctx)
	if err != nil || len(report.Pending) != 1 || report.Pending[0].TurnID != id {
		t.Fatalf("pending %+v %v", report, err)
	}
}

func TestInspectionRoutesLocalOnly(t *testing.T) {
	f, _, target := inspectionFixture(t, "")
	api := libraryAPI(t, f)
	const prefix = "/api/v1/me/"
	for _, path := range []string{"look-around/grants", "look-around/inspections", "suggestions", "suggestions/item/source", "suggestions/item/discoveries"} {
		if r := libraryRequest(t, api, http.MethodGet, prefix+path, "", "member", nil); r.Code != 403 || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s %d: %s", path, r.Code, r.Body.String())
		}
	}
	for _, path := range []string{"look-around/grants", "look-around/grants/item/inspect", "suggestions/item/actions"} {
		if r := libraryRequest(t, api, http.MethodPost, prefix+path, "new", "member", target); r.Code != 403 {
			t.Fatalf("POST %s %d: %s", path, r.Code, r.Body.String())
		}
	}
	if r := libraryRequest(t, api, http.MethodDelete, prefix+"look-around/grants/item", "key", "member", nil); r.Code != 403 {
		t.Fatal(r.Code)
	}
	if r := libraryRequest(t, api, http.MethodPost, prefix+"look-around/grants", "", "", target); r.Code != 400 {
		t.Fatal(r.Code)
	}
	g := libraryResponse[domain.InspectionGrant](t, libraryRequest(t, api, http.MethodPost, prefix+"look-around/grants", "new", "", target), 201)
	req := httptest.NewRequest(http.MethodDelete, "http://"+api.Addr+prefix+"look-around/grants/"+string(g.ID), nil)
	req.Header.Set("Idempotency-Key", "remove")
	response := httptest.NewRecorder()
	api.Handler.ServeHTTP(response, req)
	removed := libraryResponse[domain.InspectionGrant](t, response, 200)
	if removed.RevokedAt == nil {
		t.Fatal(removed)
	}
}

func TestInspectionFailureUsesExistingEvidence(t *testing.T) {
	f, d, target := inspectionFixture(t, "")
	sent := failedRoute(t, f, "原消息不应发送给巡检模型", "missing")
	letter := openDeadLetter(t, f, sent.Message.ID)
	g, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	d.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
		if strings.Contains(req.Prompt, sent.Message.Content) || !strings.Contains(req.Prompt, "消息未能投递") {
			t.Fatalf("failure prompt %q", req.Prompt)
		}
		if err := req.Bind(domain.ProviderEvent{}); err != nil {
			return domain.InspectionModelReply{}, err
		}
		reply := inspectionReply(req)
		reply.Proposals = []domain.InspectionProposal{{Source: 1, Title: "检查投递", Reason: "消息发送失败"}}
		return reply, nil
	}
	if first := inspectOnce(t, f, g, "first"); first.Added != 1 {
		t.Fatal(first)
	}
	item := inspectionSuggestions(t, f, "", 1)[0]
	if item.Evidence.MessageID != sent.Message.ID || item.Evidence.ChannelID != sent.Message.ChannelID || item.Evidence.Kind != "failure" || item.Evidence.FailureID != letter.ID {
		t.Fatal(item)
	}
	if after := openDeadLetter(t, f, sent.Message.ID); after.ID != letter.ID {
		t.Fatal("dead letter changed")
	}
	actOnLetters(t, f, "archive", domain.DeadLetterArchive, domain.DeadLetterItem{ID: letter.ID})
	if _, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: item.Version}, key("stale")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("archived failure accepted: %v", err)
	}
	if next := inspectOnce(t, f, g, "again"); next.Found != 0 || d.calls.Load() != 1 {
		t.Fatal(next)
	}
}

func TestInspectionExcludesNestedProject(t *testing.T) {
	root := directProjectRoot(t)
	sub := filepath.Join(root, "other")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, sub} {
		if err := os.WriteFile(filepath.Join(dir, "logic.go"), []byte("// TODO 检查范围\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f, _, target := inspectionFixture(t, root)
	g, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	if first := inspectOnce(t, f, g, "one"); first.Added != 2 {
		t.Fatal(first)
	}
	if _, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "独立项目", RootPath: sub}, key("nested")); err != nil {
		t.Fatal(err)
	}
	if later := inspectOnce(t, f, g, "two"); later.SourceCount != 1 || later.FilesRead != 1 || !later.Partial {
		t.Fatal(later)
	}
	items := inspectionSuggestions(t, f, "", 2)
	if items[0].Evidence.Path != "logic.go" || items[1].Unavailable == "" || items[1].Evidence.Text != "" {
		t.Fatal(items)
	}
	if _, err := f.s.SuggestionSource(f.ctx, items[1].ID); !errors.Is(err, domain.Forbidden) {
		t.Fatal(err)
	}
}

func TestInspectionMovedProjectStopsReadAndAcceptance(t *testing.T) {
	root := directProjectRoot(t)
	location := filepath.Join(root, "sibling")
	nested := filepath.Join(root, "child")
	add := func(p string) {
		t.Helper()
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "pending.go"), []byte("// TODO 核对校验条件\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	add(location)
	add(nested)
	f, d, target := inspectionFixture(t, root)
	if _, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "独立项目", RootPath: nested}, key("child")); err != nil {
		t.Fatal(err)
	}
	g, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	if scan := inspectOnce(t, f, g, "first"); scan.SourceCount != 1 {
		t.Fatal(scan)
	}
	item := inspectionSuggestions(t, f, "", 1)[0]
	if item.Evidence.Path != "sibling/pending.go" {
		t.Fatal(item)
	}
	d.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
		if err := os.Rename(location, filepath.Join(directProjectRoot(t), "old")); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(nested, location); err != nil {
			t.Fatal(err)
		}
		add(nested)
		if err := req.Bind(domain.ProviderEvent{}); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("moved project admitted %v", err)
		}
		return domain.InspectionModelReply{}, domain.Forbidden
	}
	rejected, err := f.s.InspectProject(f.ctx, g.ID, key("moved"))
	if err != nil || rejected.State != domain.InspectionFailed || rejected.PendingCharge {
		t.Fatalf("moved %+v %v", rejected, err)
	}
	if _, err := f.s.SuggestionSource(f.ctx, item.ID); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("read renamed project %v", err)
	}
	if _, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: item.Version}, key("accept")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("accepted renamed project %v", err)
	}
	if got := inspectionSuggestions(t, f, "", 1)[0]; got.Unavailable == "" || got.Evidence.Path != "" {
		t.Fatal(got)
	}
	if next := inspectOnce(t, f, g, "after"); next.SourceCount != 0 || next.FilesRead != 0 || d.calls.Load() != 2 || !next.Partial {
		t.Fatal(next)
	}
}

func TestInspectionUnverifiedModelKeepsUsageAndReservation(t *testing.T) {
	f, d, target := inspectionFixture(t, "")
	inspectionTask(t, f, "模型核验")
	g, err := f.s.GrantInspection(f.ctx, target, key("grant"))
	if err != nil {
		t.Fatal(err)
	}
	for _, actual := range []bool{false, true} {
		d.inspect = func(ctx context.Context, req domain.InspectionModelRequest) (domain.InspectionModelReply, error) {
			if err := req.Bind(domain.ProviderEvent{}); err != nil {
				return domain.InspectionModelReply{}, err
			}
			out := inspectionReply(req)
			out.Model = ""
			out.Accounting.Usage = &domain.Usage{InputTokens: 1000, OutputTokens: 50}
			if !actual {
				out.Accounting.Cost = nil
			}
			return out, domain.Unavailable
		}
		token := "usage"
		if actual {
			token = "receipt"
		}
		got, err := f.s.InspectProject(f.ctx, g.ID, key(token))
		if err != nil || got.State != domain.InspectionFailed || got.PendingCharge == actual || got.Usage == nil || got.Usage.InputTokens != 1000 || got.Usage.OutputTokens != 50 || got.EstimatedUSD != nil {
			t.Fatalf("%s: %+v %v", token, got, err)
		}
	}
	b, err := f.s.Budgets(f.ctx)
	if err != nil || len(b.Pending) != 1 || b.Limits[0].ReservedUSD != .2 || b.Limits[0].ActualUSD != .01 || b.Limits[0].EstimatedUSD != 0 {
		t.Fatalf("uncertain charge %+v %v", b, err)
	}
	inspectionSuggestions(t, f, "", 0)
}

func TestInspectionSameIssueAcrossBots(t *testing.T) {
	f, _, target := inspectionFixture(t, "")
	for _, title := range []string{"重复发现", "稍后跟进", "已忽略"} {
		inspectionTask(t, f, title)
	}
	first, err := f.s.GrantInspection(f.ctx, target, key("grant-a"))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "助手乙", ProviderID: "test", Role: "巡检", Model: &target.Model}, key("bot-b"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot.ID}, key("member-b"))
	if err != nil {
		t.Fatal(err)
	}
	b := target
	b.BotID, b.MemberID = bot.ID, member.ID
	second, err := f.s.GrantInspection(f.ctx, b, key("grant-b"))
	if err != nil {
		t.Fatal(err)
	}
	initial := inspectOnce(t, f, first, "first")
	if initial.Added != 3 {
		t.Fatal(initial)
	}
	items := inspectionSuggestions(t, f, "", 3)
	delay := time.Now().Add(time.Hour)
	for n, action := range []domain.SuggestionAction{{Action: "ignore", Version: items[0].Version}, {Action: "defer", Version: items[1].Version, Until: &delay}} {
		if _, err := f.s.ReviewSuggestion(f.ctx, items[n].ID, action, key(action.Action)); err != nil {
			t.Fatal(err)
		}
	}
	next := inspectOnce(t, f, second, "next")
	if next.Found != 3 || next.Added != 0 {
		t.Fatal(next)
	}
	inspectionSuggestions(t, f, domain.SuggestionIgnored, 1)
	inspectionSuggestions(t, f, domain.SuggestionDeferred, 1)
	item := inspectionSuggestions(t, f, domain.SuggestionPending, 1)[0]
	if item.ID != items[2].ID || item.SeenCount != 2 || item.BotID != first.BotID || item.MemberID != first.MemberID || item.Title != items[2].Title || item.Reason != items[2].Reason || item.FirstInspectionID != initial.ID {
		t.Fatal(item)
	}
	api := libraryAPI(t, f)
	route := "/api/v1/me/suggestions/" + string(item.ID) + "/discoveries?limit=1"
	page := libraryResponse[domain.Page[domain.SuggestionDiscovery]](t, libraryRequest(t, api, "GET", route, "", "", nil), 200)
	if len(page.Items) != 1 || page.NextCursor == "" || page.Items[0].BotID != b.BotID || page.Items[0].InspectionID != next.ID || page.Items[0].SeenAt.IsZero() {
		t.Fatal(page)
	}
	page = libraryResponse[domain.Page[domain.SuggestionDiscovery]](t, libraryRequest(t, api, "GET", route+"&before="+page.NextCursor, "", "", nil), 200)
	if len(page.Items) != 1 || page.NextCursor != "" || page.Items[0].BotID != first.BotID || page.Items[0].InspectionID != initial.ID {
		t.Fatal(page)
	}
	if _, err := f.s.RevokeInspection(f.ctx, first.ID, key("revoke-author")); err != nil {
		t.Fatal(err)
	}
	inspectOnce(t, f, second, "other-again")
	if got := inspectionSuggestions(t, f, domain.SuggestionPending, 1)[0]; got.BotID != target.BotID || got.Unavailable == "" || got.Evidence.Text != "" {
		t.Fatal(got)
	}
	if got := libraryRequest(t, api, "GET", route, "", "", nil); got.Code != 403 {
		t.Fatal(got.Code)
	}
	reauthorized, err := f.s.GrantInspection(f.ctx, target, key("confirm-author"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: item.Version}, key("not-rechecked")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("accepted without verification: %v", err)
	}
	inspectOnce(t, f, reauthorized, "verified")
	if _, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: item.Version}, key("stale-version")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("accepted stale revision: %v", err)
	}
	item = inspectionSuggestions(t, f, domain.SuggestionPending, 1)[0]
	if item.Title != items[2].Title || item.BotID != first.BotID || item.OriginalGrantID != first.ID || item.GrantID != reauthorized.ID || item.FirstInspectionID != initial.ID || item.SeenCount != 4 {
		t.Fatal(item)
	}
	result := make(chan domain.ID, 2)
	for _, k := range []string{"accept-a", "accept-b"} {
		go func() {
			out, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: item.Version}, key(k))
			if err != nil {
				t.Error(err)
			}
			result <- out.TaskID
		}()
	}
	aID, bID := <-result, <-result
	if aID == "" || aID != bID {
		t.Fatalf("duplicate tasks %s %s", aID, bID)
	}
	task, err := f.s.Task(f.ctx, f.scope, aID)
	if err != nil || task.AssigneeMemberID != item.MemberID || task.Assignment == nil || task.Assignment.MemberID != item.MemberID {
		t.Fatalf("assignment %+v %v", task, err)
	}
	if scan := inspectOnce(t, f, second, "after-adoption"); scan.Added != 0 || scan.Found != 3 {
		t.Fatal(scan)
	}
	if accepted := inspectionSuggestions(t, f, domain.SuggestionAccepted, 1)[0]; accepted.TaskID != aID || len(accepted.History) != 1 {
		t.Fatal(accepted)
	}
	if _, err := f.s.RevokeInspection(f.ctx, reauthorized.ID, key("revoke-accepted")); err != nil {
		t.Fatal(err)
	}
	if hidden := inspectionSuggestions(t, f, domain.SuggestionAccepted, 1)[0]; hidden.TaskID != "" || hidden.Evidence.Text != "" || hidden.Unavailable == "" {
		t.Fatalf("已撤权的原任务或依据仍可见 %+v", hidden)
	}
	if _, err := f.s.SuggestionDiscoveries(f.ctx, item.ID, domain.PageQuery{}); !errors.Is(err, domain.Forbidden) {
		t.Fatal(err)
	}
	if _, err := f.s.GrantInspection(f.ctx, target, key("restore-history")); err != nil {
		t.Fatal(err)
	}
	restored := inspectionSuggestions(t, f, domain.SuggestionAccepted, 1)[0]
	if restored.Unavailable != "" || restored.TaskID != aID || restored.Evidence != item.Evidence || restored.GrantID != reauthorized.ID ||
		restored.OriginalGrantID != first.ID || restored.FirstInspectionID != initial.ID || len(restored.History) != 1 {
		t.Fatalf("原授权范围恢复后未能查看原任务与依据 %+v", restored)
	}
	if history, err := f.s.SuggestionDiscoveries(f.ctx, item.ID, domain.PageQuery{}); err != nil || len(history.Items) != 5 {
		t.Fatal(history, err)
	}
	if deferred := inspectionSuggestions(t, f, domain.SuggestionDeferred, 1)[0]; deferred.Unavailable == "" {
		t.Fatal("尚未复检就恢复了延后建议")
	}
	if repeated, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: item.Version}, key("accept-after-reauth")); err != nil || repeated.TaskID != aID {
		t.Fatal(repeated, err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	waitProviderRun(t, f, item.MemberID, domain.RunSucceeded)
	if attempts, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{}); err != nil || len(attempts.Items) != 0 || len(f.p.runs) != 0 {
		t.Fatalf("unexpected second start %+v %v", attempts, err)
	}
}

func TestInspectionArchiveRequiresNewGrant(t *testing.T) {
	f, _, target := inspectionFixture(t, "")
	inspectionTask(t, f, "归档前待办")
	g, err := f.s.GrantInspection(f.ctx, target, key("active"))
	if err != nil {
		t.Fatal(err)
	}
	inspectOnce(t, f, g, "before")
	item := inspectionSuggestions(t, f, "", 1)[0]
	for _, archived := range []bool{true, false} {
		k := "archive"
		if !archived {
			k = "restore"
		}
		if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key(k)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.InspectProject(f.ctx, g.ID, key("after")); !errors.Is(err, domain.Forbidden) {
		t.Fatal(err)
	}
	if _, err := f.s.ReviewSuggestion(f.ctx, item.ID, domain.SuggestionAction{Action: "accept", Version: item.Version}, key("accept")); !errors.Is(err, domain.Forbidden) {
		t.Fatal(err)
	}
	if got := inspectionSuggestions(t, f, "", 1)[0]; got.Unavailable == "" || got.Evidence.Text != "" {
		t.Fatal(got)
	}
}
