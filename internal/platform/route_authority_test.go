package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type directoryRoute struct {
	intent    routeproposal.Intent
	operation domain.PolicyOperation
	target    routeproposal.TargetKind
	rootLabel string
	limit     routeproposal.DirectoryLimit
}

type directoryRouter func(string) directoryRoute

func fixedDirectoryRouter(operation domain.PolicyOperation) directoryRouter {
	return func(string) directoryRoute { return directoryRoute{operation: operation} }
}

func (route directoryRouter) ProposeMessageRoute(_ context.Context, request routeproposal.Request) (routeproposal.Proposal, error) {
	var input struct {
		Message string
		Roots   []struct{ Ref, Label string } `json:"visible_root_candidates"`
	}
	if err := json.Unmarshal([]byte(request.Prompt()), &input); err != nil {
		return routeproposal.Proposal{}, err
	}
	spec := route(input.Message)
	if spec.intent == "" {
		spec.intent = routeproposal.RequestWork
	}
	need := routeproposal.NoWorkspaceNeed
	if spec.operation == domain.WorkspaceWrite {
		need = routeproposal.WorkspaceWrite
	}
	if spec.operation == domain.ReadOnlyInvestigation {
		need = routeproposal.WorkspaceRead
	}
	if spec.target == "" {
		spec.target = routeproposal.NoTarget
		if need != routeproposal.NoWorkspaceNeed {
			spec.target = routeproposal.CurrentProjectRoot
		}
	}
	if spec.limit == "" {
		spec.limit = routeproposal.Unchanged
	}
	var root any
	if spec.target == routeproposal.CandidateRoot {
		for _, candidate := range input.Roots {
			if candidate.Label == spec.rootLabel {
				root = candidate.Ref
				break
			}
		}
	}
	var clarification any
	if spec.intent == routeproposal.Clarify {
		clarification = "请先确认本次工作的目录范围"
	}
	frame, err := json.Marshal(map[string]any{
		"intent": spec.intent, "topic": map[string]any{"kind": routeproposal.Timeline, "candidate_ref": nil, "new_title": nil},
		"objective_ref": nil, "acceptance_criterion": nil,
		"goal_summary": "测试记录中的自然语言请求", "speaker_refs": []string{}, "workspace_need": need,
		"workspace_target": map[string]any{"kind": spec.target, "root_ref": root}, "directory_limit": spec.limit, "clarification": clarification,
	})
	if err != nil {
		return routeproposal.Proposal{}, err
	}
	return request.Decode(bytes.NewReader(frame))
}

func grantDirectoryForRoute(t *testing.T, f fixture, worker domain.ID, root, id string) domain.WorkspaceGrant {
	t.Helper()
	grant, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: worker, Root: root, Scope: domain.ReadWrite}, key("grant "+id))
	if err != nil {
		t.Fatal(err)
	}
	return grant
}

