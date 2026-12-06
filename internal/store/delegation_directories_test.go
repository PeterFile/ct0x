package store

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestScopeDeleteCleansDelegationDirectoryReads(t *testing.T) {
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
		requireOK(t, tx.LinkTask(s, task.ID, at))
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
