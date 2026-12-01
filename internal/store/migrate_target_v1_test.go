package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

type cachedPrefixEntry struct {
	once sync.Once
	path string
	err  error
}

var (
	legacyTemplateDir     string
	legacyTemplateEntries [64]cachedPrefixEntry
	emptyPrefixMu         sync.Mutex
	emptyPrefixPaths      [64]string
)

var emptyPrefixMilestones = []int{1, 8, 11, 17, 22, 33, 34, 35, 40, 48}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "aw-legacy-prefix-cache-*")
	if err == nil {
		legacyTemplateDir = dir
	}
	code := m.Run()
	if legacyTemplateDir != "" {
		_ = os.RemoveAll(legacyTemplateDir)
	}
	os.Exit(code)
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatalf("hash %s: %v", path, err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func buildEmptyV48DB(t *testing.T, dbPath string) {
	t.Helper()
	if legacyTemplateDir == "" {
		if err := writeLegacyPrefixTemplate(dbPath, len(migrations), false); err != nil {
			t.Fatalf("build empty v48 failed: %v", err)
		}
		return
	}
	emptyPath, err := ensureEmptyPrefixTemplate(len(migrations))
	if err != nil {
		t.Fatalf("build cached empty v48 failed: %v", err)
	}
	if err := copyFileStrict(emptyPath, dbPath); err != nil {
		t.Fatalf("copy cached empty v48 failed: %v", err)
	}
}

func buildLegacyPrefixDB(t *testing.T, dbPath string, upToVersion int) {
	t.Helper()
	if upToVersion < 1 || upToVersion > len(migrations) {
		t.Fatalf("invalid upToVersion %d", upToVersion)
	}
	if legacyTemplateDir == "" {
		buildLegacyPrefixDBUncached(t, dbPath, upToVersion)
		return
	}
	entry := &legacyTemplateEntries[upToVersion]
	entry.once.Do(func() {
		emptyPath, err := ensureEmptyPrefixTemplate(upToVersion)
		if err != nil {
			entry.err = err
			return
		}
		tmplPath := filepath.Join(legacyTemplateDir, fmt.Sprintf("prefix_v%02d.db", upToVersion))
		if err := copyFileStrict(emptyPath, tmplPath); err != nil {
			entry.err = err
			return
		}
		if err := seedLegacyPrefixDB(tmplPath, upToVersion); err != nil {
			entry.err = err
			return
		}
		entry.path = tmplPath
	})
	if entry.err != nil {
		t.Fatalf("build cached legacy prefix v%d failed: %v", upToVersion, entry.err)
	}
	if err := copyFileStrict(entry.path, dbPath); err != nil {
		t.Fatalf("copy cached legacy prefix v%d failed: %v", upToVersion, err)
	}
}

func buildLegacyPrefixDBUncached(t *testing.T, dbPath string, upToVersion int) {
	t.Helper()
	if err := writeLegacyPrefixTemplate(dbPath, upToVersion, true); err != nil {
		t.Fatalf("build legacy v%d failed: %v", upToVersion, err)
	}
}

func ensureEmptyPrefixTemplate(upToVersion int) (string, error) {
	if upToVersion < 1 || upToVersion > len(migrations) {
		return "", fmt.Errorf("invalid upToVersion %d", upToVersion)
	}
	emptyPrefixMu.Lock()
	defer emptyPrefixMu.Unlock()

	if p := emptyPrefixPaths[upToVersion]; p != "" {
		return p, nil
	}

	startVer := 0
	for v := upToVersion - 1; v >= 1; v-- {
		if emptyPrefixPaths[v] != "" {
			startVer = v
			break
		}
	}

	var targets []int
	for _, m := range emptyPrefixMilestones {
		if m > startVer && m < upToVersion {
			targets = append(targets, m)
		}
	}
	targets = append(targets, upToVersion)

	workPath := filepath.Join(legacyTemplateDir, fmt.Sprintf("work_empty_v%02d.db", upToVersion))
	removeSQLiteFiles(workPath)
	defer removeSQLiteFiles(workPath)

	if startVer > 0 {
		if err := copyFileStrict(emptyPrefixPaths[startVer], workPath); err != nil {
			return "", fmt.Errorf("copy checkpoint v%d failed: %w", startVer, err)
		}
	}

	cur := startVer
	for _, next := range targets {
		if err := applyLegacyMigrationsRange(workPath, cur, next); err != nil {
			return "", err
		}
		ckpt := filepath.Join(legacyTemplateDir, fmt.Sprintf("empty_v%02d.db", next))
		if err := copyFileStrict(workPath, ckpt); err != nil {
			return "", fmt.Errorf("save checkpoint empty_v%02d failed: %w", next, err)
		}
		emptyPrefixPaths[next] = ckpt
		cur = next
	}
	return emptyPrefixPaths[upToVersion], nil
}

func applyLegacyMigrationsRange(dbPath string, fromVer, toVer int) error {
	db, err := openLegacyWritableSQLite(dbPath)
	if err != nil {
		return fmt.Errorf("openLegacyWritableSQLite failed: %w", err)
	}
	defer db.Close()

	if _, err := db.Exec(`PRAGMA synchronous = OFF; PRAGMA journal_mode = MEMORY; PRAGMA temp_store = MEMORY; PRAGMA cache_size = -16000`); err != nil {
		return fmt.Errorf("set fixture pragmas failed: %w", err)
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin fixture tx failed: %w", err)
	}
	defer tx.Rollback()

	if fromVer == 0 {
		if _, err := tx.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY NOT NULL CHECK(version > 0))`); err != nil {
			return fmt.Errorf("create schema_migrations failed: %w", err)
		}
	}
	for i := fromVer; i < toVer; i++ {
		if _, err := tx.Exec(migrations[i]); err != nil {
			return fmt.Errorf("apply legacy v%d failed: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version) VALUES(?)`, i+1); err != nil {
			return fmt.Errorf("record legacy v%d failed: %w", i+1, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit legacy v%d..v%d failed: %w", fromVer, toVer, err)
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("close legacy v%d..v%d db failed: %w", fromVer, toVer, err)
	}
	return nil
}

func seedLegacyPrefixDB(dbPath string, upToVersion int) error {
	db, err := openLegacyWritableSQLite(dbPath)
	if err != nil {
		return fmt.Errorf("openLegacyWritableSQLite failed: %w", err)
	}
	defer db.Close()

	if _, err := db.Exec(`PRAGMA synchronous = OFF; PRAGMA journal_mode = MEMORY; PRAGMA temp_store = MEMORY; PRAGMA cache_size = -16000`); err != nil {
		return fmt.Errorf("set fixture pragmas failed: %w", err)
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin seed tx failed: %w", err)
	}
	defer tx.Rollback()

	if err := seedLegacyPrefixTx(tx, upToVersion); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit seed v%d failed: %w", upToVersion, err)
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("close seeded v%d db failed: %w", upToVersion, err)
	}
	return nil
}