func authorizeRoutePolicy(t *testing.T, f fixture) domain.Policy {
	t.Helper()
	p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, AllowWorkspaceChanges: true}, key("authorize directory routes"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRouteDirectoryAuthorityPinsCurrentAndExplicitCandidateRoots(t *testing.T) {
	projectRoot := t.TempDir()
	secondary := filepath.Join(projectRoot, "tests")
	outside := t.TempDir()
	if err := os.Mkdir(secondary, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		route       directoryRoute
		rootWanted  string
		grants      []string
		wantConfirm bool
	}{
		{"current root", directoryRoute{operation: domain.WorkspaceWrite}, projectRoot, []string{projectRoot, secondary}, false},
		{"second root", directoryRoute{operation: domain.WorkspaceWrite, target: routeproposal.CandidateRoot, rootLabel: "tests"}, secondary, []string{projectRoot, secondary}, false},
		{"only an unrelated root", directoryRoute{operation: domain.WorkspaceWrite}, "", []string{secondary}, true},
		{"outside no task", directoryRoute{operation: domain.WorkspaceWrite, target: routeproposal.OutsideRoot}, "", []string{projectRoot}, false},
		{"external grant requests confirmation", directoryRoute{operation: domain.WorkspaceWrite, target: routeproposal.CandidateRoot, rootLabel: filepath.Base(outside)}, outside, []string{projectRoot, outside}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureWithRouter(t, directoryRouter(func(string) directoryRoute { return tc.route }), projectRoot)
			worker := f.member(t, "目录执行者", domain.Permanent)
			grants := make(map[string]domain.ID)
			for _, path := range tc.grants {
				grants[path] = grantDirectoryForRoute(t, f, worker.ID, path, filepath.Base(path)).ID
			}
			authorizeRoutePolicy(t, f)
			r := f.message(t, domain.MessageInput{Content: "把这次修复落到这个目录里", RecipientMemberIDs: []domain.ID{worker.ID}}, key("write route"))
			if r.Message.ID == "" {
				t.Fatal("original message missing")
			}
			if tc.wantConfirm {
				if r.Decision == nil || r.Task != nil {
					t.Fatalf("expected a confirmation and no executable task: %+v", r)
				}
				for _, option := range r.Decision.Question.Options {
					if option.Effect != "dismiss" && (tc.rootWanted == "" || option.GrantID != grants[tc.rootWanted]) {
						t.Fatalf("unrelated grant offered: %+v", option)
					}
				}
				return
			}
			if tc.rootWanted == "" {
				if r.Task != nil || r.Decision != nil || r.Message.Route == nil || r.Message.Route.Status != domain.MessageRouteClarification ||
					len(r.Deliveries) != 0 {
					t.Fatalf("outside request acquired effects: %+v", r)
				}
				return
			}
			if r.Task == nil || r.Decision != nil {
				t.Fatalf("expected task with only one matching scope: %+v", r)
			}
			task, err := f.s.Task(f.ctx, r.Message.Scope, r.Task.ID)
			if err != nil || task.Mandate == nil || !slices.Equal(task.Mandate.GrantIDs, []domain.ID{grants[tc.rootWanted]}) ||
				task.Mandate.AuthorityKind != domain.PolicyAuthority {
				t.Fatalf("incorrect grant authority: %+v, %v", task, err)
			}
		})
	}
}

func TestRoutedBeginWorkPreservesExistingAuthorityAndCannotCreateIt(t *testing.T) {
	projectRoot := t.TempDir()
	const analyze = "昨晚开始写入的动作已记录，请评估问题"
	const request = "请在当前项目开始修改代码"
	const resume = "继续前一项工作"
	f := newFixtureWithRouter(t, directoryRouter(func(text string) directoryRoute {
		switch text {
		case analyze:
			return directoryRoute{intent: routeproposal.BeginWork, operation: domain.WorkspaceWrite}
		case request:
			return directoryRoute{operation: domain.WorkspaceWrite}
		default:
			return directoryRoute{intent: routeproposal.BeginWork}
		}
	}), projectRoot)
	worker := f.member(t, "执行成员", domain.Permanent)
	grant := grantDirectoryForRoute(t, f, worker.ID, projectRoot, "root")
	authorizeRoutePolicy(t, f)
	send := func(text string, quote domain.ID) domain.MessageResult {
		return f.message(t, domain.MessageInput{Content: text, ReplyToMessageID: quote, RecipientMemberIDs: []domain.ID{worker.ID}}, key(text))
	}
	interpretation := send(analyze, "")
	if interpretation.Task != nil || interpretation.Decision == nil || interpretation.Decision.Kind != domain.ClarificationDecision {
		t.Fatalf("an explanatory message that the model mislabeled received authority: %+v", interpretation)
	}
	approved := send(request, "")
	if approved.Task == nil {
		t.Fatalf("versioned user policy failed to authorize exact request: %+v", approved)
	}
	before, err := f.s.Task(f.ctx, approved.Message.Scope, approved.Task.ID)
	if err != nil || before.Mandate == nil {
		t.Fatalf("approved task missing mandate: %+v, %v", before, err)
	}
	next := send(resume, approved.Message.ID)
	if next.Task == nil || next.Task.ID != approved.Task.ID {
		t.Fatalf("a scoped continuation did not return the approved task: %+v", next)
	}
	after, err := f.s.Task(f.ctx, approved.Message.Scope, approved.Task.ID)
	if err != nil || after.Mandate == nil || before.Mandate.ID != after.Mandate.ID || !slices.Equal(after.Mandate.GrantIDs, []domain.ID{grant.ID}) {
		t.Fatalf("continuation gained a new mandate: before=%+v after=%+v, error=%v", before.Mandate, after.Mandate, err)
	}
	if _, err := f.s.RevokeGrant(f.ctx, approved.Message.Scope, grant.ID, key("revoke route grant")); err != nil {
		t.Fatal(err)
	}
	revoked := send("撤销目录后继续前一项", approved.Message.ID)
	if revoked.Task != nil || (revoked.Decision == nil && (revoked.Message.Route == nil || revoked.Message.Route.Status != domain.MessageRouteClarification)) {
		t.Fatalf("continuation acquired revoked directory authority: %+v", revoked)
	}
	if _, err := f.s.StartAttempt(f.ctx, approved.Message.Scope, approved.Task.ID, domain.AttemptInput{}, key("recheck original")); !errors.Is(err, domain.PreconditionFailed) && !errors.Is(err, domain.Forbidden) {
		t.Fatalf("starting the original task after revocation returned %v", err)
	}
}

