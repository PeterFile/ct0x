package store

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestScopeDeleteCleansDelegationTreeAndExecutionRoots(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	var nodeID domain.ExecutionNodeID
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		s, at := f.scope, f.at
		var err error
		nodeID, err = tx.DefaultExecutionNode()
		requireOK(t, err)
		requireOK(t, tx.SaveMember(domain.Member{
			ID: "reviewer", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			MemberInput: domain.MemberInput{Name: "reviewer", Role: "worker", Lifecycle: domain.Permanent},
			Status:      domain.MemberActive, JoinKind: domain.ManualJoin, CreatedAt: at,
		}))
		requireOK(t, tx.InsertGrant(domain.WorkspaceGrant{
			ID: "g-tree", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			GrantInput:   domain.GrantInput{MemberID: "owner", Root: "/repo", Scope: domain.ReadWrite},
			ResolvedRoot: "/repo", ResourceKey: "workspace:1:10", NodeID: nodeID, Status: domain.GrantActive, CreatedAt: at,
		}))
		mOwner, err := tx.InsertMessage(f.message("m-owner"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "d-owner", Scope: s, MessageID: mOwner.ID, RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "w-owner", Scope: s, DeliveryID: "d-owner", MemberID: "owner", Reason: "delivery", State: domain.WakeupClaimed, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveSession(domain.Session{ID: "sess-owner", Scope: s, MemberID: "owner", ProviderID: "codex", CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertTurn(domain.Turn{ID: "t-owner", Scope: s, MemberID: "owner", SessionID: "sess-owner", DeliveryID: "d-owner", WakeupID: "w-owner", ClaimToken: "t1", State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveTask(domain.Task{ID: "task-tree", ProjectID: s.ProjectID, ChannelID: s.ChannelID, Revision: 1,
			TaskInput: domain.TaskInput{Title: "委派树", Requirement: "验收", AssigneeMemberID: "owner", Kind: domain.CodingTask, WorkspaceWrite: true}, Status: domain.TaskOpen, CreatedAt: at}))
		requireOK(t, tx.InsertMandate(domain.Mandate{ID: "man-tree", Scope: s, TaskID: "task-tree", TaskRevision: 1, AuthorityGeneration: 1,
			AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: "委派树", Requirement: "验收", AssigneeMemberID: "owner", Status: domain.MandateActive, CreatedAt: at}))
		requireOK(t, tx.SaveAssignment(domain.Assignment{ID: "asn-tree", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskID: "task-tree", MandateID: "man-tree", MemberID: "owner", Status: domain.AssignmentActive, CreatedAt: at}))
		requireOK(t, tx.SaveAttempt(domain.Attempt{ID: "att-owner", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskID: "task-tree", TaskRevision: 1, AssignmentID: "asn-tree", ActorID: "owner", TurnID: "t-owner", State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}))

		mWorker, err := tx.InsertMessage(f.message("m-d1"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "d-d1", Scope: s, MessageID: mWorker.ID, RecipientMemberID: "worker", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "w-worker", Scope: s, DeliveryID: "d-d1", MemberID: "worker", Reason: "delegation:d1", TaskID: "task-tree", AssignmentID: "asn-tree", AttemptID: "att-worker", State: domain.WakeupClaimed, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertDelegation(domain.WorkDelegation{
			ID: "d1", Scope: s, TaskID: "task-tree", TaskRevision: 1, AssignmentID: "asn-tree", MandateID: "man-tree",
			AuthorityGeneration: 1, OwnerMemberID: "owner", DelegatorMemberID: "owner", Depth: 1, AuthorID: "owner",
			AuthorTurnID: "t-owner", AuthorAttemptID: "att-owner", DelegateMemberID: "worker", Question: "写子目录",
			NoticeMessageID: mWorker.ID, DeliveryID: "d-d1", Status: "active", CreatedAt: at, MaxDelegations: 4,
			DirectoryWrite: &domain.DelegationDirectoryRead{
				DelegationDirectoryInput: domain.DelegationDirectoryInput{GrantID: "g-tree", Path: "svc"},
				ParentRoot:               "/repo", ParentKey: "workspace:1:10", RootKey: "workspace:1:11",
				ResolvedRoot: "/repo/svc", NodeID: nodeID, Writable: true,
			},
		}))
		requireOK(t, tx.SaveSession(domain.Session{ID: "sess-worker", Scope: s, TaskID: "task-tree", MemberID: "worker", ProviderID: "codex", CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertTurn(domain.Turn{ID: "t-worker", Scope: s, TaskID: "task-tree", MemberID: "worker", SessionID: "sess-worker", DeliveryID: "d-d1", WakeupID: "w-worker", ClaimToken: "t2", State: domain.RunRunning, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveAttempt(domain.Attempt{ID: "att-worker", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskID: "task-tree", TaskRevision: 1, AssignmentID: "asn-tree", ActorID: "worker", TurnID: "t-worker", State: domain.RunRunning, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertTurnExecutionRoot(domain.TurnExecutionRoot{
			TurnID: "t-worker", NodeID: nodeID, ResourceKey: "workspace:1:11", Scope: s, AttemptID: "att-worker",
			MemberID: "worker", SourceGrantID: "g-tree", DelegationID: "d1", ResolvedRoot: "/repo/svc", CreatedAt: at,
		}))

		mRev, err := tx.InsertMessage(f.message("m-d2"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "d-d2", Scope: s, MessageID: mRev.ID, RecipientMemberID: "reviewer", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "w-rev", Scope: s, DeliveryID: "d-d2", MemberID: "reviewer", Reason: "delegation:d2", TaskID: "task-tree", AssignmentID: "asn-tree", AttemptID: "att-rev", State: domain.WakeupClaimed, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertDelegation(domain.WorkDelegation{
			ID: "d2", Scope: s, TaskID: "task-tree", TaskRevision: 1, AssignmentID: "asn-tree", MandateID: "man-tree",
			AuthorityGeneration: 1, OwnerMemberID: "owner", ParentDelegationID: "d1", DelegatorMemberID: "worker", Depth: 2, AuthorID: "worker",
			AuthorTurnID: "t-worker", AuthorAttemptID: "att-worker", DelegateMemberID: "reviewer", Question: "写子子目录",
			NoticeMessageID: mRev.ID, DeliveryID: "d-d2", Status: "active", CreatedAt: at, MaxDelegations: 4,
			DirectoryWrite: &domain.DelegationDirectoryRead{
				DelegationDirectoryInput: domain.DelegationDirectoryInput{GrantID: "g-tree", Path: "svc/api"},
				ParentRoot:               "/repo", ParentKey: "workspace:1:10", RootKey: "workspace:1:12",
				ResolvedRoot: "/repo/svc/api", NodeID: nodeID, Writable: true,
			},
		}))
		requireOK(t, tx.SaveSession(domain.Session{ID: "sess-rev", Scope: s, TaskID: "task-tree", MemberID: "reviewer", ProviderID: "codex", CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertTurn(domain.Turn{ID: "t-rev", Scope: s, TaskID: "task-tree", MemberID: "reviewer", SessionID: "sess-rev", DeliveryID: "d-d2", WakeupID: "w-rev", ClaimToken: "t3", State: domain.RunRunning, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveAttempt(domain.Attempt{ID: "att-rev", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskID: "task-tree", TaskRevision: 1, AssignmentID: "asn-tree", ActorID: "reviewer", TurnID: "t-rev", State: domain.RunRunning, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertClaim(domain.ResourceClaim{Key: "workspace:1:12", Scope: s, TurnID: "t-rev", AttemptID: "att-rev", MemberID: "reviewer", CreatedAt: at}))
		requireOK(t, tx.InsertTurnExecutionRoot(domain.TurnExecutionRoot{
			TurnID: "t-rev", NodeID: nodeID, ResourceKey: "workspace:1:12", Scope: s, AttemptID: "att-rev",
			MemberID: "reviewer", SourceGrantID: "g-tree", DelegationID: "d2", ResolvedRoot: "/repo/svc/api", CreatedAt: at,
		}))

		mReport, err := tx.InsertMessage(f.message("m-rep"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "d-rep", Scope: s, MessageID: mReport.ID, RecipientMemberID: "worker", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.InsertWorkReport(domain.WorkReport{
			ID: "rep-d2", Scope: s, TaskID: "task-tree", TaskRevision: 1, DelegationID: "d2",
			AssignmentID: "asn-tree", MandateID: "man-tree", MemberID: "reviewer", AuthorID: "reviewer",
			AuthorTurnID: "t-rev", AuthorAttemptID: "att-rev", Kind: "delivered", Report: "子委派写入完成",
			NoticeMessageID: mReport.ID, CreatedAt: at, DeliveryID: "d-rep", AuthorityGeneration: 1,
		}))
		for _, done := range []struct {
			turnID, sessionID, deliveryID, wakeupID, attemptID, memberID domain.ID
			token                                                        string
		}{
			{"t-worker", "sess-worker", "d-d1", "w-worker", "att-worker", "worker", "t2"},
			{"t-rev", "sess-rev", "d-d2", "w-rev", "att-rev", "reviewer", "t3"},
		} {
			rec := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: domain.ProcessIdentity{PID: 100, PGID: 100, StartedAt: "s", BootID: "b"}}
			requireOK(t, tx.UpdateTurn(domain.Turn{
				ID: done.turnID, Scope: s, TaskID: "task-tree", MemberID: done.memberID, SessionID: done.sessionID,
				DeliveryID: done.deliveryID, WakeupID: done.wakeupID, ClaimToken: done.token,
				State: domain.RunSucceeded, Receipt: &rec, CreatedAt: at, UpdatedAt: at,
			}, done.token))
			requireOK(t, tx.SaveAttempt(domain.Attempt{
				ID: done.attemptID, ProjectID: s.ProjectID, ChannelID: s.ChannelID,
				TaskID: "task-tree", TaskRevision: 1, AssignmentID: "asn-tree",
				ActorID: done.memberID, TurnID: done.turnID, State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at,
			}))
		}
		requireOK(t, tx.ReleaseClaims("t-rev"))
		return nil
	}))

	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.PurgeScope(domain.AuditEvent{
			ID: "purge-tree", Scope: domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID},
			ActorID: domain.LocalUser, Type: "scope_hard_deleted", EntityType: "channel", EntityID: f.scope.ChannelID,
			Payload: []byte(`{}`), CreatedAt: f.at.Add(time.Minute),
		}, string(f.scope.ChannelID))
	}))

	for _, query := range []string{
		`SELECT count(*) FROM task_work_delegations`,
		`SELECT count(*) FROM task_delegation_directory_reads`,
		`SELECT count(*) FROM turn_execution_roots`,
		`SELECT count(*) FROM task_work_reports`,
	} {
		var remaining int
		requireOK(t, f.db.readDB.QueryRow(query).Scan(&remaining))
		if remaining != 0 {
			t.Fatalf("%s = %d after PurgeScope, want 0", query, remaining)
		}
	}
	ic, fk, err := CheckIntegrityAndFK(f.db.writeDB)
	requireOK(t, err)
	if ic != "ok" || fk != 0 {
		t.Fatalf("integrity=%s fk=%d after PurgeScope", ic, fk)
	}
}

func TestTwoConnectionConcurrentDirectoryWriteLockContention(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "concurrent-locks.db")
	s1, err := Open(dbPath)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, s1.Close()) })
	s2, err := Open(dbPath)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, s2.Close()) })

	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var nodeID domain.ExecutionNodeID
	requireOK(t, s1.Update(t.Context(), func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		requireOK(t, err)
		nodeID, err = tx.DefaultExecutionNode()
		requireOK(t, err)
		requireOK(t, tx.InsertProject(domain.Project{ID: scope.ProjectID, WorkspaceID: w.ID, ProjectInput: domain.ProjectInput{Name: "p", PolicyTier: domain.AuthorizedWrite}, NodeID: nodeID, CreatedAt: at}))
		requireOK(t, tx.InsertChannel(domain.Channel{ID: scope.ChannelID, ProjectID: scope.ProjectID, ChannelInput: domain.ChannelInput{Name: "c"}, CreatedAt: at}))
		for _, id := range []domain.ID{"w1", "w2", "w3", "w4"} {
			requireOK(t, tx.SaveMember(domain.Member{ID: id, ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
				MemberInput: domain.MemberInput{Name: string(id), Role: "worker", Lifecycle: domain.Permanent}, Status: domain.MemberActive, JoinKind: domain.ManualJoin, CreatedAt: at}))
			msg, err := tx.InsertMessage(domain.Message{ID: "msg-" + id, Scope: scope, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "go", CreatedAt: at})
			requireOK(t, err)
			requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "del-" + id, Scope: scope, MessageID: msg.ID, RecipientMemberID: id, State: domain.DeliveryQueued, CreatedAt: at}))
			requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "wake-" + id, Scope: scope, DeliveryID: "del-" + id, MemberID: id, Reason: "delivery", State: domain.WakeupClaimed, CreatedAt: at, UpdatedAt: at}))
			requireOK(t, tx.SaveSession(domain.Session{ID: "sess-" + id, Scope: scope, MemberID: id, ProviderID: "codex", CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
			requireOK(t, tx.InsertTurn(domain.Turn{ID: "turn-" + id, Scope: scope, MemberID: id, SessionID: "sess-" + id, DeliveryID: "del-" + id, WakeupID: "wake-" + id, ClaimToken: "tok-" + string(id), State: domain.RunStarting, CreatedAt: at, UpdatedAt: at}))
		}
		requireOK(t, tx.SaveTask(domain.Task{ID: "task-lock", ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, Revision: 1,
			TaskInput: domain.TaskInput{Title: "并发锁", Requirement: "验收", AssigneeMemberID: "w1", Kind: domain.CodingTask, WorkspaceWrite: true}, Status: domain.TaskOpen, CreatedAt: at}))
		requireOK(t, tx.InsertMandate(domain.Mandate{ID: "man-lock", Scope: scope, TaskID: "task-lock", TaskRevision: 1, AuthorityGeneration: 1,
			AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: "并发锁", Requirement: "验收", AssigneeMemberID: "w1", Status: domain.MandateActive, CreatedAt: at}))
		requireOK(t, tx.SaveAssignment(domain.Assignment{ID: "asn-lock", ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
			TaskID: "task-lock", MandateID: "man-lock", MemberID: "w1", Status: domain.AssignmentActive, CreatedAt: at}))
		for _, id := range []domain.ID{"w1", "w2", "w3", "w4"} {
			requireOK(t, tx.SaveAttempt(domain.Attempt{ID: "att-" + id, ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
				TaskID: "task-lock", TaskRevision: 1, AssignmentID: "asn-lock", ActorID: id, TurnID: "turn-" + id, State: domain.RunStarting, CreatedAt: at, UpdatedAt: at}))
		}
		return nil
	}))

	claimIfFree := func(st *Store, member domain.ID, key, root string) error {
		return st.Update(t.Context(), func(tx domain.Transaction) error {
			held, err := tx.AllClaimedExecutionRoots()
			if err != nil {
				return err
			}
			for _, h := range held {
				if h.NodeID == nodeID && (h.ResourceKey == key || h.ResolvedRoot == root ||
					strings.HasPrefix(h.ResolvedRoot, root+"/") || strings.HasPrefix(root, h.ResolvedRoot+"/")) {
					return domain.Conflict
				}
			}
			if err := tx.InsertClaim(domain.ResourceClaim{Key: key, Scope: scope, TurnID: "turn-" + member, AttemptID: "att-" + member, MemberID: member, CreatedAt: at}); err != nil {
				return err
			}
			return tx.InsertTurnExecutionRoot(domain.TurnExecutionRoot{
				TurnID: "turn-" + member, NodeID: nodeID, ResourceKey: key, Scope: scope,
				AttemptID: "att-" + member, MemberID: member, ResolvedRoot: root, CreatedAt: at,
			})
		})
	}

	gate := make(chan struct{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-gate
		errs[0] = claimIfFree(s1, "w1", "workspace:1:99", "/repo/sub")
	}()
	go func() {
		defer wg.Done()
		<-gate
		errs[1] = claimIfFree(s2, "w2", "workspace:1:99", "/repo/sub")
	}()
	close(gate)
	wg.Wait()

	var okCount, conflictCount int
	for _, err := range errs {
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, domain.Conflict):
			conflictCount++
		default:
			t.Fatalf("unexpected concurrent claim error: %v", err)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("overlapping two-connection contention = (ok=%d, conflict=%d), errs=%v", okCount, conflictCount, errs)
	}
	disjointGate := make(chan struct{})
	disjointErrs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-disjointGate
		disjointErrs[0] = claimIfFree(s1, "w3", "workspace:1:101", "/repo/svc-a")
	}()
	go func() {
		defer wg.Done()
		<-disjointGate
		disjointErrs[1] = claimIfFree(s2, "w4", "workspace:1:102", "/repo/svc-b")
	}()
	close(disjointGate)
	wg.Wait()
	if disjointErrs[0] != nil || disjointErrs[1] != nil {
		t.Fatalf("disjoint concurrent directory claims failed: %v", disjointErrs)
	}
	requireOK(t, s2.View(t.Context(), func(r domain.Reader) error {
		held, err := r.AllClaimedExecutionRoots()
		requireOK(t, err)
		if len(held) != 3 {
			t.Fatalf("claimed roots count after contention = %d (%+v), want 3", len(held), held)
		}
		return nil
	}))
}