func seedLegacyPrefixTx(tx *sql.Tx, upToVersion int) error {
	stamp := "2026-12-01T00:00:00.000000000Z"
	if _, err := tx.Exec(`INSERT INTO groups(id, name, description, created_at) VALUES('grp_1', 'Test Group', 'Legacy seed', ?)`, stamp); err != nil {
		return fmt.Errorf("seed groups at v%d failed: %w", upToVersion, err)
	}
	if _, err := tx.Exec(`INSERT INTO members(id, group_id, name, role, provider_id, model, creator_id, owner_id, status, workspace, created_at) VALUES('mem_preset', 'grp_1', 'Researcher', 'researcher', 'pi', 'default', 'system', 'user', 'active', '', ?)`, stamp); err != nil {
		return fmt.Errorf("seed members at v%d failed: %w", upToVersion, err)
	}
	if _, err := tx.Exec(`INSERT INTO conversations(id, group_id, member_id, topic_id, created_at) VALUES('conv_1', 'grp_1', 'mem_preset', 'topic-seed', ?)`, stamp); err != nil {
		return fmt.Errorf("seed conversations at v%d failed: %w", upToVersion, err)
	}
	if upToVersion >= 8 {
		if _, err := tx.Exec(`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_seed_1', 'grp_1', 'topic-seed', 'user', 'Initial legacy message', ?)`, stamp); err != nil {
			return fmt.Errorf("seed messages at v%d failed: %w", upToVersion, err)
		}
	}
	return nil
}

