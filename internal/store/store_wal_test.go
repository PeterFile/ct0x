package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func isSQLiteBusyErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked")
}

func TestWorkspaceSchemaExtensionsRollBackTogether(t *testing.T) {
	file := filepath.Join(t.TempDir(), "workspace.db")
	requireOK(t, initializeFreshTargetDB(file, SyncFull))
	raw, err := sql.Open("sqlite", file)
	requireOK(t, err)
	_, err = raw.Exec(`CREATE TABLE channel_naming(channel_id TEXT PRIMARY KEY);
		INSERT INTO channel_naming VALUES('existing')`)
	requireOK(t, err)
	requireOK(t, raw.Close())

	db, err := Open(file)
	if db != nil {
		requireOK(t, db.Close())
	}
	if err == nil || !strings.Contains(err.Error(), "初始化快捷会话失败") {
		t.Fatalf("expected failure in the last schema group, got %v", err)
	}
	raw, err = sql.Open("sqlite", file)
	requireOK(t, err)
	defer raw.Close()
	var existing string
	requireOK(t, raw.QueryRow(`SELECT channel_id FROM channel_naming`).Scan(&existing))
	if existing != "existing" {
		t.Fatalf("existing data changed to %q", existing)
	}
	var partial int
	requireOK(t, raw.QueryRow(`SELECT COUNT(*) FROM sqlite_schema
		WHERE name IN ('idx_trace_decisions', 'project_repositories', 'bot_groups')`).Scan(&partial))
	if partial != 0 {
		t.Fatalf("partially committed schema objects: %d", partial)
	}
	_, err = raw.Exec(`DROP TABLE channel_naming`)
	requireOK(t, err)
	requireOK(t, raw.Close())
	db, err = Open(file)
	requireOK(t, err)
	defer db.Close()
	if !tableExists(db.readDB, "project_repositories") || !tableExists(db.readDB, "channel_naming") {
		t.Fatal("reopening did not install all schema groups")
	}
}

func TestStoreOpenWALPoolAndSyncModes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "workspace.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(fresh) failed: %v", err)
	}
	if got := st.UserVersion(); got != TargetUserVersion {
		t.Fatalf("UserVersion = %d, want %d", got, TargetUserVersion)
	}
	if got := st.SyncMode(); got != SyncFull {
		t.Fatalf("SyncMode = %q, want %q", got, SyncFull)
	}

	ctx := context.Background()
	pragmas, err := st.InspectPragmas(ctx)
	if err != nil {
		t.Fatalf("InspectPragmas(full) failed: %v", err)
	}
	if strings.ToLower(pragmas.JournalMode) != "wal" {
		t.Fatalf("JournalMode = %q, want wal", pragmas.JournalMode)
	}
	if pragmas.Synchronous != 2 {
		t.Fatalf("Synchronous = %d, want 2 (FULL)", pragmas.Synchronous)
	}
	if pragmas.Fullfsync != 0 {
		t.Fatalf("Fullfsync = %d, want 0", pragmas.Fullfsync)
	}
	if pragmas.ForeignKeys != 1 {
		t.Fatalf("ForeignKeys = %d, want 1", pragmas.ForeignKeys)
	}
	if pragmas.BusyTimeout != 5000 {
		t.Fatalf("BusyTimeout = %d, want 5000", pragmas.BusyTimeout)
	}
	if pragmas.WalAutocheckpoint != 1000 {
		t.Fatalf("WalAutocheckpoint = %d, want 1000", pragmas.WalAutocheckpoint)
	}
	if pragmas.ReaderQueryOnly != 1 {
		t.Fatalf("ReaderQueryOnly = %d, want 1", pragmas.ReaderQueryOnly)
	}

	if _, err := st.readDB.ExecContext(ctx, `INSERT INTO workspaces(id, name, is_default) VALUES('ws_ro', 'ro', 0)`); err == nil {
		t.Fatalf("expected reader connection write to fail under mode=ro / query_only=1")
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}

	if walInfo, err := os.Stat(dbPath + "-wal"); err == nil && walInfo.Size() > 0 {
		t.Fatalf("expected WAL file truncated after Close(), got size=%d", walInfo.Size())
	}

	stNormal, err := OpenWithOptions(dbPath, OpenOptions{SyncMode: SyncNormal})
	if err != nil {
		t.Fatalf("OpenWithOptions(normal) failed: %v", err)
	}
	defer stNormal.Close()
	if got := stNormal.SyncMode(); got != SyncNormal {
		t.Fatalf("SyncMode = %q, want %q", got, SyncNormal)
	}
	pNormal, err := stNormal.InspectPragmas(ctx)
	if err != nil {
		t.Fatalf("InspectPragmas(normal) failed: %v", err)
	}
	if pNormal.Synchronous != 1 {
		t.Fatalf("Synchronous(normal) = %d, want 1 (NORMAL)", pNormal.Synchronous)
	}

	if _, err := ParseSQLiteSyncMode("off"); !errors.Is(err, domain.Invalid) {
		t.Fatalf("expected domain.Invalid for unsupported sync mode, got %v", err)
	}
	if _, err := Open("   "); !errors.Is(err, domain.Invalid) {
		t.Fatalf("expected domain.Invalid for blank db path, got %v", err)
	}

	symDB := filepath.Join(dir, "link.db")
	if err := os.Symlink(dbPath, symDB); err != nil {
		t.Fatalf("Symlink failed: %v", err)
	}
	if _, err := Open(symDB); !errors.Is(err, domain.Invalid) {
		t.Fatalf("expected domain.Invalid for symlink db path, got %v", err)
	}
}

