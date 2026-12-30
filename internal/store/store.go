package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/domain"
)

//go:embed target_v1.sql
var targetSchemaSQL string

const (
	TargetUserVersion     = 100
	databaseApplicationID = 0x41574354
	teamApplicationID     = 0x4157544D
	TargetSchemaFamily    = "target_v1"
	TargetSchemaRev       = domain.SchemaRevision
	defaultWorkspaceID    = "workspace-default"
	timestampLayout       = "2006-01-02T15:04:05.000000000Z"
)

type SQLiteSyncMode string

const (
	SyncFull   SQLiteSyncMode = "full"
	SyncNormal SQLiteSyncMode = "normal"
)

func ParseSQLiteSyncMode(raw string) (SQLiteSyncMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(SyncFull):
		return SyncFull, nil
	case string(SyncNormal):
		return SyncNormal, nil
	default:
		return "", fmt.Errorf("%w：不支持的 --sqlite-sync=%q（仅支持 full|normal）", domain.Invalid, raw)
	}
}

func (m SQLiteSyncMode) pragmaValue() (string, error) {
	switch m {
	case "", SyncFull:
		return "FULL", nil
	case SyncNormal:
		return "NORMAL", nil
	default:
		return "", fmt.Errorf("%w：不支持的同步模式 %q", domain.Invalid, m)
	}
}

type OpenOptions struct {
	TeamWorkspace bool
	SyncMode      SQLiteSyncMode
}

type PragmaSnapshot struct {
	JournalMode       string
	Synchronous       int
	Fullfsync         int
	ForeignKeys       int
	BusyTimeout       int
	WalAutocheckpoint int
	ReaderQueryOnly   int
}

type Store struct {
	writeDB     *sql.DB
	readDB      *sql.DB
	syncMode    SQLiteSyncMode
	userVersion int
	closeOnce   sync.Once
	closeErr    error
}

func storeError(prefix string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s：%w", prefix, err)
}

func nowUTC() string {
	return time.Now().UTC().Format(timestampLayout)
}

func Open(path string) (*Store, error) {
	return OpenWithOptions(path, OpenOptions{SyncMode: SyncFull})
}