func writeLegacyPrefixTemplate(dbPath string, upToVersion int, seed bool) error {
	if err := applyLegacyMigrationsRange(dbPath, 0, upToVersion); err != nil {
		return err
	}
	if !seed {
		return nil
	}
	return seedLegacyPrefixDB(dbPath, upToVersion)
}

func assertNoMigratingTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.Contains(name, ".migrating.") || strings.Contains(name, ".preupgrade.") {
			t.Fatalf("unexpected leftover migration temp file %s in %s", name, dir)
		}
	}
}

func TestLegacyV1ToV48RegistrySHA256Match(t *testing.T) {
	t.Parallel()
	if len(migrations) != 48 {
		t.Fatalf("len(migrations) = %d, want 48", len(migrations))
	}
	regPath := filepath.Join("..", "..", ".github", "scripts", "merge-gate-migrations.json")
	raw, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatalf("read %s failed: %v", regPath, err)
	}
	var reg struct {
		VersionCount int      `json:"version_count"`
		SHA256       []string `json:"sha256"`
	}
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatalf("unmarshal %s failed: %v", regPath, err)
	}
	if reg.VersionCount != 48 || len(reg.SHA256) != 48 {
		t.Fatalf("unexpected registry counts: version_count=%d sha256_len=%d", reg.VersionCount, len(reg.SHA256))
	}
	for i := 0; i < 48; i++ {
		sum := sha256.Sum256([]byte(migrations[i]))
		got := hex.EncodeToString(sum[:])
		if got != reg.SHA256[i] {
			t.Fatalf("legacy v%d SHA-256 mismatch: got %s, want %s", i+1, got, reg.SHA256[i])
		}
	}
}

func TestMigrateLegacyPrefixesToTargetV1(t *testing.T) {
	t.Parallel()
	prefixes := []int{1, 8, 11, 17, 22, 33, 34, 35, 40, 48}
	if strings.TrimSpace(os.Getenv("AGENT_WORKSPACE_EXHAUSTIVE_V48")) == "1" {
		prefixes = make([]int, len(migrations))
		for i := range prefixes {
			prefixes[i] = i + 1
		}
	}
	for _, prefix := range prefixes {
		prefix := prefix
		t.Run(fmt.Sprintf("v%02d", prefix), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "workspace.db")
			buildLegacyPrefixDB(t, dbPath, prefix)

			st, err := Open(dbPath)
			if err != nil {
				t.Fatalf("Open(v%d) failed: %v", prefix, err)
			}
			rep := st.MigrationReport()
			if rep == nil || rep.Action != MigrationMigrated || rep.SourceVersion != prefix || rep.TargetVersion != TargetUserVersion {
				st.Close()
				t.Fatalf("v%d unexpected report: %+v", prefix, rep)
			}
			if !rep.AllSHA256Matched || len(rep.PreDigests) != TargetBusinessTablesCount || !rep.Accounting.ZeroSilentDrops || len(rep.Accounting.UnaccountedSourceTables) != 0 {
				st.Close()
				t.Fatalf("v%d migration integrity accounting failed: %+v", prefix, rep)
			}
			if err := st.Close(); err != nil {
				t.Fatalf("v%d Close failed: %v", prefix, err)
			}

			reopened, err := Open(dbPath)
			if err != nil {
				t.Fatalf("v%d reopen failed: %v", prefix, err)
			}
			if rRep := reopened.MigrationReport(); rRep == nil || rRep.Action != MigrationNoop {
				reopened.Close()
				t.Fatalf("v%d expected MigrationNoop on reopen, got %+v", prefix, rRep)
			}
			var chanCnt int
			if err := reopened.Reader().QueryRow(`SELECT COUNT(*) FROM channels`).Scan(&chanCnt); err != nil || chanCnt != 1 {
				reopened.Close()
				t.Fatalf("v%d migrated channels count=%d err=%v, want 1", prefix, chanCnt, err)
			}
			_ = reopened.Close()
			assertNoMigratingTempFiles(t, dir)
		})
	}
}

