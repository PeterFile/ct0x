package store

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestStoreRejectsTargetV1R5WithoutChangingBytes(t *testing.T) {
	for _, journal := range []string{"delete", "wal"} {
		t.Run(journal, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "target.db")
			old, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			if _, err := old.Exec("PRAGMA journal_mode=" + journal + `; PRAGMA wal_autocheckpoint=0;
				PRAGMA user_version=100;
				CREATE TABLE schema_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
				INSERT INTO schema_meta VALUES('schema_family','target_v1'), ('schema_revision','r5');`); err != nil {
				t.Fatal(err)
			}
			if journal == "delete" {
				if err := old.Close(); err != nil {
					t.Fatal(err)
				}
			}
			files := []string{path}
			if journal == "wal" {
				files = append(files, path+"-wal", path+"-shm")
			}
			before := make([][]byte, len(files))
			for i, path := range files {
				before[i], err = os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			db, err := Open(path)
			if db != nil {
				db.Close()
			}
			if !errors.Is(err, domain.Invalid) || !strings.Contains(err.Error(), "拒绝启动") {
				t.Errorf("target_v1 r5 accepted=%t, error=%v; want Chinese refusal", db != nil, err)
			}
			for i, path := range files {
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(after, before[i]) {
					t.Errorf("original %s bytes changed, read error=%v", filepath.Base(path), err)
				}
			}
			if journal == "delete" {
				for _, suffix := range []string{"-wal", "-shm"} {
					if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
						t.Errorf("unexpected %s sidecar, stat error=%v", suffix, err)
					}
				}
			}
		})
	}
}