func TestRoutedCrossScopeQuoteFailsBeforeModelCall(t *testing.T) {
	calls := 0
	root := t.TempDir()
	f := newFixtureWithRouter(t, directoryRouter(func(string) directoryRoute {
		calls++
		return directoryRoute{operation: domain.WorkspaceWrite}
	}), root)
	oldScope := f.scope
	older := f.message(t, domain.MessageInput{Content: "上次未授权的目录讨论", Routing: domain.RoutePublic}, key("older"))
	channel, err := f.s.CreateChannel(f.ctx, oldScope.ProjectID, domain.ChannelInput{Name: "另一频道"}, key("another"))
	if err != nil {
		t.Fatal(err)
	}
	newScope := domain.Scope{ProjectID: oldScope.ProjectID, ChannelID: channel.ID}
	api := libraryAPI(t, f)
	response := libraryRequest(t, api, http.MethodPost, channelAPI(newScope)+"/messages", "cross-route-quote", "",
		domain.MessageInput{Content: "继续处理刚才的目录", ReplyToMessageID: older.Message.ID})
	if response.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("cross-scope quote accepted or reached model: HTTP %d, calls=%d", response.Code, calls)
	}
}

func TestRoutedConstraintStaysInEffectUntilStructuredReplacement(t *testing.T) {
	root := t.TempDir()
	const request = "提交授权目录内的修改"
	const deny = "接下来别访问目录，先整理说明"
	f := newFixtureWithRouter(t, directoryRouter(func(text string) directoryRoute {
		switch text {
		case request:
			return directoryRoute{operation: domain.WorkspaceWrite}
		case deny:
			return directoryRoute{intent: routeproposal.AddConstraint, limit: routeproposal.NoAccess}
		default:
			return directoryRoute{intent: routeproposal.AddConstraint}
		}
	}), root)
	worker := f.member(t, "负责执行", domain.Permanent)
	grantDirectoryForRoute(t, f, worker.ID, root, "scope")
	authorizeRoutePolicy(t, f)
	start := f.message(t, domain.MessageInput{Content: request}, key("request"))
	if start.Task == nil {
		t.Fatalf("authorized request did not create a task: %+v", start)
	}
	s := start.Message.Scope
	f.message(t, domain.MessageInput{Content: deny, ThreadID: s.ThreadID}, key("deny directory"))
	f.message(t, domain.MessageInput{Content: "输出时列明证据", ThreadID: s.ThreadID}, key("additional constraint"))
	if _, err := f.s.StartAttempt(f.ctx, s, start.Task.ID, domain.AttemptInput{}, key("try restricted task")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("model appendix removed a prior directory restriction: %v", err)
	}
	_, err := f.s.AddWorkInput(f.ctx, s, start.Task.ID, domain.WorkInput{Content: "确认替换当前约束", Constraint: "按新的检查项列出证据",
		ConstraintMode: domain.ReplaceWorkConstraint, DirectoryLimit: domain.WorkDirectoryUnchanged}, key("explicit constraint replacement"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.StartAttempt(f.ctx, s, start.Task.ID, domain.AttemptInput{}, key("start after task constraint replacement")); err != nil {
		t.Fatalf("a structured human replacement left a stale restriction: %v", err)
	}
}

func TestRoutedMandateDoesNotFollowARequestMovedBackToTopic(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, fixedDirectoryRouter(domain.WorkspaceWrite), root)
	worker := f.member(t, "目录成员", domain.Permanent)
	grantDirectoryForRoute(t, f, worker.ID, root, "scope")
	authorizeRoutePolicy(t, f)
	source := f.message(t, domain.MessageInput{Content: "在当前项目补齐测试"}, key("route to physical topic"))
	if source.Task == nil {
		t.Fatalf("authorized task missing: %+v", source)
	}
	old := source.Message.Scope
	other := domain.Thread{ID: "comparison-thread", Scope: f.scope, TopicKey: "comparison", Title: "旁支", Status: domain.ThreadOpen, CreatedAt: source.Message.CreatedAt}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveThread(other) }); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: source.Message.ID, ThreadID: other.ID}, key("move authority")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: source.Message.ID, ThreadID: old.ThreadID}, key("move authority back")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.StartAttempt(f.ctx, old, source.Task.ID, domain.AttemptInput{}, key("invalidated source")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("authorization was restored by moving its source back: %v", err)
	}
}