func TestStoreConcurrentWritersAndReadersZeroSQLiteBusy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "concurrent.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	stamp := nowUTC()
	for _, q := range []string{
		`INSERT INTO workspaces(id, name, is_default) VALUES('ws1','WS',0)`,
		`INSERT INTO projects(id, workspace_id, name, description, root_path, node_id, created_at) VALUES('p1','ws1','P1','','/tmp/p1',(SELECT id FROM execution_nodes WHERE is_default=1),'` + stamp + `')`,
		`INSERT INTO channels(id, project_id, name, description, created_at) VALUES('c1','p1','general','','` + stamp + `')`,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, created_at) VALUES('mem1','p1','c1','Member 1','worker','permanent','active','` + stamp + `')`,
	} {
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed concurrent db (%s) failed: %v", q, err)
		}
	}

	const numWriters = 16
	const txPerWriter = 50
	const numReaders = 4

	var seq atomic.Int64
	var busyErrors atomic.Int64
	var otherErrors atomic.Int64
	var readOps atomic.Int64
	var errMu sync.Mutex
	var firstErr error

	recordErr := func(err error) {
		if err == nil {
			return
		}
		if errors.Is(err, domain.Unavailable) || isSQLiteBusyErr(err) {
			busyErrors.Add(1)
		} else {
			otherErrors.Add(1)
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	startBarrier := make(chan struct{})
	stopReaders := make(chan struct{})

	var readerWG sync.WaitGroup
	for r := 0; r < numReaders; r++ {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			<-startBarrier
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				var msgCnt, wkpCnt int
				err := st.readDB.QueryRowContext(ctx, `
					SELECT (SELECT COUNT(*) FROM messages),
					       (SELECT COUNT(*) FROM wakeups w JOIN deliveries d ON d.id = w.delivery_id)`).Scan(&msgCnt, &wkpCnt)
				if err != nil {
					recordErr(err)
					return
				}
				if wkpCnt > msgCnt {
					recordErr(fmt.Errorf("inconsistent snapshot: wakeups=%d > messages=%d", wkpCnt, msgCnt))
					return
				}
				readOps.Add(1)
			}
		}()
	}

	var writerWG sync.WaitGroup
	for w := 0; w < numWriters; w++ {
		writerWG.Add(1)
		go func(workerID int) {
			defer writerWG.Done()
			<-startBarrier
			for i := 0; i < txPerWriter; i++ {
				n := seq.Add(1)
				msgID := fmt.Sprintf("msg_%d_%d_%d", workerID, i, n)
				delID := fmt.Sprintf("del_%d_%d_%d", workerID, i, n)
				wkpID := fmt.Sprintf("wkp_%d_%d_%d", workerID, i, n)
				audID := fmt.Sprintf("aud_%d_%d_%d", workerID, i, n)
				at := time.Now().UTC()
				scope := domain.Scope{ProjectID: "p1", ChannelID: "c1"}
				if err := st.Update(ctx, func(tx domain.Transaction) error {
					if _, err := tx.InsertMessage(domain.Message{ID: domain.ID(msgID), Scope: scope, SenderID: domain.LocalUser,
						SourceKind: domain.SourceUser, Content: "concurrent payload", CreatedAt: at}); err != nil {
						return err
					}
					if err := tx.InsertDelivery(domain.Delivery{ID: domain.ID(delID), Scope: scope, MessageID: domain.ID(msgID),
						RecipientMemberID: "mem1", State: domain.DeliveryQueued, CreatedAt: at}); err != nil {
						return err
					}
					if err := tx.SaveWakeup(domain.Wakeup{ID: domain.ID(wkpID), Scope: scope, DeliveryID: domain.ID(delID),
						MemberID: "mem1", Reason: "delivery", State: domain.WakeupPending, CreatedAt: at, UpdatedAt: at}); err != nil {
						return err
					}
					return tx.InsertAudit(domain.AuditEvent{ID: domain.ID(audID), Scope: scope, ActorID: domain.LocalUser,
						Type: "concurrent_test", EntityType: "message", EntityID: domain.ID(msgID), Payload: []byte("{}"), CreatedAt: at})
				}); err != nil {
					recordErr(err)
				}
			}
		}(w)
	}

	close(startBarrier)
	writerWG.Wait()
	close(stopReaders)
	readerWG.Wait()

	if busyErrors.Load() != 0 || otherErrors.Load() != 0 {
		t.Fatalf("concurrent errors detected: sqlite_busy=%d other=%d firstErr=%v", busyErrors.Load(), otherErrors.Load(), firstErr)
	}
	if readOps.Load() == 0 {
		t.Fatalf("expected concurrent readers to execute at least 1 read op")
	}

	expected := numWriters * txPerWriter
	for _, tbl := range []string{"messages", "deliveries", "wakeups", "audit_events"} {
		var cnt int
		if err := st.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl).Scan(&cnt); err != nil {
			t.Fatalf("count %s failed: %v", tbl, err)
		}
		if cnt != expected {
			t.Fatalf("%s count = %d, want %d", tbl, cnt, expected)
		}
	}

	ic, fkViolations, err := CheckIntegrityAndFK(st.writeDB)
	if err != nil || ic != "ok" || fkViolations != 0 {
		t.Fatalf("post-concurrency integrity check failed: ic=%q fk=%d err=%v", ic, fkViolations, err)
	}
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestStoreOpenRejectsLegacyDatabaseWithChineseError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup string
	}{
		{
			name: "user_version_0_legacy_groups",
			setup: `
				PRAGMA user_version = 0;
				CREATE TABLE groups (id TEXT PRIMARY KEY, name TEXT NOT NULL);
				INSERT INTO groups(id, name) VALUES('g1', 'legacy');
			`,
		},
		{
			name: "user_version_48",
			setup: `
				PRAGMA user_version = 48;
				CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY);
				INSERT INTO schema_migrations(version) VALUES(48);
			`,
		},
		{
			name: "user_version_100_without_schema_meta",
			setup: `
				PRAGMA user_version = 100;
				CREATE TABLE placeholder (id TEXT PRIMARY KEY);
				INSERT INTO placeholder(id) VALUES('x');
			`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dbPath := filepath.Join(t.TempDir(), "legacy.db")
			rawDB, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatalf("open raw sqlite: %v", err)
			}
			if _, err := rawDB.Exec(tc.setup); err != nil {
				_ = rawDB.Close()
				t.Fatalf("seed legacy db: %v", err)
			}
			if err := rawDB.Close(); err != nil {
				t.Fatalf("close seeded db: %v", err)
			}

			beforeHash := sha256File(t, dbPath)
			st, err := Open(dbPath)
			if st != nil {
				_ = st.Close()
			}
			if !errors.Is(err, domain.Invalid) {
				t.Fatalf("Open(%s) error = %v, want domain.Invalid", tc.name, err)
			}
			msg := err.Error()
			if !strings.Contains(msg, "旧版") || !strings.Contains(msg, "拒绝") || !strings.Contains(msg, "target_v1") {
				t.Fatalf("Open(%s) error %q missing Chinese legacy-rejection message", tc.name, msg)
			}
			if afterHash := sha256File(t, dbPath); afterHash != beforeHash {
				t.Fatalf("legacy db modified on rejected open: before=%s after=%s", beforeHash, afterHash)
			}
			for _, sidecar := range []string{dbPath + "-wal", dbPath + "-shm"} {
				if _, statErr := os.Stat(sidecar); !os.IsNotExist(statErr) {
					t.Fatalf("unexpected sidecar created on rejected open: %s (%v)", sidecar, statErr)
				}
			}
		})
	}
}

func fixtureTx(s *Store, ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func TestRejectedWALDatabaseDoesNotTouchOriginal(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.sqlite")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`PRAGMA journal_mode=WAL;
		PRAGMA wal_autocheckpoint=0;
		PRAGMA user_version=48;
		CREATE TABLE legacy(id TEXT);
		INSERT INTO legacy VALUES('original')`); err != nil {
		t.Fatal(err)
	}
	paths := []string{dbPath, dbPath + "-wal", dbPath + "-shm"}
	for _, walOnly := range []bool{false, true} {
		if walOnly {
			paths = paths[:2]
			path := filepath.Join(t.TempDir(), "wal-only.sqlite")
			for i, suffix := range []string{"", "-wal"} {
				if err := copyProbeFile(paths[i], path+suffix); err != nil {
					t.Fatal(err)
				}
			}
			dbPath = path
			paths = []string{dbPath, dbPath + "-wal"}
		}
		hashes := make([]string, len(paths))
		for i, path := range paths {
			hashes[i] = sha256File(t, path)
		}
		if st, err := Open(dbPath); st != nil || !errors.Is(err, domain.Invalid) || !strings.Contains(err.Error(), "user_version=48") {
			if st != nil {
				_ = st.Close()
			}
			t.Fatalf("legacy WAL open returned %v, %v", st, err)
		}
		for i, path := range paths {
			if sha256File(t, path) != hashes[i] {
				t.Fatalf("rejected open modified %s", path)
			}
		}
		if walOnly {
			if _, err := os.Stat(dbPath + "-shm"); !os.IsNotExist(err) {
				t.Fatalf("rejected open created SHM: %v", err)
			}
		}
	}
}

func TestRejectMandatoryAcceptanceRevisionWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r13")
}

func TestRejectAutomaticVerificationRevisionWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r14")
}

func TestRejectManualVerificationRevisionWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r15")
}

func TestRejectArtifactExperienceRevisionWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r16")
}

func TestStoreRejectsRepairSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r17")
}

func TestStoreRejectsPreviousTaskDependencySchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r18")
}

func TestRejectReportPinsRevisionWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r19")
}

func TestRejectPreCompletionSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r20")
}

func TestRejectArtifactVersionSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r21")
}

func TestRejectPreRequirementSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r22")
}

func TestRejectNestedTaskSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r24-dispatch")
}

func TestRejectPreSubareaSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r23")
}

func TestRejectPreReferenceSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r24-todos")
}

func checkRejectedRevisionWAL(t *testing.T, revision string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workspace.db")
	st, err := Open(path)
	requireOK(t, err)
	defer st.Close()
	_, err = st.writeDB.Exec(`UPDATE schema_meta SET value=? WHERE key='schema_revision'`, revision)
	requireOK(t, err)
	dbHash, walHash := sha256File(t, path), sha256File(t, path+"-wal")
	reopened, err := Open(path)
	if reopened != nil {
		reopened.Close()
		t.Fatal("旧版任务库被打开")
	}
	if !errors.Is(err, domain.Invalid) || !strings.Contains(err.Error(), "旧版") {
		t.Fatalf("旧库应以中文拒绝启动，得到 %v", err)
	}
	if sha256File(t, path) != dbHash || sha256File(t, path+"-wal") != walHash {
		t.Fatal("拒绝旧库时改写了数据库或 WAL")
	}
}

func TestOpenRecoversTargetWithCommittedWAL(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	var original string
	if err := f.db.writeDB.QueryRow(`PRAGMA database_list`).Scan(new(int), new(string), &original); err != nil {
		t.Fatal(err)
	}
	recovered := filepath.Join(t.TempDir(), "recovered.sqlite")
	for _, suffix := range []string{"", "-wal"} {
		requireOK(t, copyProbeFile(original+suffix, recovered+suffix))
	}
	st, err := Open(recovered)
	requireOK(t, err)
	defer func() { requireOK(t, st.Close()) }()
	requireOK(t, st.View(f.ctx, func(r domain.Reader) error {
		p, err := r.Project(f.scope.ProjectID)
		if err != nil {
			return err
		}
		if p.ID != f.scope.ProjectID {
			t.Fatalf("recovered project = %+v", p)
		}
		return nil
	}))
}

func TestRejectPreTodoSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r24-stream")
}

func TestRejectPreChatChangesSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r24-roles")
}

func TestRejectPreProjectSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r24-delegate")
}

func TestRejectPreNativeOnlySchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r24-project")
}

func TestRejectProviderAllowlistSchemaWithoutChangingWAL(t *testing.T) {
	checkRejectedRevisionWAL(t, "r24")
}
