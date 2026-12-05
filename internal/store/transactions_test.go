package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type testFixture struct {
	db    *Store
	ctx   context.Context
	scope domain.Scope
	at    time.Time
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newFixture(t *testing.T) testFixture {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.sqlite"))
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, db.Close()) })
	return testFixture{db: db, ctx: context.Background(), scope: domain.Scope{ProjectID: "p", ChannelID: "c", ThreadID: "t"},
		at: time.Date(2026, 12, 2, 1, 2, 3, 4, time.UTC)}
}

func (f testFixture) seed(t *testing.T) {
	t.Helper()
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		requireOK(t, err)
		if w.ID == "" || w.Name == "" {
			t.Fatalf("workspace = %+v", w)
		}
		node, err := tx.DefaultExecutionNode()
		requireOK(t, err)
		for _, id := range []domain.ID{f.scope.ProjectID, "other"} {
			requireOK(t, tx.InsertProject(domain.Project{ID: id, WorkspaceID: w.ID, ProjectInput: domain.ProjectInput{Name: string(id), PolicyTier: domain.ChatOnly},
				NodeID: node, CreatedAt: f.at}))
		}
		for _, s := range []domain.Scope{f.scope, {ProjectID: "p", ChannelID: "c2", ThreadID: "t2"}, {ProjectID: "other", ChannelID: "oc", ThreadID: "ot"}} {
			requireOK(t, tx.InsertChannel(domain.Channel{ID: s.ChannelID, ProjectID: s.ProjectID, ChannelInput: domain.ChannelInput{Name: string(s.ChannelID)}, CreatedAt: f.at}))
			requireOK(t, tx.SaveThread(domain.Thread{ID: s.ThreadID, Scope: s, TopicKey: "main", Status: domain.ThreadOpen, CreatedAt: f.at}))
		}
		for _, id := range []domain.ID{"owner", "worker"} {
			requireOK(t, tx.SaveMember(domain.Member{ID: id, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
				MemberInput: domain.MemberInput{Name: string(id), Role: "worker", Lifecycle: domain.Permanent}, Status: domain.MemberActive,
				JoinKind: domain.ManualJoin, CreatedAt: f.at}))
		}
		return nil
	}))
}

func (f testFixture) message(id domain.ID) domain.Message {
	return domain.Message{ID: id, Scope: f.scope, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: string(id), CreatedAt: f.at}
}

func TestTypedRepositoryReadSnapshotAndScopedPages(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		page, err := r.Projects(domain.PageQuery{Limit: 1})
		requireOK(t, err)
		if len(page.Items) != 1 || page.Items[0].ID != "p" || page.NextCursor == "" {
			t.Fatalf("project page = %+v", page)
		}
		next, err := r.Projects(domain.PageQuery{Before: page.NextCursor, Limit: 1})
		requireOK(t, err)
		if len(next.Items) != 1 || next.Items[0].ID != "other" || next.NextCursor != "" {
			t.Fatalf("next project page = %+v", next)
		}
		_, err = r.Projects(domain.PageQuery{Before: "bad cursor"})
		if !errors.Is(err, domain.Invalid) {
			t.Fatalf("cursor error = %v", err)
		}
		initial, err := r.History(f.scope, domain.HistoryQuery{})
		requireOK(t, err)
		if len(initial.Items) != 0 {
			t.Fatalf("initial history = %+v", initial)
		}
		requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
			for _, id := range []domain.ID{"one", "two", "three"} {
				_, err := tx.InsertMessage(f.message(id))
				requireOK(t, err)
			}
			return nil
		}))
		same, err := r.History(f.scope, domain.HistoryQuery{})
		requireOK(t, err)
		if len(same.Items) != 0 {
			t.Fatalf("snapshot changed = %+v", same)
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		page, err := r.History(f.scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 2}})
		requireOK(t, err)
		if len(page.Items) != 2 || page.Items[0].ID != "three" || page.Items[1].ID != "two" || page.NextCursor == "" {
			t.Fatalf("history page = %+v", page)
		}
		next, err := r.History(f.scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Before: page.NextCursor, Limit: 2}})
		requireOK(t, err)
		if len(next.Items) != 1 || next.Items[0].ID != "one" || next.NextCursor != "" {
			t.Fatalf("next history = %+v", next)
		}
		for _, s := range []domain.Scope{{ProjectID: "other", ChannelID: "c"}, {ProjectID: "p", ChannelID: "c2"}, {ProjectID: "p", ChannelID: "c", ThreadID: "t2"}} {
			if _, err := r.Message(s, "two"); !errors.Is(err, domain.NotFound) {
				t.Fatalf("message scope %+v error = %v", s, err)
			}
		}
		return nil
	}))
}