func TestRoutedHandoverTransfersOnlyMatchingDirectoryGrant(t *testing.T) {
	for _, tc := range []struct {
		name         string
		hasMatching  bool
		hasUnrelated bool
	}{
		{"matching directory", true, false},
		{"missing directory", false, false},
		{"only unrelated directory", false, true},
		{"matching and unrelated directories", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			f := newFixtureWithRouter(t, fixedDirectoryRouter(domain.WorkspaceWrite), root)
			previous := f.member(t, "原执行成员", domain.Temporary)
			next := f.member(t, "接手成员", domain.Permanent)
			grantDirectoryForRoute(t, f, previous.ID, root, "original")
			var matching, unrelated domain.WorkspaceGrant
			if tc.hasMatching {
				matching = grantDirectoryForRoute(t, f, next.ID, root, "matching")
			}
			if tc.hasUnrelated {
				unrelated = grantDirectoryForRoute(t, f, next.ID, t.TempDir(), "unrelated")
			}
			authorizeRoutePolicy(t, f)
			start := f.message(t, domain.MessageInput{Content: "修改当前项目里的例子", RecipientMemberIDs: []domain.ID{previous.ID}}, key("request"))
			if start.Task == nil {
				t.Fatalf("original work missing: %+v", start)
			}
			if _, err := f.s.LeaveMember(f.ctx, f.scope, previous.ID, key("leave original worker")); err != nil {
				t.Fatal(err)
			}
			pending, err := f.s.PendingDecisions(f.ctx, start.Message.Scope, domain.PageQuery{})
			if err != nil || len(pending.Items) != 1 || pending.Items[0].Kind != domain.HandoverDecision {
				t.Fatalf("handover decision missing: %+v, %v", pending, err)
			}
			d := pending.Items[0]
			_, err = f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, MemberID: next.ID}, key("human handover"))
			work, taskErr := f.s.Task(f.ctx, start.Message.Scope, start.Task.ID)
			if taskErr != nil || work.Mandate == nil {
				t.Fatalf("task authority snapshot missing: %+v, %v", work, taskErr)
			}
			if !tc.hasMatching {
				if !errors.Is(err, domain.PreconditionFailed) || work.Status != domain.TaskHandoverPending ||
					work.Mandate.AuthorityGeneration != 1 || work.Assignment != nil || work.Mandate.AssigneeMemberID != previous.ID {
					t.Fatalf("ungranted handover changed authorization: %v, %+v", err, work)
				}
				return
			}
			if err != nil || work.Assignment == nil || work.Assignment.MemberID != next.ID || work.Mandate.AuthorityGeneration != 2 ||
				!slices.Equal(work.Mandate.GrantIDs, []domain.ID{matching.ID}) {
				t.Fatalf("handover did not retain exact directory scope: %v, %+v", err, work)
			}
			if !tc.hasUnrelated {
				return
			}
			const original = "keep the neighboring file"
			const name = "fixture.txt"
			path := filepath.Join(unrelated.ResolvedRoot, name)
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			run := startOfflineTask(t, f, start.Task.ID)
			replacement := "must stay outside the handover"
			_, err = policyMCP[domain.ArtifactVersion](t, libraryAPI(t, f), run.request.MCPToken, domain.ToolPublishArtifact,
				domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "unrelated-handover"},
					PublishInput: domain.PublishInput{Name: name, Content: &replacement, WriteGrantID: unrelated.ID, WritePath: name,
						ExpectedHash: key(original).PayloadSHA256}})
			content, readErr := os.ReadFile(path)
			if !errors.Is(err, domain.Forbidden) || readErr != nil || string(content) != original {
				t.Fatalf("unrelated directory changed during handover: write=%v, read=%v, content=%q", err, readErr, content)
			}
		})
	}
}

