package store

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestWorkspaceEffectsMigrationRetainsR8OperationAndArtifactLink(t *testing.T) {
	checkWorkspaceOperationMigration(t, workspaceEffectsSourceRevision)
}

func TestWorkspaceMoveMigrationRetainsR9OperationAndArtifactLink(t *testing.T) {
	checkWorkspaceOperationMigration(t, workspaceMoveSourceRevision)
}

func TestWorkspaceDeleteMigrationRetainsR10RenameOperation(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	var databasePath string
	requireOK(t, f.db.readDB.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&databasePath))
	before := strings.Repeat("a", 64)
	r10Plan := `{"Root":{"Path":".","Dev":1,"Ino":1},"SourceParent":{"Path":".","Dev":1,"Ino":1},"DestinationParent":{"Path":".","Dev":1,"Ino":2},"SourceBefore":{"Path":"old.bin","Kind":"file","SHA256":"` + before + `","Size":7,"Dev":1,"Ino":3,"Mode":384},"Destination":"new.bin"}`
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		r := tx.(repository)
		s, at := f.scope, f.at
		message, err := tx.InsertMessage(f.message("trigger"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "delivery", Scope: s, MessageID: message.ID,
			RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "wakeup", Scope: s, DeliveryID: "delivery", MemberID: "owner",
			Reason: "delivery", State: domain.WakeupPending, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveSession(domain.Session{ID: "session", Scope: s, MemberID: "owner", ProviderID: "codex",
			CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertTurn(domain.Turn{ID: "turn", Scope: s, MemberID: "owner", SessionID: "session", DeliveryID: "delivery",
			WakeupID: "wakeup", ClaimToken: "fixture", State: domain.RunUnknown, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveTask(domain.Task{ID: "task", ProjectID: s.ProjectID, ChannelID: s.ChannelID, Revision: 1,
			TaskInput: domain.TaskInput{Title: "迁移任务", Acceptance: "验收", AssigneeMemberID: "owner", Kind: domain.CodingTask},
			Status:    domain.TaskOpen, CreatedAt: at}))
		requireOK(t, tx.InsertMandate(domain.Mandate{ID: "mandate", Scope: s, TaskID: "task", TaskRevision: 1, AuthorityGeneration: 1,
			AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: "迁移任务", Acceptance: "验收",
			AssigneeMemberID: "owner", Status: domain.MandateActive, CreatedAt: at}))
		requireOK(t, tx.SaveAssignment(domain.Assignment{ID: "assignment", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskID: "task", MandateID: "mandate", MemberID: "owner", Status: domain.AssignmentActive, CreatedAt: at}))
		requireOK(t, tx.SaveAttempt(domain.Attempt{ID: "attempt", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskID: "task", TaskRevision: 1, AssignmentID: "assignment", ActorID: "owner", TurnID: "turn",
			State: domain.RunUnknown, CreatedAt: at, UpdatedAt: at}))
		ddl, err := nodeTargetDDL("CREATE TABLE workspace_operations (", "\n) STRICT;")
		requireOK(t, err)
		ddl = strings.Replace(ddl,
			`kind TEXT NOT NULL CHECK(kind IN ('create', 'replace', 'delete', 'rename')),`,
			`kind TEXT NOT NULL CHECK(kind IN ('create', 'replace', 'rename')),`, 1)
		ddl = strings.Replace(ddl,
			`after_hash TEXT NOT NULL CHECK((kind = 'delete' AND after_hash = '' AND after_size = 0)`+"\n"+`        OR (kind <> 'delete' AND length(after_hash) = 64 AND after_hash NOT GLOB '*[^0-9a-f]*')),`,
			`after_hash TEXT NOT NULL CHECK(length(after_hash) = 64 AND after_hash NOT GLOB '*[^0-9a-f]*'),`, 1)
		ddl = strings.Replace(ddl,
			`file_move_plan TEXT CHECK(CASE WHEN kind IN ('delete','rename') THEN file_move_plan IS NOT NULL`+"\n"+
				`        AND json_valid(file_move_plan) AND json_extract(file_move_plan,'$.Kind') IS kind`+"\n"+
				`        AND json_extract(file_move_plan,'$.SourceBefore.Path') IS relative_path`+"\n"+
				`        AND (kind <> 'rename' OR (json_type(file_move_plan,'$.Destination') IS 'text' AND length(json_extract(file_move_plan,'$.Destination'))>0))`+"\n"+
				`        AND (kind <> 'delete' OR json_type(file_move_plan,'$.Stage') IS 'object')`+"\n"+
				`        ELSE file_move_plan IS NULL END),`,
			`file_move_plan TEXT CHECK(CASE WHEN kind = 'rename' THEN file_move_plan IS NOT NULL`+"\n"+
				`        AND json_valid(file_move_plan) AND json_type(file_move_plan,'$.Destination') IS 'text'`+"\n"+
				`        AND length(json_extract(file_move_plan,'$.Destination'))>0`+"\n"+
				`        AND json_extract(file_move_plan,'$.SourceBefore.Path') IS relative_path`+"\n"+
				`        ELSE file_move_plan IS NULL END),`, 1)
		rows, err := r.tx.Query(`SELECT sql FROM sqlite_schema WHERE tbl_name='workspace_operations' AND type IN ('index','trigger') AND sql IS NOT NULL`)
		requireOK(t, err)
		var objects []string
		for rows.Next() {
			var stmt string
			requireOK(t, rows.Scan(&stmt))
			objects = append(objects, stmt)
		}
		requireOK(t, rows.Close())
		requireOK(t, r.exec(`DROP TABLE workspace_operations`))
		requireOK(t, r.exec(ddl))
		for _, stmt := range objects {
			requireOK(t, r.exec(stmt))
		}
		origState := domain.WorkspacePathState{Kind: "file", SHA256: before, Size: 7, Device: 1, Inode: 3, Mode: 0600}
		absentState := domain.WorkspacePathState{Kind: "absent"}
		_, err = tx.SaveOperation(domain.WorkspaceOperation{
			ID: "mv", ProjectID: s.ProjectID, ChannelID: s.ChannelID, TaskID: "task", TaskRevision: 1,
			AssignmentID: "assignment", AttemptID: "attempt", TurnID: "turn", MemberID: "owner",
			ResourceKey: "workspace:1:1", IdempotencyKey: "turn:rename:k", Path: "old.bin", Kind: "rename",
			ExpectedHash: before, AfterHash: before, AfterSize: 7, PreimageExists: true, PreimageHash: before,
			PreimageSize: 7, Outcome: domain.OperationDone, ObservedHash: before, ObservedSize: 7, CreatedAt: at,
			Effects: []domain.WorkspaceOperationEffect{
				{Path: "old.bin", Before: origState, After: absentState, Observed: &absentState},
				{Path: "new.bin", Before: absentState, After: origState, Observed: &origState},
			},
			FileMovePlan: []byte(r10Plan),
		})
		requireOK(t, err)
		return r.exec(`UPDATE schema_meta SET value=? WHERE key='schema_revision'`, workspaceDeleteSourceRevision)
	}))
	requireOK(t, f.db.Close())
	reopened, err := Open(databasePath)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, reopened.Close()) })
	requireOK(t, reopened.View(f.ctx, func(r domain.Reader) error {
		ops, err := r.Operations("turn")
		requireOK(t, err)
		if len(ops) != 1 || ops[0].Kind != "rename" || !strings.Contains(string(ops[0].FileMovePlan), `"Kind":"rename"`) {
			t.Fatalf("r10 rename backfill failed: %+v", ops)
		}
		return nil
	}))
	var rev string
	requireOK(t, reopened.readDB.QueryRow(`SELECT value FROM schema_meta WHERE key='schema_revision'`).Scan(&rev))
	if rev != TargetSchemaRev {
		t.Fatalf("schema revision = %s, want %s", rev, TargetSchemaRev)
	}
}