func TestAtomicPersistIdempotentRetryAndStaleClaimTokenFence(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	key := domain.IdempotencyRecord{Operation: "send", ActorID: domain.LocalUser, ScopeID: f.scope.ChannelID,
		Key: "once", PayloadSHA256: strings.Repeat("a", 64), RecordID: "one", Result: []byte(`{"message_id":"one"}`), CreatedAt: f.at}
	turn := domain.Turn{ID: "turn", Scope: f.scope, MemberID: "owner", DeliveryID: "d", WakeupID: "w", ClaimToken: "token-1", State: domain.RunStarting,
		CreatedAt: f.at, UpdatedAt: f.at}
	del := domain.Delivery{ID: turn.DeliveryID, Scope: f.scope, MessageID: key.RecordID, RecipientMemberID: turn.MemberID, State: domain.DeliveryQueued, CreatedAt: f.at}
	wake := domain.Wakeup{ID: turn.WakeupID, Scope: f.scope, DeliveryID: del.ID, MemberID: turn.MemberID, State: domain.WakeupPending,
		Reason: "delivery", CreatedAt: f.at, UpdatedAt: f.at}
	withMessage := func(tx domain.Transaction) error {
		prior, err := tx.ReserveIdempotency(key)
		requireOK(t, err)
		if prior != nil {
			t.Fatalf("unexpected reservation %+v", prior)
		}
		_, err = tx.InsertMessage(f.message(key.RecordID))
		requireOK(t, err)
		return nil
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, withMessage(tx))
		invalid := del
		invalid.Scope.ChannelID = "c2"
		return tx.InsertDelivery(invalid)
	}); !errors.Is(err, domain.Invalid) {
		t.Fatalf("cross-scope delivery error = %v", err)
	}
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		if _, err := r.Message(f.scope, key.RecordID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("rolled back message lookup = %v", err)
		}
		return nil
	}))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, withMessage(tx))
		requireOK(t, tx.InsertDelivery(del))
		requireOK(t, tx.SaveWakeup(wake))
		requireOK(t, tx.InsertTurn(turn))
		requireOK(t, tx.InsertClaim(domain.ResourceClaim{Key: "workspace:physical", Scope: f.scope, TurnID: turn.ID, MemberID: turn.MemberID, CreatedAt: f.at}))
		return tx.CompleteIdempotency(key)
	}))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		prior, err := tx.ReserveIdempotency(key)
		requireOK(t, err)
		if prior == nil || !reflect.DeepEqual(*prior, key) {
			t.Fatalf("replay = %+v, want %+v", prior, key)
		}
		bad := key
		bad.PayloadSHA256 = strings.Repeat("b", 64)
		if _, err := tx.ReserveIdempotency(bad); !errors.Is(err, domain.Conflict) {
			t.Fatalf("payload mismatch error = %v", err)
		}
		turn.ClaimToken = "token-2"
		turn.State = domain.RunUnknown
		requireOK(t, tx.UpdateTurn(turn, "token-1"))
		requireOK(t, tx.ReleaseClaims(turn.ID))
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		unknown, err := r.UnknownAttempts(domain.Scope{}, domain.PageQuery{})
		requireOK(t, err)
		if len(unknown.Items) != 1 || unknown.Items[0].ID != turn.ID || unknown.Items[0].TurnID != turn.ID ||
			unknown.Items[0].TaskID != "" || unknown.Items[0].State != domain.RunUnknown {
			t.Fatalf("global unknown attempts = %+v", unknown)
		}
		scoped, err := r.UnknownAttempts(domain.Scope{ProjectID: "other"}, domain.PageQuery{})
		requireOK(t, err)
		if len(scoped.Items) != 0 {
			t.Fatalf("cross-project unknown attempts = %+v", scoped)
		}
		runs, err := r.AgentRuns(domain.Scope{}, "", domain.PageQuery{})
		requireOK(t, err)
		if len(runs.Items) != 1 || runs.Items[0].ID != turn.ID {
			t.Fatalf("global runs = %+v", runs)
		}
		return nil
	}))
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		stale := turn
		stale.State = domain.RunSucceeded
		return tx.UpdateTurn(stale, "token-1")
	}); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("stale update error = %v", err)
	}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		actual, err := tx.Turn(turn.ID)
		requireOK(t, err)
		claims, err := tx.Claims(turn.ID)
		requireOK(t, err)
		if actual.State != domain.RunUnknown || len(claims) != 1 {
			t.Fatalf("unknown turn=%+v claims=%+v", actual, claims)
		}
		turn.State = domain.RunFailedReconciled
		turn.Receipt = &domain.ExecutionReceipt{State: turn.State, Usage: &domain.Usage{InputTokens: 10, CacheReadTokens: 7, OutputTokens: 3},
			FirstCallUsage: &domain.Usage{InputTokens: 5, CacheReadTokens: 2, OutputTokens: 1}}
		requireOK(t, tx.UpdateTurn(turn, "token-2"))
		return tx.ReleaseClaims(turn.ID)
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		run, err := r.AgentRun(turn.ID)
		requireOK(t, err)
		claims, err := r.Claims(turn.ID)
		requireOK(t, err)
		if !reflect.DeepEqual(run.Receipt, turn.Receipt) || run.Trigger == nil || run.Trigger.ID != key.RecordID || len(claims) != 0 {
			t.Fatalf("terminal run=%+v claims=%+v", run, claims)
		}
		return nil
	}))
}

