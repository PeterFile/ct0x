package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed target_v1.sql
var targetSchemaSQL string

var (
	ErrNotFound = errors.New("未找到记录")
	ErrInvalid  = errors.New("参数无效")
	ErrConflict = errors.New("幂等键对应的请求内容冲突")
)

const (
	TargetUserVersion  = 100
	TargetSchemaFamily = "target_v1"
	TargetSchemaRev    = "r3"
	timestampLayout    = "2006-01-02T15:04:05.000000000Z"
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
		return "", fmt.Errorf("%w：不支持的 --sqlite-sync=%q（仅支持 full|normal）", ErrInvalid, raw)
	}
}

func (m SQLiteSyncMode) pragmaValue() (string, error) {
	switch m {
	case "", SyncFull:
		return "FULL", nil
	case SyncNormal:
		return "NORMAL", nil
	default:
		return "", fmt.Errorf("%w：不支持的同步模式 %q", ErrInvalid, m)
	}
}

type OpenOptions struct {
	SyncMode SQLiteSyncMode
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
	writeDB         *sql.DB
	readDB          *sql.DB
	path            string
	syncMode        SQLiteSyncMode
	userVersion     int
	migrationReport *MigrationReport
	closeOnce       sync.Once
	closeErr        error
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
	return openStore(path, opts, nil)
}

func openStore(path string, opts OpenOptions, faultHook func(stage string) error) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w：数据库路径不能为空", ErrInvalid)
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
	info, err := os.Lstat(abs)
	if err != nil && !os.IsNotExist(err) {
		return nil, storeError("检查数据库路径失败", err)
	}
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w：数据库路径不能是符号链接", ErrInvalid)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("%w：数据库路径不能是目录", ErrInvalid)
		}
	}
	if err := ensureParentNotSymlink(abs); err != nil {
		return nil, err
	}

	var report *MigrationReport
	if err != nil || info.Size() == 0 {
		existedEmpty := err == nil && info.Size() == 0
		report, err = initializeFreshTargetDB(abs, mode)
		if err != nil {
			if !existedEmpty {
				removeSQLiteFiles(abs)
			}
			return nil, storeError("初始化目标数据库失败", err)
		}
	} else {
		probeDB, err := openReadOnlySQLite(abs)
		if err != nil {
			return nil, storeError("只读探测数据库失败", err)
		}
		var uv int
		if err := probeDB.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
			return nil, storeError("读取数据库版本失败", errors.Join(err, probeDB.Close()))
		}
		var family, rev string
		hasMeta := tableExists(probeDB, "schema_meta")
		if hasMeta {
			_ = probeDB.QueryRow(`SELECT value FROM schema_meta WHERE key='schema_family'`).Scan(&family)
			_ = probeDB.QueryRow(`SELECT value FROM schema_meta WHERE key='schema_revision'`).Scan(&rev)
		}
		if uv == TargetUserVersion && family == TargetSchemaFamily {
			ic, fkCount, chkErr := CheckIntegrityAndFK(probeDB)
			counts, cntErr := InspectSchemaCounts(probeDB)
			closeErr := probeDB.Close()
			if chkErr != nil || cntErr != nil || closeErr != nil || ic != "ok" || fkCount != 0 || rev != TargetSchemaRev {
				return nil, fmt.Errorf("%w：既有目标数据库结构校验失败（ic=%s fk=%d rev=%s tables=%d triggers=%d）",
					ErrInvalid, ic, fkCount, rev, counts.UserTables, counts.Triggers)
			}
			if valErr := counts.ValidateTargetV1(); valErr != nil {
				return nil, fmt.Errorf("%w：%v", ErrInvalid, valErr)
			}
			report = &MigrationReport{
				Action:               MigrationNoop,
				SourceVersion:        TargetUserVersion,
				TargetVersion:        TargetUserVersion,
				AllSHA256Matched:     true,
				IntegrityCheck:       ic,
				ForeignKeyViolations: fkCount,
			}
		} else {
			if closeErr := probeDB.Close(); closeErr != nil {
				return nil, storeError("关闭探测连接失败", closeErr)
			}
			if uv != 0 {
				return nil, fmt.Errorf("%w：不支持的数据库 user_version=%d", ErrInvalid, uv)
			}
			report, err = migrateToTargetV1Atomic(abs, mode, faultHook)
			if err != nil {
				return nil, storeError("原子迁移数据库失败", err)
			}
		}
	}

	writeDB, readDB, err := openWALPools(abs, mode)
	if err != nil {
		return nil, storeError("打开 WAL 连接池失败", err)
	}
	return &Store{
		writeDB:         writeDB,
		readDB:          readDB,
		path:            abs,
		syncMode:        mode,
		userVersion:     TargetUserVersion,
		migrationReport: report,
	}, nil
}

func ensureParentNotSymlink(absPath string) error {
	parent := filepath.Dir(absPath)
	info, err := os.Lstat(parent)
	if err != nil {
		return storeError("检查数据库目录失败", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w：数据库父目录不能是符号链接", ErrInvalid)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w：数据库父路径不是目录", ErrInvalid)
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
			"_pragma=journal_mode(WAL)&_pragma=synchronous(%s)&_pragma=fullfsync(0)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=wal_autocheckpoint(1000)&_txlock=immediate",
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

func initializeFreshTargetDB(absPath string, syncMode SQLiteSyncMode) (*MigrationReport, error) {
	t0 := time.Now()
	syncPragma, err := syncMode.pragmaValue()
	if err != nil {
		return nil, err
	}
	wDSN := url.URL{
		Scheme: "file",
		Path:   absPath,
		RawQuery: fmt.Sprintf(
			"_pragma=journal_mode(WAL)&_pragma=synchronous(%s)&_pragma=fullfsync(0)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=wal_autocheckpoint(1000)&_txlock=immediate",
			syncPragma,
		),
	}
	db, err := sql.Open("sqlite", wDSN.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if _, err := tx.ExecContext(ctx, targetSchemaSQL); err != nil {
		return nil, errors.Join(err, tx.Rollback(), db.Close())
	}
	for k, v := range map[string]string{
		"schema_family":       TargetSchemaFamily,
		"schema_revision":     TargetSchemaRev,
		"schema_version":      "100",
		"migrated_from":       "fresh",
		"migration_timestamp": nowUTC(),
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_meta(key, value) VALUES(?, ?)`, k, v); err != nil {
			return nil, errors.Join(err, tx.Rollback(), db.Close())
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	ic, fkCount, chkErr := CheckIntegrityAndFK(db)
	closeErr := db.Close()
	if chkErr != nil || closeErr != nil || ic != "ok" || fkCount != 0 {
		return nil, fmt.Errorf("新库校验失败：integrity=%s fk=%d err=%v close=%v", ic, fkCount, chkErr, closeErr)
	}
	return &MigrationReport{
		Action:               MigrationFresh,
		SourceVersion:        0,
		TargetVersion:        TargetUserVersion,
		AllSHA256Matched:     true,
		IntegrityCheck:       ic,
		ForeignKeyViolations: fkCount,
		ElapsedMs:            float64(time.Since(t0).Microseconds()) / 1000.0,
	}, nil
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

func (s *Store) Writer() *sql.DB { return s.writeDB }
func (s *Store) Reader() *sql.DB { return s.readDB }
func (s *Store) SyncMode() SQLiteSyncMode {
	return s.syncMode
}
func (s *Store) UserVersion() int { return s.userVersion }
func (s *Store) MigrationReport() *MigrationReport {
	return s.migrationReport
}

func (s *Store) ExecWriteTx(ctx context.Context, fn func(*sql.Tx) error) error {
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