func TestMigrateSyntheticGroupBackgroundToTargetV1(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bg_v48.db")
	buildLegacyPrefixDB(t, dbPath, 48)

	db, err := openLegacyWritableSQLite(dbPath)
	if err != nil {
		t.Fatalf("openLegacyWritableSQLite failed: %v", err)
	}
	if _, err := db.Exec(`PRAGMA synchronous = OFF`); err != nil {
		db.Close()
		t.Fatalf("set synchronous=OFF failed: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		db.Close()
		t.Fatalf("begin tx failed: %v", err)
	}
	defer tx.Rollback()

	var seq int64
	if err := tx.QueryRow(`SELECT sequence FROM message_log WHERE message_id = 'msg_seed_1'`).Scan(&seq); err != nil {
		db.Close()
		t.Fatalf("read seed message_log sequence failed: %v", err)
	}
	stamp := "2026-12-01T01:02:03.000000000Z"
	if _, err := tx.Exec(`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key, turn_id, claim_digest) VALUES('src_seed_1', 'msg_seed_1', 'local_user_chat', X'7B7D', 'idem-seed-1', NULL, NULL)`); err != nil {
		db.Close()
		t.Fatalf("insert message_command_sources failed: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO group_background_bindings(group_id) VALUES('grp_1')`); err != nil {
		db.Close()
		t.Fatalf("insert group_background_bindings failed: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO group_background_intents(sequence, message_id, source_id, group_id, topic_id) VALUES(?, 'msg_seed_1', 'src_seed_1', 'grp_1', 'topic-seed')`, seq); err != nil {
		db.Close()
		t.Fatalf("insert group_background_intents failed: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_notice_1', 'grp_1', 'topic-seed', 'platformnotice', 'Researcher joined channel', ?)`, stamp); err != nil {
		db.Close()
		t.Fatalf("insert notice message failed: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO group_background_joins(member_id, group_id, topic_id, origin_message_id, notice_message_id, kind, template_id, provider_id, model) VALUES('mem_preset', 'grp_1', 'topic-seed', 'msg_seed_1', 'msg_notice_1', 'preset', 'preset-researcher', 'pi', 'default')`); err != nil {
		db.Close()
		t.Fatalf("insert group_background_joins failed: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_seed_1', 'msg_seed_1', 'grp_1', 'topic-seed', 'conv_1', 'mem_preset', 'queued', '', '', ?)`, stamp); err != nil {
		db.Close()
		t.Fatalf("insert group_background delivery failed: %v", err)
	}
	if _, err := tx.Exec(`UPDATE group_background_intents SET delivery_id='del_seed_1', recipient_id='mem_preset', route_kind='preset', completed_at=? WHERE sequence=?`, stamp, seq); err != nil {
		db.Close()
		t.Fatalf("settle group_background_intents failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		db.Close()
		t.Fatalf("commit seeded v48 background data failed: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seeded v48 db failed: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(bg_v48) failed: %v", err)
	}
	defer st.Close()

	rep := st.MigrationReport()
	if rep == nil || rep.Action != MigrationMigrated || !rep.AllSHA256Matched || len(rep.PreDigests) != TargetBusinessTablesCount || !rep.Accounting.ZeroSilentDrops {
		t.Fatalf("unexpected migration report: %+v", rep)
	}

	var joinKind, presetID string
	var originMsg sql.NullString
	if err := st.Reader().QueryRow(`SELECT join_kind, preset_template_id, origin_message_id FROM channel_members WHERE id='mem_preset'`).Scan(&joinKind, &presetID, &originMsg); err != nil {
		t.Fatalf("query migrated preset member failed: %v", err)
	}
	if joinKind != "preset" || presetID != "preset-researcher" || !originMsg.Valid || originMsg.String != "msg_seed_1" {
		t.Fatalf("unexpected migrated member preset metadata: joinKind=%q presetID=%q originMsg=%v", joinKind, presetID, originMsg)
	}

	var allowPreset int
	if err := st.Reader().QueryRow(`SELECT allow_zero_member_preset FROM channel_policies WHERE thread_id IS NULL AND is_current = 1`).Scan(&allowPreset); err != nil {
		t.Fatalf("query migrated channel policy failed: %v", err)
	}
	if allowPreset != 1 {
		t.Fatalf("allow_zero_member_preset = %d, want 1", allowPreset)
	}

	var intentState string
	var intentRoute, intentNotice sql.NullString
	if err := st.Reader().QueryRow(`SELECT state, route_kind, join_notice_message_id FROM channel_dispatch_intents WHERE message_id='msg_seed_1'`).Scan(&intentState, &intentRoute, &intentNotice); err != nil {
		t.Fatalf("query migrated channel_dispatch_intents failed: %v", err)
	}
	if intentState != "routed" || !intentRoute.Valid || intentRoute.String != "preset" || !intentNotice.Valid || intentNotice.String != "msg_notice_1" {
		t.Fatalf("unexpected channel_dispatch_intents state=%q route=%v notice=%v", intentState, intentRoute, intentNotice)
	}

	var audCount int
	if err := st.Reader().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE event_type='schema_migrated'`).Scan(&audCount); err != nil || audCount != 1 {
		t.Fatalf("audit_events schema_migrated count = %d (err=%v), want 1", audCount, err)
	}
}

func TestMigrateRealTrialSamplesToTargetV1(t *testing.T) {
	t.Parallel()
	trialDir := strings.TrimSpace(os.Getenv("AGENT_WORKSPACE_TRIAL_DIR"))
	explicitEnv := trialDir != ""
	if !explicitEnv {
		trialDir = filepath.Join("..", "..", ".local", "trial")
	}
	if _, err := os.Stat(trialDir); err != nil {
		if explicitEnv {
			t.Fatalf("AGENT_WORKSPACE_TRIAL_DIR=%q unavailable: %v", trialDir, err)
		}
		t.Skipf("trial samples directory %q not present in isolated environment", trialDir)
	}

	type trialSpec struct {
		name            string
		relPath         string
		expectedVersion int
	}
	samples := []trialSpec{
		{name: "v22", relPath: "20261119-project-identity.KO8u2ObG/legacy/workspace.db", expectedVersion: 22},
		{name: "v33", relPath: "20261124-project-identity-master/v33-predecessor/data/workspace.db", expectedVersion: 33},
		{name: "v35", relPath: "20261124-project-identity-master/v22-to-v35-final/data/workspace.db", expectedVersion: 35},
		{name: "v48_producer", relPath: "20261126-execute-b/6c-producer-diagnosis/A/workspace.db", expectedVersion: 48},
		{name: "v48_successor", relPath: "20261126-execute-capability-ci/worker5/successor-proof.db", expectedVersion: 48},
	}

	var receiptMu sync.Mutex
	receiptResults := make([]map[string]any, 0, len(samples))

	t.Run("samples", func(t *testing.T) {
		for _, s := range samples {
			s := s
			t.Run(s.name, func(t *testing.T) {
				t.Parallel()
				srcPath := filepath.Join(trialDir, s.relPath)
				if _, err := os.Stat(srcPath); err != nil {
					t.Fatalf("required trial DB %s missing: %v", srcPath, err)
				}
				srcSHA := fileSHA256(t, srcPath)

				workDir := t.TempDir()
				workPath := filepath.Join(workDir, "workspace.db")
				if err := copyFileStrict(srcPath, workPath); err != nil {
					t.Fatalf("copy sample db failed: %v", err)
				}
				for _, suffix := range []string{"-wal", "-shm"} {
					if err := copyOptionalSidecar(srcPath+suffix, workPath+suffix); err != nil {
						t.Fatalf("copy sample sidecar %s failed: %v", suffix, err)
					}
				}

				st, err := Open(workPath)
				if err != nil {
					t.Fatalf("Open(%s) failed: %v", s.name, err)
				}
				rep := st.MigrationReport()
				if rep == nil || rep.Action != MigrationMigrated {
					st.Close()
					t.Fatalf("%s expected MigrationMigrated, got %+v", s.name, rep)
				}
				if rep.SourceVersion != s.expectedVersion {
					st.Close()
					t.Fatalf("%s SourceVersion = %d, want %d", s.name, rep.SourceVersion, s.expectedVersion)
				}
				if rep.TargetVersion != TargetUserVersion || !rep.AllSHA256Matched || len(rep.PreDigests) != TargetBusinessTablesCount || !rep.Accounting.ZeroSilentDrops || len(rep.Accounting.UnaccountedSourceTables) != 0 {
					st.Close()
					t.Fatalf("%s migration report check failed: %+v", s.name, rep)
				}
				if rep.IntegrityCheck != "ok" || rep.ForeignKeyViolations != 0 {
					st.Close()
					t.Fatalf("%s integrity=%q fk=%d", s.name, rep.IntegrityCheck, rep.ForeignKeyViolations)
				}
				counts, err := InspectSchemaCounts(st.Writer())
				if err != nil {
					st.Close()
					t.Fatalf("%s InspectSchemaCounts failed: %v", s.name, err)
				}
				if valErr := counts.ValidateTargetV1(); valErr != nil {
					st.Close()
					t.Fatalf("%s unexpected schema counts: %v", s.name, valErr)
				}
				if err := st.Close(); err != nil {
					t.Fatalf("%s Close failed: %v", s.name, err)
				}

				reopened, err := Open(workPath)
				if err != nil {
					t.Fatalf("%s reopen failed: %v", s.name, err)
				}
				if rRep := reopened.MigrationReport(); rRep == nil || rRep.Action != MigrationNoop {
					reopened.Close()
					t.Fatalf("%s expected MigrationNoop on reopen, got %+v", s.name, rRep)
				}
				_ = reopened.Close()
				assertNoMigratingTempFiles(t, workDir)

				if afterSHA := fileSHA256(t, srcPath); afterSHA != srcSHA {
					t.Fatalf("%s mutated original trial DB: before=%s after=%s", s.name, srcSHA, afterSHA)
				}

				receiptMu.Lock()
				receiptResults = append(receiptResults, map[string]any{
					"sample":                  s.name,
					"source_path":             srcPath,
					"source_sha256_unchanged": srcSHA,
					"source_version":          rep.SourceVersion,
					"target_version":          rep.TargetVersion,
					"schema_counts":           counts,
					"accounting":              rep.Accounting,
					"pre_digests":             rep.PreDigests,
					"post_digests":            rep.PostDigests,
					"all_sha256_matched":      rep.AllSHA256Matched,
					"integrity_check":         rep.IntegrityCheck,
					"foreign_key_violations":  rep.ForeignKeyViolations,
					"elapsed_ms":              rep.ElapsedMs,
				})
				receiptMu.Unlock()
			})
		}
	})

	sort.Slice(receiptResults, func(i, j int) bool {
		return receiptResults[i]["sample"].(string) < receiptResults[j]["sample"].(string)
	})

	if receiptPath := strings.TrimSpace(os.Getenv("PHASE1_VERIFY_RECEIPT")); receiptPath != "" {
		if err := os.MkdirAll(filepath.Dir(receiptPath), 0o755); err != nil {
			t.Fatalf("mkdir receipt dir: %v", err)
		}
		payload, err := json.MarshalIndent(map[string]any{
			"schema_family":       TargetSchemaFamily,
			"schema_revision":     TargetSchemaRev,
			"target_user_version": TargetUserVersion,
			"samples_verified":    len(receiptResults),
			"all_samples_passed":  len(receiptResults) == len(samples),
			"results":             receiptResults,
		}, "", "  ")
		if err != nil {
			t.Fatalf("marshal receipt: %v", err)
		}
		if err := os.WriteFile(receiptPath, append(payload, '\n'), 0o600); err != nil {
			t.Fatalf("write receipt %s: %v", receiptPath, err)
		}
	}
}

func TestMigrateFaultInjectionZeroMutation(t *testing.T) {
	t.Parallel()
	versions := []int{22, 48}
	stages := []string{"after_messages", "before_rename"}

	for _, ver := range versions {
		for _, stage := range stages {
			ver, stage := ver, stage
			t.Run(fmt.Sprintf("v%d_%s", ver, stage), func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				dbPath := filepath.Join(dir, "fault.db")
				buildLegacyPrefixDB(t, dbPath, ver)
				beforeSHA := fileSHA256(t, dbPath)

				injected := errors.New("injected fault at " + stage)
				_, err := openStore(dbPath, OpenOptions{SyncMode: SyncFull}, func(s string) error {
					if s == stage {
						return injected
					}
					return nil
				})
				if !errors.Is(err, injected) {
					t.Fatalf("expected injected fault error at %s, got %v", stage, err)
				}
				if afterSHA := fileSHA256(t, dbPath); afterSHA != beforeSHA {
					t.Fatalf("original DB mutated after fault injection at %s: before=%s after=%s", stage, beforeSHA, afterSHA)
				}
				assertNoMigratingTempFiles(t, dir)

				st, err := Open(dbPath)
				if err != nil {
					t.Fatalf("clean recovery Open after fault at %s failed: %v", stage, err)
				}
				rep := st.MigrationReport()
				_ = st.Close()
				if rep == nil || rep.Action != MigrationMigrated || rep.SourceVersion != ver || !rep.AllSHA256Matched || len(rep.PreDigests) != TargetBusinessTablesCount || !rep.Accounting.ZeroSilentDrops {
					t.Fatalf("unexpected recovery report after %s: %+v", stage, rep)
				}
			})
		}
	}
}

func TestMigrateFailsClosedOnUnaccountedTableAndCorruptHistory(t *testing.T) {
	t.Parallel()
	t.Run("unaccounted_nonempty_table", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "rogue.db")
		buildLegacyPrefixDB(t, dbPath, 48)
		db, err := openLegacyWritableSQLite(dbPath)
		if err != nil {
			t.Fatalf("open failed: %v", err)
		}
		if _, err := db.Exec(`CREATE TABLE rogue_legacy_table (id TEXT PRIMARY KEY); INSERT INTO rogue_legacy_table(id) VALUES('r1')`); err != nil {
			db.Close()
			t.Fatalf("insert rogue table failed: %v", err)
		}
		_ = db.Close()
		beforeSHA := fileSHA256(t, dbPath)

		if _, err := Open(dbPath); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for unaccounted table, got %v", err)
		}
		if afterSHA := fileSHA256(t, dbPath); afterSHA != beforeSHA {
			t.Fatalf("source DB mutated on unaccounted table failure")
		}
		assertNoMigratingTempFiles(t, dir)
	})

	t.Run("missing_schema_migrations", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "nohist.db")
		db, err := openLegacyWritableSQLite(dbPath)
		if err != nil {
			t.Fatalf("open failed: %v", err)
		}
		if _, err := db.Exec(`CREATE TABLE unknown_only (id TEXT PRIMARY KEY); INSERT INTO unknown_only(id) VALUES('x')`); err != nil {
			db.Close()
			t.Fatalf("seed failed: %v", err)
		}
		_ = db.Close()

		if _, err := Open(dbPath); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for missing schema_migrations, got %v", err)
		}
		assertNoMigratingTempFiles(t, dir)
	})

	t.Run("non_contiguous_schema_migrations", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "gap.db")
		db, err := openLegacyWritableSQLite(dbPath)
		if err != nil {
			t.Fatalf("open failed: %v", err)
		}
		if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY); INSERT INTO schema_migrations(version) VALUES(1), (3)`); err != nil {
			db.Close()
			t.Fatalf("seed failed: %v", err)
		}
		_ = db.Close()

		if _, err := Open(dbPath); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for non-contiguous schema_migrations, got %v", err)
		}
		assertNoMigratingTempFiles(t, dir)
	})

	t.Run("unsupported_user_version", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "baduv.db")
		db, err := openLegacyWritableSQLite(dbPath)
		if err != nil {
			t.Fatalf("open failed: %v", err)
		}
		if _, err := db.Exec(`PRAGMA user_version = 99`); err != nil {
			db.Close()
			t.Fatalf("set user_version failed: %v", err)
		}
		_ = db.Close()

		if _, err := Open(dbPath); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for unsupported user_version, got %v", err)
		}
		assertNoMigratingTempFiles(t, dir)
	})
}