func TestRepositoryPersistsTaskExecutionAndArtifactReceipts(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s, at := f.scope, f.at
	task := domain.Task{ID: "task", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
		TaskInput: domain.TaskInput{Title: "任务", Acceptance: "完成", AssigneeMemberID: "owner", Kind: domain.CodingTask},
		Revision:  1, Status: domain.TaskOpen, CreatedAt: at}
	mandate := domain.Mandate{ID: "mandate", Scope: s, TaskID: task.ID, TaskRevision: 1, AuthorityGeneration: 1,
		AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: "任务", Acceptance: "完成",
		AssigneeMemberID: "owner", Status: domain.MandateActive, CreatedAt: at}
	assignment := domain.Assignment{ID: "assignment", ProjectID: s.ProjectID, ChannelID: s.ChannelID, TaskID: task.ID, MandateID: mandate.ID,
		MemberID: "owner", Status: domain.AssignmentActive, CreatedAt: at}
	turn := domain.Turn{ID: "turn", Scope: s, MemberID: "owner", SessionID: "session", DeliveryID: "delivery", WakeupID: "wake",
		ClaimToken: "claim", State: domain.RunRunning, CreatedAt: at, UpdatedAt: at}
	attempt := domain.Attempt{ID: "attempt", ProjectID: s.ProjectID, ChannelID: s.ChannelID, TaskID: task.ID, TaskRevision: 1,
		AssignmentID: assignment.ID, ActorID: "owner", TurnID: turn.ID, State: domain.RunRunning,
		Worktree: &domain.Worktree{Path: "/tmp/work", BaseCommit: "base", State: domain.WorktreeActive}, CreatedAt: at, UpdatedAt: at}
	artifact := domain.Artifact{ID: "artifact", ProjectID: s.ProjectID, ChannelID: s.ChannelID, Name: "成果", CurrentVersionID: "version", CreatedAt: at}
	ref := domain.ArtifactRef{ArtifactID: artifact.ID, VersionID: artifact.CurrentVersionID}
	submission := domain.Submission{ID: "submission", TaskID: task.ID, TaskRevision: 1, SubmittedBy: "owner", CreatedAt: at,
		SubmissionInput: domain.SubmissionInput{AttemptID: attempt.ID, Summary: "证据", Artifacts: []domain.ArtifactRef{ref}}}
	grant := domain.WorkspaceGrant{ID: "grant", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
		GrantInput:   domain.GrantInput{MemberID: "owner", Root: "/tmp/work", Scope: domain.ReadWrite},
		ResolvedRoot: "/tmp/work", ResourceKey: "workspace:physical", Status: domain.GrantActive, CreatedAt: at}
	report := domain.WorkReport{ID: "report", Scope: s, TaskID: task.ID, TaskRevision: 1, AssignmentID: assignment.ID, MandateID: mandate.ID,
		MemberID: "owner", AuthorTurnID: turn.ID, AuthorAttemptID: attempt.ID, Report: "回交", Artifacts: []domain.ArtifactRef{ref},
		NoticeMessageID: "report-notice", CreatedAt: at, CoordinatorMemberID: "worker", AuthorityGeneration: 1}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		requireOK(t, err)
		requireOK(t, tx.SaveProfile(domain.AgentProfile{ID: "profile", WorkspaceID: w.ID, CreatedAt: at, UpdatedAt: at,
			ProfileInput: domain.ProfileInput{Name: "模板", Role: "worker", ProviderID: "codex", Skills: []string{"skill"}}}))
		requireOK(t, tx.InsertPolicy(domain.Policy{ID: "policy", Scope: s, Revision: 1, CreatedAt: at,
			PolicyInput: domain.PolicyInput{Tier: domain.ReadOnlyCollab, MaxAdmissions: 4, MaxInviteHops: 2, MaxMembers: 10}}))
		m, err := tx.InsertMessage(f.message("trigger"))
		requireOK(t, err)
		requireOK(t, tx.InsertThreadFact(domain.ThreadFact{Scope: s, Revision: 1, Kind: domain.ThreadGoal, Content: "目标",
			SourceMessageID: m.ID, SourceSequence: m.Sequence, ConfirmedAt: at}))
		requireOK(t, tx.SaveDispatch(domain.DispatchIntent{SourceID: "source", Scope: s, MessageID: m.ID, State: "pending", CreatedAt: at}))
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: turn.DeliveryID, Scope: s, MessageID: m.ID,
			RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.AcceptDelivery(turn.DeliveryID, at))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: turn.WakeupID, Scope: s, DeliveryID: turn.DeliveryID, MemberID: "owner",
			State: domain.WakeupPending, Reason: "delivery", CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveSession(domain.Session{ID: turn.SessionID, Scope: s, MemberID: "owner", ProviderID: "codex",
			CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertTurn(turn))
		requireOK(t, tx.InsertExplanation(s, "owner", "explanation-key", domain.RunExplanation{TurnID: turn.ID, Text: "说明", CreatedAt: at}))
		requireOK(t, tx.InsertSkill(domain.SkillSnapshot{ID: "skill", ProjectID: s.ProjectID, ChannelID: s.ChannelID, Name: "skill",
			Source: "project_draft", SourceURI: "skills/one", ContentSHA256: strings.Repeat("a", 64), Content: "技能", CreatedAt: at}))
		requireOK(t, tx.BindSkill(turn.ID, "skill", at))
		node, err := tx.DefaultExecutionNode()
		requireOK(t, err)
		grant.NodeID = node
		requireOK(t, tx.InsertGrant(grant))
		requireOK(t, tx.SaveTask(task))
		requireOK(t, tx.LinkTask(s, task.ID, at))
		requireOK(t, tx.InsertMandate(mandate))
		requireOK(t, tx.SaveAssignment(assignment))
		requireOK(t, tx.SaveAttempt(attempt))
		input := domain.TaskWorkInput{ID: "input", Scope: s, Content: "追加上下文", TaskID: task.ID, TaskRevision: 1, AssignmentID: assignment.ID,
			MandateID: mandate.ID, WorkerMemberID: "owner", Status: "pending", CreatedAt: at}
		requireOK(t, tx.InsertWorkInput(input))
		requireOK(t, tx.InsertConstraintImpact(s, domain.ConstraintImpact{ID: "impact", InputID: input.ID, TaskID: task.ID, TaskRevision: 1,
			SourceTaskID: task.ID, Kind: "cancel_requested", RefID: attempt.ID, CreatedAt: at}))
		op, err := tx.SaveOperation(domain.WorkspaceOperation{ID: "op", ProjectID: s.ProjectID, ChannelID: s.ChannelID, TaskID: task.ID,
			TaskRevision: 1, AssignmentID: assignment.ID, AttemptID: attempt.ID, TurnID: turn.ID, MemberID: "owner", ResourceKey: grant.ResourceKey,
			IdempotencyKey: "write", Path: "note", Kind: "create", AfterHash: strings.Repeat("a", 64), Outcome: domain.OperationPending, CreatedAt: at})
		requireOK(t, err)
		op.Outcome = domain.OperationDone
		op.FinishedAt = &at
		final, err := tx.SaveOperation(op)
		requireOK(t, err)
		if final.Sequence != op.Sequence || final.Sequence <= 0 {
			t.Fatalf("operation sequence %d -> %d", op.Sequence, final.Sequence)
		}
		requireOK(t, tx.SaveArtifact(artifact))
		requireOK(t, tx.InsertArtifactVersion(s, domain.ArtifactVersion{ID: ref.VersionID, ArtifactID: ref.ArtifactID, AuthorID: "owner",
			SourceTaskID: task.ID, SourceOperationID: op.ID, BlobHash: op.AfterHash, Applied: true, CreatedAt: at}))
		requireOK(t, tx.InsertArtifactGrant(domain.ArtifactReadGrant{ID: "artifact-grant", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			ArtifactReadGrantInput: domain.ArtifactReadGrantInput{ThreadID: s.ThreadID, RecipientMemberID: "worker", ArtifactID: ref.ArtifactID, VersionID: ref.VersionID}, CreatedAt: at}))
		requireOK(t, tx.InsertSubmission(s, submission))
		requireOK(t, tx.InsertVerification(s, domain.Verification{ID: "verification", TaskID: task.ID, VerifierID: "worker", CreatedAt: at,
			VerificationInput: domain.VerificationInput{SubmissionID: submission.ID, Kind: "manual", Outcome: domain.VerificationPassed, Evidence: "已验证"}}))
		requireOK(t, tx.InsertReview(s, domain.Review{ID: "review", TaskID: task.ID, TaskRevision: 1, ReviewedBy: domain.LocalUser, CreatedAt: at,
			ReviewInput: domain.ReviewInput{SubmissionID: submission.ID, Outcome: domain.ReviewAccepted}}))
		child := task
		child.ID = "child"
		requireOK(t, tx.SaveTask(child))
		requireOK(t, tx.SaveDependency(s, domain.Dependency{TaskID: child.ID, DependencyInput: domain.DependencyInput{DependencyTaskID: task.ID,
			ReadyWhen: domain.DependencyAccepted, Pin: &domain.DependencyPin{ArtifactRef: ref, SubmissionID: submission.ID, TaskRevision: 1}}, CreatedAt: at}))
		x := domain.ProjectExperience{ID: "experience", ProjectID: s.ProjectID, ConfirmedAt: at, SelectedAt: at,
			ExperienceInput: domain.ExperienceInput{ChannelID: s.ChannelID, ThreadID: s.ThreadID, Problem: "问题", Decision: "决定", Component: "模块",
				ApplicableVersion: "1", OriginalMessageID: m.ID, ReviewID: "review", SubmissionID: submission.ID, TaskID: task.ID, Artifact: &ref}}
		requireOK(t, tx.SaveExperience(x))
		d := domain.Decision{ID: "decision", Scope: s, Kind: domain.GeneralDecision, Relay: "origin_thread", Status: domain.DecisionOpen,
			SourceMessageID: m.ID, AuthorMemberID: domain.Platform, Version: 1,
			Question: domain.DecisionQuestion{Text: "继续？"}, CreatedAt: at}
		requireOK(t, tx.SaveDecision(d))
		d.Version = 2
		d.Question.Text = "结束？"
		requireOK(t, tx.SaveDecision(d))
		n, err := tx.InsertMessage(f.message(report.NoticeMessageID))
		requireOK(t, err)
		d.Status, d.AnswerID, d.AnswerText, d.AnswerMessageID, d.AnsweredAt = domain.DecisionAnswered, "answer", "继续", n.ID, &at
		requireOK(t, tx.SaveDecision(d))
		requireOK(t, tx.InsertWorkReport(report))
		delegationNotice, err := tx.InsertMessage(f.message("delegate-notice"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "delegate-delivery", Scope: s, MessageID: delegationNotice.ID,
			RecipientMemberID: "worker", State: domain.DeliveryQueued, CreatedAt: at}))
		return tx.InsertDelegation(domain.WorkDelegation{ID: "delegation", Scope: s, TaskID: task.ID, TaskRevision: 1, AssignmentID: assignment.ID,
			MandateID: mandate.ID, AuthorityGeneration: 1, OwnerMemberID: "owner", AuthorTurnID: turn.ID, AuthorAttemptID: attempt.ID,
			DelegateMemberID: "worker", Question: "查证", Artifacts: []domain.ArtifactRef{ref}, NoticeMessageID: delegationNotice.ID,
			CreatedAt: at, DeliveryID: "delegate-delivery", MaxDelegations: 4})
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		x, err := r.AgentRun(turn.ID)
		requireOK(t, err)
		if x.Trust != domain.TrustedLocal || x.Attempt == nil || !reflect.DeepEqual(x.Attempt.Worktree, attempt.Worktree) ||
			x.PublicExplanation != "说明" || len(x.Skills) != 1 || x.Skills[0].Content != "技能" ||
			len(x.Operations) != 1 || x.Operations[0].Outcome != domain.OperationDone {
			t.Fatalf("run = %+v", x)
		}
		result, err := r.Submission(s, submission.ID)
		requireOK(t, err)
		if !reflect.DeepEqual(result.Artifacts, submission.Artifacts) {
			t.Fatalf("submission = %+v", result)
		}
		d, err := r.Decision("decision")
		requireOK(t, err)
		if d.Status != domain.DecisionAnswered || d.Version != 2 || d.Question.Text != "结束？" {
			t.Fatalf("decision = %+v", d)
		}
		delegation, err := r.Delegation(s, "delegation")
		requireOK(t, err)
		if delegation.NoticeMessageID != "delegate-notice" || delegation.Status != "active" || !reflect.DeepEqual(delegation.Artifacts, submission.Artifacts) {
			t.Fatalf("delegation = %+v", delegation)
		}
		task, err := r.Task(s, task.ID)
		requireOK(t, err)
		if task.Mandate == nil || task.Assignment == nil || len(task.Impacts) != 1 {
			t.Fatalf("task details = %+v", task)
		}
		return nil
	}))
}