func TestRoutedDiscussionWithReadNeedUsesOnlyReadAuthority(t *testing.T) {
	const text = "先只读看看仓库，找出客户下载为何多了一列，暂时别改代码。"
	root := t.TempDir()
	f := newFixtureWithRouter(t, directoryRouter(func(string) directoryRoute {
		return directoryRoute{intent: routeproposal.Discuss, operation: domain.ReadOnlyInvestigation, limit: routeproposal.ReadOnly}
	}), root)
	member := f.member(t, "调查执行者", domain.Permanent)
	grant := grantDirectoryForRoute(t, f, member.ID, root, "chosen directory")
	authorizeRoutePolicy(t, f)
	const name = "fixture.txt"
	path := filepath.Join(root, name)
	const original = "sample to inspect"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	sent := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key("read investigation"))
	if sent.Task == nil || sent.Task.WorkspaceWrite || sent.Decision != nil {
		t.Fatalf("read investigation did not receive scoped read authority: %+v", sent)
	}
	run := startOfflineTask(t, f, sent.Task.ID)
	api := libraryAPI(t, f)
	read, err := policyMCP[domain.ToolReadArtifactResult](t, api, run.request.MCPToken, domain.ToolReadArtifact,
		domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: name})
	if err != nil || read.Text == nil || *read.Text != original {
		t.Fatalf("exact authorized root read failed: %v, %v", read.Text, err)
	}
	replacement := "advance beyond read-only"
	_, err = policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
		domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "readonly-route"},
			PublishInput: domain.PublishInput{Name: name, Content: &replacement, WriteGrantID: grant.ID, WritePath: name,
				ExpectedHash: key(original).PayloadSHA256}})
	got, readErr := os.ReadFile(path)
	if !errors.Is(err, domain.Forbidden) || readErr != nil || string(got) != original {
		t.Fatalf("read-only proposal acquired a write: %v, %v, %q", err, readErr, got)
	}
}

func TestRoutedMovedConstraintStillFencesOriginalMandate(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, fixedDirectoryRouter(domain.WorkspaceWrite), root)
	worker := f.member(t, "目录成员", domain.Permanent)
	grantDirectoryForRoute(t, f, worker.ID, root, "scope")
	authorizeRoutePolicy(t, f)
	source := f.message(t, domain.MessageInput{Content: "修复当前项目的测试"}, key("scoped work"))
	if source.Task == nil {
		t.Fatalf("authorized task missing: %+v", source)
	}
	scope := source.Message.Scope
	restrict := func(message string, limit domain.WorkDirectoryLimit) domain.TaskWorkInput {
		t.Helper()
		out, err := f.s.AddWorkInput(f.ctx, scope, source.Task.ID, domain.WorkInput{Content: message, Constraint: message,
			ConstraintMode: domain.AppendWorkConstraint, DirectoryLimit: limit}, key(message))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	denied := restrict("本轮不要读取任何目录", domain.WorkNoDirectory)
	safe := restrict("补充说明要写出原因", domain.WorkDirectoryUnchanged)
	other := domain.Thread{ID: "review-thread", Scope: f.scope, TopicKey: "review", Title: "复核", Status: domain.ThreadOpen, CreatedAt: source.Message.CreatedAt}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveThread(other) }); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: denied.SourceMessageID, ThreadID: other.ID}, key("move only restriction")); err != nil {
		t.Fatal(err)
	}
	var shown []domain.ThreadFact
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		shown, err = r.ThreadState(scope, source.Task.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(shown, func(fact domain.ThreadFact) bool { return fact.SourceMessageID == denied.SourceMessageID }) ||
		!slices.ContainsFunc(shown, func(fact domain.ThreadFact) bool { return fact.SourceMessageID == safe.SourceMessageID }) {
		t.Fatalf("timeline evidence unexpectedly exposed or discarded: %+v", shown)
	}
	if _, err := f.s.StartAttempt(f.ctx, scope, source.Task.ID, domain.AttemptInput{}, key("start after scope move")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("moving one of several constraints restored authority: %v", err)
	}
	const updated = "已复核本次约束，仍需修复当前项目"
	if _, err := f.s.AddWorkInput(f.ctx, scope, source.Task.ID, domain.WorkInput{Content: updated, Constraint: updated,
		ConstraintMode: domain.ReplaceWorkConstraint, DirectoryLimit: domain.WorkDirectoryUnchanged}, key("human reapproval")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.StartAttempt(f.ctx, scope, source.Task.ID, domain.AttemptInput{}, key("start after explicit replacement")); err != nil {
		t.Fatalf("legitimate replacement left original authority blocked: %v", err)
	}
}
