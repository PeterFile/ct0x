package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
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
	rep := st.MigrationReport()
	if rep == nil || rep.Action != MigrationFresh || !rep.AllSHA256Matched || rep.IntegrityCheck != "ok" || rep.ForeignKeyViolations != 0 {
		t.Fatalf("unexpected fresh MigrationReport: %+v", rep)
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

	if _, err := st.Reader().ExecContext(ctx, `INSERT INTO workspaces(id, name, is_default) VALUES('ws_ro', 'ro', 0)`); err == nil {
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
	if rep := stNormal.MigrationReport(); rep == nil || rep.Action != MigrationNoop {
		t.Fatalf("expected MigrationNoop on reopen, got %+v", rep)
	}
	pNormal, err := stNormal.InspectPragmas(ctx)
	if err != nil {
		t.Fatalf("InspectPragmas(normal) failed: %v", err)
	}
	if pNormal.Synchronous != 1 {
		t.Fatalf("Synchronous(normal) = %d, want 1 (NORMAL)", pNormal.Synchronous)
	}

	if _, err := ParseSQLiteSyncMode("off"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unsupported sync mode, got %v", err)
	}
	if _, err := Open("   "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for blank db path, got %v", err)
	}

	symDB := filepath.Join(dir, "link.db")
	if err := os.Symlink(dbPath, symDB); err != nil {
		t.Fatalf("Symlink failed: %v", err)
	}
	if _, err := Open(symDB); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for symlink db path, got %v", err)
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
		`INSERT INTO workspaces(id, name, is_default) VALUES('ws1','WS',1)`,
		`INSERT INTO projects(id, workspace_id, name, description, root_path, node_id, default_policy_tier, created_at) VALUES('p1','ws1','P1','','/tmp/p1','local','chat_only','` + stamp + `')`,
		`INSERT INTO channels(id, project_id, name, description, created_at) VALUES('c1','p1','general','','` + stamp + `')`,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, created_at) VALUES('mem1','p1','c1','Member 1','worker','permanent','active','` + stamp + `')`,
		`INSERT INTO threads(id, project_id, channel_id, topic_key, title, status, created_at) VALUES('th1','p1','c1','topic-1','Topic 1','open','` + stamp + `')`,
	} {
		if _, err := st.Writer().ExecContext(ctx, q); err != nil {
			t.Fatalf("seed concurrent db (%s) failed: %v", q, err)
		}
	}

	const numWriters = 8
	const txPerWriter = 100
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
		if isSQLiteBusyErr(err) {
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
				err := st.Reader().QueryRowContext(ctx, `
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
				ts := nowUTC()
				if err := st.ExecWriteTx(ctx, func(tx *sql.Tx) error {
					var nextSeq int64
					if err := tx.QueryRowContext(ctx, `SELECT coalesce(MAX(sequence), 0) + 1 FROM messages`).Scan(&nextSeq); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx,
						`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(?, ?, 'p1', 'c1', 'th1', 'user', 'local_user_chat', ?, ?)`,
						nextSeq, msgID, "concurrent payload", ts); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx,
						`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES(?, 'p1', 'c1', 'th1', ?, 'mem1', 'queued', ?)`,
						delID, msgID, ts); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx,
						`INSERT INTO wakeups(id, project_id, channel_id, thread_id, delivery_id, member_id, reason, state, created_at, updated_at) VALUES(?, 'p1', 'c1', 'th1', ?, 'mem1', 'delivery', 'pending', ?, ?)`,
						wkpID, delID, ts, ts); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx,
						`INSERT INTO audit_events(id, project_id, channel_id, actor_id, event_type, entity_type, entity_id, payload_json, created_at) VALUES(?, 'p1', 'c1', 'user', 'concurrent_test', 'message', ?, '{}', ?)`,
						audID, msgID, ts); err != nil {
						return err
					}
					return nil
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
		if err := st.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl).Scan(&cnt); err != nil {
			t.Fatalf("count %s failed: %v", tbl, err)
		}
		if cnt != expected {
			t.Fatalf("%s count = %d, want %d", tbl, cnt, expected)
		}
	}

	ic, fkViolations, err := CheckIntegrityAndFK(st.Writer())
	if err != nil || ic != "ok" || fkViolations != 0 {
		t.Fatalf("post-concurrency integrity check failed: ic=%q fk=%d err=%v", ic, fkViolations, err)
	}
}