func checkWorkspaceOperationMigration(t *testing.T, revision string) {
	t.Helper()
	f := newFixture(t)
	f.seed(t)
	var databasePath string
	requireOK(t, f.db.readDB.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&databasePath))
	before, after := strings.Repeat("a", 64), strings.Repeat("b", 64)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		r := tx.(repository)
		s, at := f.scope, f.at
		message, err := tx.InsertMessage(f.message("trigger"))
		requireOK(t, err)
		requireOK(t, tx.InsertDelivery(domain.Delivery{ID: "delivery", Scope: s, MessageID: message.ID,
			RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: at}))
		requireOK(t, tx.SaveWakeup(domain.Wakeup{ID: "wakeup", Scope: s, DeliveryID: "delivery", MemberID: "owner",
			Reason: "delivery", State: domain.WakeupPending, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveSession(domain.Session{ID: "session", Scope: s, MemberID: "owner", ProviderID: "codex",
			CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.InsertTurn(domain.Turn{ID: "turn", Scope: s, MemberID: "owner", SessionID: "session", DeliveryID: "delivery",
			WakeupID: "wakeup", ClaimToken: "fixture", State: domain.RunUnknown, CreatedAt: at, UpdatedAt: at}))
		requireOK(t, tx.SaveTask(domain.Task{ID: "task", ProjectID: s.ProjectID, ChannelID: s.ChannelID, Revision: 1,
			TaskInput: domain.TaskInput{Title: "任务", Acceptance: "验收", AssigneeMemberID: "owner", Kind: domain.CodingTask},
			Status:    domain.TaskOpen, CreatedAt: at}))
		requireOK(t, tx.InsertMandate(domain.Mandate{ID: "mandate", Scope: s, TaskID: "task", TaskRevision: 1, AuthorityGeneration: 1,
			AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1, Objective: "任务", Acceptance: "验收",
			AssigneeMemberID: "owner", Status: domain.MandateActive, CreatedAt: at}))
		requireOK(t, tx.SaveAssignment(domain.Assignment{ID: "assignment", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskID: "task", MandateID: "mandate", MemberID: "owner", Status: domain.AssignmentActive, CreatedAt: at}))
		requireOK(t, tx.SaveAttempt(domain.Attempt{ID: "attempt", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			TaskID: "task", TaskRevision: 1, AssignmentID: "assignment", ActorID: "owner", TurnID: "turn",
			State: domain.RunUnknown, CreatedAt: at, UpdatedAt: at}))
		pending := domain.WorkspaceOperation{ID: "replace", ProjectID: s.ProjectID, ChannelID: s.ChannelID, TaskID: "task",
			TaskRevision: 1, AssignmentID: "assignment", AttemptID: "attempt", TurnID: "turn", MemberID: "owner",
			ResourceKey: "workspace:physical", IdempotencyKey: "old-replace", Path: "replace.bin", Kind: "replace",
			ExpectedHash: before, AfterHash: after, AfterSize: 9, PreimageExists: true, PreimageHash: before, PreimageSize: 7,
			ObservedHash: before, ObservedSize: 7, Outcome: domain.OperationUnknown, ErrorCode: "exchange_pending", CreatedAt: at}
		preimage := domain.WorkspacePathState{Kind: "file", SHA256: before, Size: 7}
		modified := domain.WorkspacePathState{Kind: "file", SHA256: after, Size: 9}
		pending.Effects = []domain.WorkspaceOperationEffect{{Path: pending.Path, Before: preimage, After: modified, Observed: &preimage}}
		_, err = tx.SaveOperation(pending)
		requireOK(t, err)
		created := pending
		created.ID, created.IdempotencyKey, created.Path, created.Kind = "create", "old-create", "create.bin", "create"
		created.ExpectedHash, created.PreimageHash, created.PreimageSize, created.PreimageExists = "", "", 0, false
		created.ObservedHash, created.ObservedSize, created.Outcome, created.ErrorCode = after, 9, domain.OperationDone, ""
		created.Effects = []domain.WorkspaceOperationEffect{{Path: created.Path, Before: domain.WorkspacePathState{Kind: "absent"},
			After: modified, Observed: &modified}}
		_, err = tx.SaveOperation(created)
		requireOK(t, err)
		requireOK(t, tx.SaveArtifact(domain.Artifact{ID: "artifact", ProjectID: s.ProjectID, ChannelID: s.ChannelID,
			Name: "成果", CurrentVersionID: "version", CreatedAt: at}))
		requireOK(t, tx.InsertArtifactVersion(s, domain.ArtifactVersion{ID: "version", ArtifactID: "artifact", AuthorID: "owner",
			SourceTaskID: "task", SourceOperationID: "create", BlobHash: after, Size: 9, Applied: true, CreatedAt: at}))
		if revision == workspaceEffectsSourceRevision {
			requireOK(t, r.exec(`DROP TABLE workspace_operation_effects`))
		}
		requireOK(t, r.exec(`ALTER TABLE workspace_operations DROP COLUMN file_move_plan`))
		return r.exec(`UPDATE schema_meta SET value=? WHERE key='schema_revision'`, revision)
	}))
	requireOK(t, f.db.Close())
	reopened, err := Open(databasePath)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, reopened.Close()) })
	requireOK(t, reopened.View(f.ctx, func(r domain.Reader) error {
		operations, err := r.Operations("turn")
		requireOK(t, err)
		if len(operations) != 2 || len(operations[0].Effects) != 1 || len(operations[1].Effects) != 1 {
			t.Fatalf("migrated operations incomplete: %+v", operations)
		}
		replace, create := operations[0], operations[1]
		preimage, published := replace.Effects[0], create.Effects[0]
		if replace.Outcome != domain.OperationUnknown || replace.ErrorCode != "exchange_pending" ||
			preimage.Before.SHA256 != before || preimage.Before.Size != 7 || preimage.After.SHA256 != after ||
			preimage.Observed == nil || preimage.Observed.SHA256 != before ||
			published.Before.Kind != "absent" || published.After.SHA256 != after ||
			published.Observed == nil || published.Observed.Kind != "file" {
			t.Fatalf("migration changed operation proof: %+v", operations)
		}
		return nil
	}))
	var migratedRevision, op, version string
	requireOK(t, reopened.readDB.QueryRow(`SELECT (SELECT value FROM schema_meta WHERE key='schema_revision'),
		o.id,v.id FROM artifact_versions v JOIN workspace_operations o ON o.id=v.source_operation_id
		AND o.project_id=v.project_id AND o.channel_id=v.channel_id`).Scan(&migratedRevision, &op, &version))
	if migratedRevision != TargetSchemaRev || op != "create" || version != "version" {
		t.Fatalf("migration changed artifact provenance: %s %s %s", migratedRevision, op, version)
	}
}