func TestCorrectedHistoryKeepsOriginAndEffectiveThreadSeparate(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	destination := f.scope
	destination.ThreadID = "destination"
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		requireOK(t, tx.SaveThread(domain.Thread{ID: destination.ThreadID, Scope: destination, TopicKey: "destination", Status: domain.ThreadOpen, CreatedAt: f.at}))
		original, err := tx.InsertMessage(f.message("original"))
		requireOK(t, err)
		command, err := tx.InsertMessage(f.message("command"))
		requireOK(t, err)
		c, err := tx.InsertCorrection(domain.ThreadCorrection{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID,
			ThreadCorrectionInput: domain.ThreadCorrectionInput{MessageID: original.ID, ThreadID: destination.ThreadID}, CreatedAt: f.at}, command.ID)
		requireOK(t, err)
		if c.ID <= 0 || c.PreviousThreadID != f.scope.ThreadID {
			t.Fatalf("correction = %+v", c)
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		original, err := r.History(f.scope, domain.HistoryQuery{})
		requireOK(t, err)
		if len(original.Items) != 1 || original.Items[0].ID != "command" {
			t.Fatalf("origin history = %+v", original)
		}
		moved, err := r.History(destination, domain.HistoryQuery{})
		requireOK(t, err)
		if len(moved.Items) != 1 || moved.Items[0].ID != "original" || moved.Items[0].ThreadID != f.scope.ThreadID ||
			moved.Items[0].EffectiveThreadID != destination.ThreadID {
			t.Fatalf("destination history = %+v", moved)
		}
		return nil
	}))
}