func OpenWithOptions(path string, opts OpenOptions) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w：数据库路径不能为空", domain.Invalid)
	}
	if opts.SyncMode == "" {
		opts.SyncMode = SyncFull
	}
	mode, err := ParseSQLiteSyncMode(string(opts.SyncMode))
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, storeError("解析数据库路径失败", err)
	}
	if err := ensureParentNotSymlink(abs); err != nil {
		return nil, err
	}
	existing, err := existingDatabase(abs)
	if err != nil {
		return nil, err
	}
	hostID, err := teamDirectoryHost(abs, existing, opts.TeamWorkspace)
	if err != nil {
		return nil, err
	}
	if existing {
		if err := verifyExistingTargetDB(abs, hostID); err != nil {
			return nil, err
		}
	} else if err := initializeWorkspaceDB(abs, mode, opts.TeamWorkspace); err != nil {
		return nil, storeError("初始化目标数据库失败", err)
	}

	writeDB, readDB, err := openWALPools(abs, mode)
	if err != nil {
		return nil, storeError("打开 WAL 连接池失败", err)
	}
	if _, err := writeDB.Exec(traceIndexes); err != nil {
		return nil, storeError("初始化运行追踪索引失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(repositorySchema + taskRepositorySchema); err != nil {
		return nil, storeError("初始化项目仓库失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(attachmentSchema); err != nil {
		return nil, storeError("初始化聊天附件失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(deadLetterSchema); err != nil {
		return nil, storeError("初始化投递恢复记录失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(inboxSchema); err != nil {
		return nil, storeError("初始化收件箱失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(budgetSchema); err != nil {
		return nil, storeError("初始化执行预算失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(inspectionSchema); err != nil {
		return nil, storeError("初始化主动建议失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(botSchema + primaryBotSchema); err != nil {
		return nil, storeError("初始化工作区 Bot 失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(directChatSchema + directQuestionSchema + chatBranchSchema + directTeamSchema + directRoutineSchema); err != nil {
		return nil, storeError("初始化私聊失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(conversationSchema + botCheckinSchema); err != nil {
		return nil, storeError("初始化会话列表失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(scheduleSchema); err != nil {
		return nil, storeError("初始化定时工作失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(botDocumentSchema); err != nil {
		return nil, storeError("初始化 Bot 文档历史失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(botMemorySchema); err != nil {
		return nil, storeError("初始化 Bot 记忆失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(routingSchema); err != nil {
		return nil, storeError("初始化备用账号设置失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(skillImportSchema); err != nil {
		return nil, storeError("初始化技能来源失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(changesSchema + artifactSchema); err != nil {
		return nil, storeError("初始化文件变更记录失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(artifactNoteSchema); err != nil {
		return nil, storeError("初始化产物批注失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(worktreeSyncSchema); err != nil {
		return nil, storeError("初始化工作树同步记录失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(publicationSchema + publicationRequestSchema); err != nil {
		return nil, storeError("初始化工作树发布记录失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(outcomeSchema); err != nil {
		return nil, storeError("初始化任务交付报告失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(taskDependencySchema); err != nil {
		return nil, storeError("初始化任务依赖失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(taskStateIndexes); err != nil {
		return nil, storeError("初始化任务状态索引失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(turnRouteSchema + executorSwitchSchema); err != nil {
		return nil, storeError("初始化执行路线失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(replyStepIndexes); err != nil {
		return nil, storeError("初始化回复步骤索引失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(quotaSchema); err != nil {
		return nil, storeError("初始化账号额度失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if _, err := writeDB.Exec(quickChannelSchema); err != nil {
		return nil, storeError("初始化快捷会话失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	if err := initializeSearchIndex(writeDB); err != nil {
		return nil, storeError("构建全文检索索引失败", errors.Join(err, readDB.Close(), writeDB.Close()))
	}
	return &Store{
		writeDB:     writeDB,
		readDB:      readDB,
		syncMode:    mode,
		userVersion: TargetUserVersion,
	}, nil
}

func existingDatabase(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return false, storeError("检查数据库路径失败", err)
	}
	existing := err == nil
	if existing && (!info.Mode().IsRegular() || info.Size() == 0) {
		return false, unrecognizedDatabase(0)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		sidecar, err := os.Lstat(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return false, storeError("检查数据库附属文件失败", err)
		}
		if !existing || suffix == "-journal" || !sidecar.Mode().IsRegular() {
			return false, unrecognizedDatabase(0)
		}
	}
	return existing, nil
}

func unrecognizedDatabase(version int) error {
	return fmt.Errorf("%w：这是旧版或无法识别的工作区数据库（user_version=%d）。新版仅接受新格式 %s %s，已拒绝启动。请选择新的数据库路径。原库已保留",
		domain.Invalid, version, TargetSchemaFamily, TargetSchemaRev)
}

func verifyExistingTargetDB(absPath, hostID string) error {
	probePath, query, cleanup, err := probeLocation(absPath)
	if err != nil {
		return storeError("准备只读探测失败", err)
	}
	defer cleanup()
	probeDB, err := openReadOnlySQLite(probePath, query)
	if err != nil {
		return storeError("只读探测数据库失败", err)
	}
	if err := inspectWorkspaceSchema(probeDB, hostID); err != nil {
		return errors.Join(err, probeDB.Close())
	}
	ic, fkCount, chkErr := CheckIntegrityAndFK(probeDB)
	closeErr := probeDB.Close()
	if chkErr != nil || closeErr != nil || ic != "ok" || fkCount != 0 {
		return fmt.Errorf("%w：既有工作区数据库完整性校验失败（integrity=%s，外键异常=%d）",
			errors.Join(domain.Invalid, chkErr, closeErr), ic, fkCount)
	}
	return nil
}

type schemaQueries interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

func inspectWorkspaceSchema(db schemaQueries, hostID string) error {
	team := hostID != ""
	var uv, applicationID int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		return errors.Join(unrecognizedDatabase(0), storeError("读取数据库版本失败", err))
	}
	if err := db.QueryRow(`PRAGMA application_id`).Scan(&applicationID); err != nil {
		return errors.Join(unrecognizedDatabase(uv), storeError("读取数据库标识失败", err))
	}
	if uv != TargetUserVersion || (applicationID != databaseApplicationID && applicationID != teamApplicationID) || !tableExists(db, "schema_meta") {
		return unrecognizedDatabase(uv)
	}
	if team != (applicationID == teamApplicationID) {
		if team {
			return fmt.Errorf("%w：不能将个人工作区转为团队工作区，请指定独立的空目录", domain.Invalid)
		}
		return fmt.Errorf("%w：这是团队专用工作区，重启时必须指定 --team-workspace", domain.Invalid)
	}
	var host string
	err := db.QueryRow(`SELECT value FROM schema_meta WHERE key='team_host_id'`).Scan(&host)
	if team {
		var node string
		if err != nil || host != hostID || db.QueryRow(`SELECT id FROM execution_nodes WHERE is_default=1`).Scan(&node) != nil || host != node {
			return fmt.Errorf("%w：团队主机身份与默认执行节点不一致，已拒绝启动", domain.Invalid)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w：个人工作区的主机身份异常，已拒绝启动", domain.Invalid)
	}
	var family, rev, searchRev string
	if err := db.QueryRow(`SELECT value FROM schema_meta WHERE key='schema_family'`).Scan(&family); err != nil {
		return unrecognizedDatabase(uv)
	}
	if err := db.QueryRow(`SELECT value FROM schema_meta WHERE key='schema_revision'`).Scan(&rev); err != nil {
		return unrecognizedDatabase(uv)
	}
	if err := db.QueryRow(`SELECT value FROM schema_meta WHERE key='search_index_revision'`).Scan(&searchRev); err != nil {
		return unrecognizedDatabase(uv)
	}
	if family != TargetSchemaFamily || rev != TargetSchemaRev ||
		(searchRev != searchIndexVersion && searchRev != previousSearchIndexVersion) ||
		!hasProviderSnapshotSchema(db) || !hasDecisionReporterSchema(db) {
		return unrecognizedDatabase(uv)
	}
	var validLayout bool
	err = db.QueryRow(`SELECT
		EXISTS(SELECT 1 FROM pragma_table_info('channels') WHERE name='default_chat_member_id')
		AND EXISTS(SELECT 1 FROM pragma_table_info('messages') WHERE name='subarea_id')
		AND EXISTS(SELECT 1 FROM pragma_table_info('sessions') WHERE name='generation')
		AND EXISTS(SELECT 1 FROM pragma_table_info('turns') WHERE name='task_id')
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='task_message_links')
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='turn_wakeups')
		AND EXISTS(SELECT 1 FROM pragma_table_info('message_steers') WHERE name='target_json')
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='root_budget_deliveries')
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='account_policies')
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type='index' AND name='provider_default_account' AND tbl_name='provider_accounts')
		AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='threads')`).Scan(&validLayout)
	if err != nil || !validLayout {
		return unrecognizedDatabase(uv)
	}
	return nil
}

func probeLocation(path string) (string, string, func(), error) {
	_, err := os.Lstat(path + "-wal")
	if os.IsNotExist(err) {
		return path, "&immutable=1", func() {}, nil
	}
	if err != nil {
		return "", "", nil, err
	}
	dir, err := os.MkdirTemp("", "agent-workspace-probe-")
	if err != nil {
		return "", "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	copyPath := filepath.Join(dir, "probe.sqlite")
	for _, suffix := range []string{"", "-wal"} {
		if err := copyProbeFile(path+suffix, copyPath+suffix); err != nil {
			cleanup()
			return "", "", nil, err
		}
	}
	return copyPath, "", cleanup, nil
}

func copyProbeFile(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	return errors.Join(copyErr, output.Close())
}

func openReadOnlySQLite(absPath, query string) (*sql.DB, error) {
	dsn := url.URL{
		Scheme:   "file",
		Path:     absPath,
		RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)" + query,
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func tableExists(db schemaQueries, name string) bool {
	var cnt int
	_ = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&cnt)
	return cnt > 0
}

func hasProviderSnapshotSchema(db schemaQueries) bool {
	var present bool
	err := db.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM pragma_table_info('provider_status_snapshots') WHERE name='executable_identity' AND pk=5)`).Scan(&present)
	return err == nil && present
}

func hasDecisionReporterSchema(db schemaQueries) bool {
	var present bool
	err := db.QueryRow(`SELECT
		EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='decision_reporters')
		AND EXISTS(SELECT 1 FROM sqlite_master WHERE type='index' AND name='idx_decision_reporters_current' AND tbl_name='decision_reporters')
		AND EXISTS(SELECT 1 FROM sqlite_master WHERE type='trigger' AND name='decision_reporters_supersede' AND tbl_name='decisions')`).Scan(&present)
	return err == nil && present
}

func removeSQLiteFiles(base string) {
	if base == "" {
		return
	}
	_ = os.Remove(base)
	_ = os.Remove(base + "-wal")
	_ = os.Remove(base + "-shm")
}

func CheckIntegrityAndFK(db *sql.DB) (string, int, error) {
	return checkIntegrityAndFK(db)
}

func checkIntegrityAndFK(db schemaQueries) (string, int, error) {
	var ic string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&ic); err != nil {
		return "", 0, err
	}
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return ic, 0, err
	}
	defer rows.Close()
	fkViolations := 0
	for rows.Next() {
		var tbl, parent string
		var rowid, fkid sql.NullInt64
		if err := rows.Scan(&tbl, &rowid, &parent, &fkid); err != nil {
			return ic, fkViolations, err
		}
		fkViolations++
	}
	return ic, fkViolations, rows.Err()
}

func ensureParentNotSymlink(absPath string) error {
	parent := filepath.Dir(absPath)
	info, err := os.Lstat(parent)
	if err != nil {
		return storeError("检查数据库目录失败", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w：数据库父目录不能是符号链接", domain.Invalid)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w：数据库父路径不是目录", domain.Invalid)
	}
	return nil
}

func openWALPools(absPath string, syncMode SQLiteSyncMode) (*sql.DB, *sql.DB, error) {
	syncPragma, err := syncMode.pragmaValue()
	if err != nil {
		return nil, nil, err
	}
	wDSN := url.URL{
		Scheme: "file",
		Path:   absPath,
		RawQuery: fmt.Sprintf(
			"mode=rw&_pragma=journal_mode(WAL)&_pragma=synchronous(%s)&_pragma=fullfsync(0)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=wal_autocheckpoint(1000)&_txlock=immediate",
			syncPragma,
		),
	}
	writeDB, err := sql.Open("sqlite", wDSN.String())
	if err != nil {
		return nil, nil, err
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	if err := writeDB.Ping(); err != nil {
		return nil, nil, errors.Join(err, writeDB.Close())
	}

	rDSN := url.URL{
		Scheme:   "file",
		Path:     absPath,
		RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)",
	}
	readDB, err := sql.Open("sqlite", rDSN.String())
	if err != nil {
		return nil, nil, errors.Join(err, writeDB.Close())
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)
	if err := readDB.Ping(); err != nil {
		return nil, nil, errors.Join(err, readDB.Close(), writeDB.Close())
	}
	return writeDB, readDB, nil
}

func initializeWorkspaceDB(absPath string, syncMode SQLiteSyncMode, team bool) (err error) {
	syncPragma, err := syncMode.pragmaValue()
	if err != nil {
		return err
	}
	file, err := os.OpenFile(absPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			removeSQLiteFiles(absPath)
		}
	}()
	if err := file.Close(); err != nil {
		return err
	}
	wDSN := url.URL{
		Scheme: "file",
		Path:   absPath,
		RawQuery: fmt.Sprintf(
			"mode=rw&_pragma=journal_mode(WAL)&_pragma=synchronous(%s)&_pragma=fullfsync(0)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=wal_autocheckpoint(1000)&_txlock=immediate",
			syncPragma,
		),
	}
	db, err := sql.Open("sqlite", wDSN.String())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errors.Join(err, db.Close())
	}
	if _, err := tx.ExecContext(ctx, targetSchemaSQL); err != nil {
		return errors.Join(err, tx.Rollback(), db.Close())
	}
	for _, schema := range []string{steerSchemaSQL, rootBudgetSchemaSQL, searchIndexSQL} {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return errors.Join(err, tx.Rollback(), db.Close())
		}
	}
	nodeID := rand.Text()
	applicationID, workspaceName := databaseApplicationID, "默认工作空间"
	if team {
		applicationID, workspaceName = teamApplicationID, "团队工作区"
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_meta(key, value) VALUES('team_host_id', ?)`, nodeID); err != nil {
			return errors.Join(err, tx.Rollback(), db.Close())
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id = %d", applicationID)); err != nil {
		return errors.Join(err, tx.Rollback(), db.Close())
	}
	for k, v := range map[string]string{
		"schema_family":         TargetSchemaFamily,
		"schema_revision":       TargetSchemaRev,
		"schema_version":        "100",
		"search_index_revision": searchIndexVersion,
		"created_at":            nowUTC(),
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_meta(key, value) VALUES(?, ?)`, k, v); err != nil {
			return errors.Join(err, tx.Rollback(), db.Close())
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO workspaces(id,name,is_default) VALUES(?, ?, 1)`, defaultWorkspaceID, workspaceName); err != nil {
		return errors.Join(err, tx.Rollback(), db.Close())
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO execution_nodes(id,is_default) VALUES(?,1)`, nodeID); err != nil {
		return errors.Join(err, tx.Rollback(), db.Close())
	}
	if err := tx.Commit(); err != nil {
		return errors.Join(err, db.Close())
	}
	ic, fkCount, chkErr := CheckIntegrityAndFK(db)
	closeErr := db.Close()
	if chkErr != nil || closeErr != nil || ic != "ok" || fkCount != 0 {
		return fmt.Errorf("新库校验失败：integrity=%s fk=%d err=%v close=%v", ic, fkCount, chkErr, closeErr)
	}
	if team {
		return bindTeamDirectory(absPath, nodeID)
	}
	return nil
}

func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		var errs []error
		if s.readDB != nil {
			if err := s.readDB.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if s.writeDB != nil {
			var busy, logPages, ckpt int
			if err := s.writeDB.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logPages, &ckpt); err != nil {
				errs = append(errs, err)
			} else if busy != 0 {
				errs = append(errs, fmt.Errorf("关闭检查点仍被占用：busy=%d log=%d ckpt=%d", busy, logPages, ckpt))
			}
			if err := s.writeDB.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) > 0 {
			s.closeErr = storeError("关闭数据库失败", errors.Join(errs...))
		}
	})
	return s.closeErr
}

func (s *Store) SyncMode() SQLiteSyncMode { return s.syncMode }
func (s *Store) UserVersion() int         { return s.userVersion }

func (s *Store) InspectPragmas(ctx context.Context) (PragmaSnapshot, error) {
	var p PragmaSnapshot
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&p.JournalMode); err != nil {
		return p, err
	}
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&p.Synchronous); err != nil {
		return p, err
	}
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA fullfsync`).Scan(&p.Fullfsync); err != nil {
		return p, err
	}
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&p.ForeignKeys); err != nil {
		return p, err
	}
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&p.BusyTimeout); err != nil {
		return p, err
	}
	if err := s.writeDB.QueryRowContext(ctx, `PRAGMA wal_autocheckpoint`).Scan(&p.WalAutocheckpoint); err != nil {
		return p, err
	}
	if err := s.readDB.QueryRowContext(ctx, `PRAGMA query_only`).Scan(&p.ReaderQueryOnly); err != nil {
		return p, err
	}
	return p, nil
}
