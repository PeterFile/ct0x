package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed legacy_v48/*.sql
var legacyV48FS embed.FS

var migrations = loadLegacyV48Migrations()

func loadLegacyV48Migrations() []string {
	entries, err := fs.ReadDir(legacyV48FS, "legacy_v48")
	if err != nil {
		panic(fmt.Sprintf("加载历史迁移目录失败：%v", err))
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		names = append(names, entry.Name())
	}
	slices.Sort(names)
	loaded := make([]string, 0, len(names))
	for _, name := range names {
		raw, err := fs.ReadFile(legacyV48FS, "legacy_v48/"+name)
		if err != nil {
			panic(fmt.Sprintf("读取历史迁移文件 %s 失败：%v", name, err))
		}
		loaded = append(loaded, string(raw))
	}
	return loaded
}

func openReadOnlySQLite(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{
		Scheme:   "file",
		Path:     abs,
		RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)",
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func openLegacyWritableSQLite(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{
		Scheme:   "file",
		Path:     abs,
		RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func tableExists(db *sql.DB, name string) bool {
	var cnt int
	_ = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&cnt)
	return cnt > 0
}

func inspectLegacySchemaVersion(db *sql.DB) (int, bool, error) {
	if !tableExists(db, "schema_migrations") {
		return 0, false, nil
	}
	rows, err := db.Query(`SELECT version FROM schema_migrations ORDER BY version ASC`)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()

	applied := 0
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			return 0, false, err
		}
		applied++
		if version != applied || version > len(migrations) {
			return 0, false, fmt.Errorf("%w：不支持的历史迁移版本 %d（期望连续 %d）", ErrInvalid, version, applied)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	if applied == 0 {
		return 0, false, fmt.Errorf("%w：schema_migrations 记录为空", ErrInvalid)
	}
	return applied, true, nil
}

func copyFileStrict(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func copyOptionalSidecar(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w：拒绝符号链接数据库附属文件", ErrInvalid)
	}
	return copyFileStrict(src, dst)
}

func removeSQLiteFiles(base string) {
	if base == "" {
		return
	}
	_ = os.Remove(base)
	_ = os.Remove(base + "-wal")
	_ = os.Remove(base + "-shm")
}

func normalizeLegacyToV48(srcPath string) (string, int, func(), error) {
	noop := func() {}
	probeDB, err := openReadOnlySQLite(srcPath)
	if err != nil {
		return "", 0, noop, err
	}
	sourceVersion, hasLegacy, err := inspectLegacySchemaVersion(probeDB)
	closeErr := probeDB.Close()
	if err != nil {
		return "", 0, noop, errors.Join(err, closeErr)
	}
	if closeErr != nil {
		return "", 0, noop, closeErr
	}
	if !hasLegacy {
		return "", 0, noop, fmt.Errorf("%w：缺少可识别的历史迁移账本 schema_migrations", ErrInvalid)
	}
	if sourceVersion == len(migrations) {
		return srcPath, sourceVersion, noop, nil
	}

	prePath := filepath.Join(filepath.Dir(srcPath), filepath.Base(srcPath)+".preupgrade."+rand.Text())
	cleanup := func() {
		removeSQLiteFiles(prePath)
	}
	if err := copyFileStrict(srcPath, prePath); err != nil {
		cleanup()
		return "", sourceVersion, noop, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := copyOptionalSidecar(srcPath+suffix, prePath+suffix); err != nil {
			cleanup()
			return "", sourceVersion, noop, err
		}
	}

	preDB, err := openLegacyWritableSQLite(prePath)
	if err != nil {
		cleanup()
		return "", sourceVersion, noop, err
	}
	if _, err := preDB.Exec(`PRAGMA synchronous = OFF; PRAGMA journal_mode = MEMORY; PRAGMA temp_store = MEMORY; PRAGMA cache_size = -16000`); err != nil {
		_ = preDB.Close()
		cleanup()
		return "", sourceVersion, noop, err
	}
	ctx := context.Background()
	tx, err := preDB.BeginTx(ctx, nil)
	if err != nil {
		_ = preDB.Close()
		cleanup()
		return "", sourceVersion, noop, err
	}
	for i := sourceVersion; i < len(migrations); i++ {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			_ = tx.Rollback()
			_ = preDB.Close()
			cleanup()
			return "", sourceVersion, noop, fmt.Errorf("前置升级 v%d -> v%d 失败：%w", sourceVersion, i+1, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version) VALUES(?)`, i+1); err != nil {
			_ = tx.Rollback()
			_ = preDB.Close()
			cleanup()
			return "", sourceVersion, noop, fmt.Errorf("记录前置升级版本 %d 失败：%w", i+1, err)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = preDB.Close()
		cleanup()
		return "", sourceVersion, noop, err
	}
	ic, fkViolations, chkErr := CheckIntegrityAndFK(preDB)
	if chkErr != nil || ic != "ok" || fkViolations != 0 {
		_ = preDB.Close()
		cleanup()
		return "", sourceVersion, noop, fmt.Errorf("前置升级校验失败：integrity=%s fk=%d err=%v", ic, fkViolations, chkErr)
	}
	if err := preDB.Close(); err != nil {
		cleanup()
		return "", sourceVersion, noop, err
	}
	return prePath, sourceVersion, cleanup, nil
}