func TestDiscussionRetainsBudgetAndResolvesWithinItsScope(t *testing.T) {
	t.Parallel()
	db := seedContractFixture(t, filepath.Join(t.TempDir(), "discussion.db"))
	defer db.Close()
	ctx := context.Background()
	scope := domain.Scope{ProjectID: "p1", ChannelID: "c1", ThreadID: "th1"}
	now := time.Now().UTC()

	err := db.Update(ctx, func(tx domain.Transaction) error {
		err := tx.InsertDiscussion(domain.Discussion{
			Scope: scope, OriginMessageID: "msg1", RootInviterID: "m_coord",
			MaxInviteHops: 2, MaxTargetedWakes: 3, CreatedAt: now,
		})
		if err != nil {
			return err
		}
		return tx.InsertDiscussionEvent(domain.DiscussionEvent{
			Scope: scope, OriginMessageID: "msg1", MessageID: "msg2", SourceMessageID: "msg1",
			ActorID: "m_coord", RecipientID: "m_temp", DeliveryID: "del2", Kind: domain.DiscussionInvite, CreatedAt: now,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(ctx, func(tx domain.Transaction) error {
		return tx.InsertDiscussionEvent(domain.DiscussionEvent{
			Scope: scope, OriginMessageID: "msg1", MessageID: "msg3", SourceMessageID: "msg2",
			ActorID: "m_temp", RelatedInvitationID: "msg2", Kind: domain.DiscussionResolve, CreatedAt: now,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	err = db.View(ctx, func(reader domain.Reader) error {
		discussion, err := reader.Discussion(scope, "msg3")
		if err != nil {
			return err
		}
		if discussion.OriginMessageID != "msg1" || discussion.LatestInvitationID != "msg2" ||
			discussion.MaxInviteHops != 2 || discussion.MaxTargetedWakes != 3 ||
			discussion.Step != 2 || discussion.InviteHops != 1 || discussion.TargetedWakes != 1 || !discussion.Closed {
			t.Fatalf("unexpected discussion after resolve: %+v", discussion)
		}
		_, err = reader.Discussion(domain.Scope{ProjectID: "p1", ChannelID: "c2"}, "msg3")
		if !errors.Is(err, domain.NotFound) {
			t.Fatalf("discussion visible from outside its channel: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestThreadStateReplacesOnlyTheMatchingFactSlot(t *testing.T) {
	t.Parallel()
	db := seedContractFixture(t, filepath.Join(t.TempDir(), "thread-slots.db"))
	defer db.Close()
	ctx := context.Background()
	scope := domain.Scope{ProjectID: "p1", ChannelID: "c1", ThreadID: "th1"}
	err := db.Update(ctx, func(tx domain.Transaction) error {
		at := time.Now().UTC()
		for _, fact := range []domain.ThreadFact{
			{Scope: scope, Slot: 0, Revision: 1, Kind: domain.ThreadGoal, Content: "原目标", SourceSequence: 1, ConfirmedAt: at},
			{Scope: scope, Slot: 1, Revision: 2, Kind: domain.ThreadConstraint, Content: "兼容旧版 CSV", SourceSequence: 2, ConfirmedAt: at},
			{Scope: scope, Slot: 0, Revision: 3, Kind: domain.ThreadGoal, Content: "新目标", SourceSequence: 3, ConfirmedAt: at},
		} {
			if err := tx.InsertThreadFact(fact); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = db.View(ctx, func(reader domain.Reader) error {
		facts, err := reader.ThreadState(scope, "")
		if err != nil {
			return err
		}
		if len(facts) != 2 || facts[0].Content != "新目标" || facts[1].Content != "兼容旧版 CSV" {
			t.Fatalf("unexpected current facts: %+v", facts)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