func TestScopeDeleteCleansDelegationDirectoryReads(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	s, at := f.scope, f.at
	task := domain.Task{ID: "task", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
		TaskInput: domain.TaskInput{Title: "任务", Requirement: "完成", AssigneeMemberID: "owner", Kind: domain.CodingTask},
		Revision:  1, Status: domain.TaskOpen, CreatedAt: at}
	mandate := domain.Mandate{ID: "mandate", Scope: s, TaskID: task.ID, TaskRevision: 1, AuthorityGeneration: 1,
		AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: "任务", Requirement: "完成",
		AssigneeMemberID: "owner", Status: domain.MandateActive, CreatedAt: at}
	assignment := domain.Assignment{ID: "assignment", ProjectID: s.ProjectID, ChannelID: s.ChannelID, TaskID: task.ID, MandateID: mandate.ID,
		MemberID: "owner", Status: domain.AssignmentActive, CreatedAt: at}
	turn := domain.Turn{ID: "turn", Scope: s, MemberID: "owner", SessionID: "session", DeliveryID: "delivery", WakeupID: "wake",
		ClaimToken: "claim", State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}
	attempt := domain.Attempt{ID: "attempt", ProjectID: s.ProjectID, ChannelID: s.ChannelID, TaskID: task.ID, TaskRevision: 1,
		AssignmentID: assignment.ID, ActorID: "owner", TurnID: turn.ID, State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}
	grant := domain.WorkspaceGrant{ID: "grant", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
		GrantInput:   domain.GrantInput{MemberID: "owner", Root: "/tmp/work", Scope: domain.ReadOnly},
		ResolvedRoot: "/tmp/work", ResourceKey: "workspace:physical", Status: domain.GrantActive, CreatedAt: at}

	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		node, err := tx.DefaultExecutionNode()
		requireOK(t, err)
		grant.NodeID = node
		requireOK(t, tx.InsertPolicy(domain.Policy{ID: "policy", Scope: s, Revision: 1, CreatedAt: at,
			PolicyInput: domain.PolicyInput{Tier: domain.ReadOnlyCollab, MaxAdmissions: 4, MaxInviteHops: 2, MaxMembers: 10}}))
		m, err := tx.InsertMessage(f.message("trigger"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: turn.DeliveryID, Scope: s, MessageID: m.ID,
			RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.AcceptDelivery(turn.DeliveryID, at))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: turn.WakeupID, Scope: s, DeliveryID: turn.DeliveryID, MemberID: "owner",
			State: domain.WakeupSettled, Reason: "delivery", CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveSession(domain.Session{ID: turn.SessionID, Scope: s, MemberID: "owner", ProviderID: "codex",
			CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertTurn(turn))
		requireOK(t, tx.InsertGrant(grant))
		requireOK(t, tx.SaveTask(task))
		requireOK(t, tx.InsertMandate(mandate))
		requireOK(t, tx.SaveAssignment(assignment))
		requireOK(t, tx.SaveAttempt(attempt))
		notice, err := tx.InsertMessage(f.message("delegate-notice"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "delegate-delivery", Scope: s, MessageID: notice.ID,
			RecipientMemberID: "worker", State: domain.DeliveryQueued, CreatedAt: at}))
		return tx.InsertDelegation(domain.WorkDelegation{ID: "delegation", Scope: s, TaskID: task.ID, TaskRevision: 1,
			AssignmentID: assignment.ID, MandateID: mandate.ID, AuthorityGeneration: 1, OwnerMemberID: "owner",
			AuthorTurnID: turn.ID, AuthorAttemptID: attempt.ID, DelegateMemberID: "worker", Question: "查证目录",
			DirectoryRead: &domain.DelegationDirectoryRead{
				DelegationDirectoryInput: domain.DelegationDirectoryInput{GrantID: grant.ID, Path: "sub"},
				ParentRoot:               "/tmp/work",
				ParentKey:                "workspace:physical",
				RootKey:                  "workspace:sub",
			},
			NoticeMessageID: notice.ID, CreatedAt: at, DeliveryID: "delegate-delivery", MaxDelegations: 4})
	}))

	var count int
	requireOK(t, f.db.readDB.QueryRow(`SELECT COUNT(*) FROM task_delegation_directory_reads WHERE delegation_id='delegation'`).Scan(&count))
	if count != 1 {
		t.Fatalf("delegation directory read rows before purge = %d, want 1", count)
	}

	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.PurgeScope(domain.AuditEvent{
			ID: "purge-receipt", Scope: domain.Scope{ProjectID: s.ProjectID, ChannelID: s.ChannelID}, ActorID: domain.LocalUser,
			Type: "scope_hard_deleted", EntityType: "channel", EntityID: s.ChannelID, Payload: []byte(`{}`), CreatedAt: at,
		}, string(s.ChannelID))
	}))

	requireOK(t, f.db.readDB.QueryRow(`SELECT COUNT(*) FROM task_delegation_directory_reads WHERE delegation_id='delegation'`).Scan(&count))
	if count != 0 {
		t.Fatalf("delegation directory read rows after purge = %d, want 0", count)
	}
}
