package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestStoreProviderChoiceRequiresDigest(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "target.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, digest := range []string{"", strings.Repeat("g", 64)} {
		choice := domain.ProviderChoice{
			ProviderBinary: domain.ProviderBinary{Path: "/fixture/codex", Version: "0.173.0"},
			ContentSHA256:  digest,
		}
		if err := db.Update(context.Background(), func(tx domain.Transaction) error {
			return tx.SaveProviderChoice("codex", choice)
		}); err == nil {
			t.Errorf("saved choice with invalid digest %q", digest)
		}
	}
}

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
			assertRejectedWithoutChanges(t, path, journal == "wal")
		})
	}
}

func TestStoreRejectsR6WithoutProviderSnapshotIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, journal, extraDDL string
	}{
		{name: "missing", journal: "delete"},
		{name: "view_in_wal", journal: "wal", extraDDL: `CREATE VIEW provider_status_snapshots AS SELECT id FROM provider_observations;`},
		{name: "prior_shape", journal: "delete", extraDDL: `CREATE TABLE provider_status_snapshots(
			id TEXT NOT NULL, path TEXT NOT NULL, version TEXT NOT NULL, transport TEXT NOT NULL, snapshot_json TEXT NOT NULL,
			PRIMARY KEY (id, path, version, transport)) STRICT, WITHOUT ROWID;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "target.db")
			db, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			broken, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer broken.Close()
			if _, err := broken.Exec("PRAGMA journal_mode=" + tc.journal + `; PRAGMA wal_autocheckpoint=0;
				DROP TABLE provider_status_snapshots;` + tc.extraDDL); err != nil {
				t.Fatal(err)
			}
			if tc.journal == "delete" {
				if err := broken.Close(); err != nil {
					t.Fatal(err)
				}
			}
			assertRejectedWithoutChanges(t, path, tc.journal == "wal")
		})
	}
}

func assertRejectedWithoutChanges(t *testing.T, path string, wal bool) {
	t.Helper()
	files := []string{path}
	if wal {
		files = append(files, path+"-wal", path+"-shm")
	}
	before := make([][]byte, len(files))
	for i, file := range files {
		var err error
		before[i], err = os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := Open(path)
	if db != nil {
		db.Close()
	}
	if !errors.Is(err, domain.Invalid) || !strings.Contains(err.Error(), "拒绝启动") {
		t.Errorf("incompatible database accepted=%t, error=%v; want Chinese refusal", db != nil, err)
	}
	for i, file := range files {
		after, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(after, before[i]) {
			t.Errorf("original %s bytes changed, read error=%v", filepath.Base(file), err)
		}
	}
	if !wal {
		for _, suffix := range []string{"-wal", "-shm"} {
			if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
				t.Errorf("unexpected %s sidecar, stat error=%v", suffix, err)
			}
		}
	}
}

func TestStoreProviderAccountConstraints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.db")
	db, err := Open(path)
	requireOK(t, err)
	defer db.Close()
	account := domain.ProviderAccount{ID: "first", ProviderID: "external", Label: "Personal", Priority: 1, Default: true, Revision: 1, AuthRevision: 1}
	requireOK(t, db.Update(t.Context(), func(tx domain.Transaction) error {
		requireOK(t, tx.SaveProviderAccount(account))
		account.ID, account.Label, account.Priority = "second", "Work", 2
		if err := tx.SaveProviderAccount(account); !errors.Is(err, domain.Conflict) {
			t.Fatalf("duplicate default account: %v", err)
		}
		account.Default, account.Label = false, "personal"
		if err := tx.SaveProviderAccount(account); !errors.Is(err, domain.Conflict) {
			t.Fatalf("duplicate account label: %v", err)
		}
		account.Label = "Work"
		requireOK(t, tx.SaveProviderAccount(account))
		account.ID, account.ProviderID, account.Default = "third", "another", true
		requireOK(t, tx.SaveProviderAccount(account))
		invalid := account
		invalid.ID, invalid.ProviderID = "invalid", ""
		if err := tx.SaveProviderAccount(invalid); !errors.Is(err, domain.Invalid) {
			t.Fatalf("empty provider ID: %v", err)
		}
		return nil
	}))
	reopened, err := Open(path)
	requireOK(t, err)
	defer reopened.Close()
	requireOK(t, reopened.View(t.Context(), func(r domain.Reader) error {
		accounts, err := r.ProviderAccounts()
		requireOK(t, err)
		if len(accounts) != 3 || accounts[0] != account || accounts[1].ID != "first" || accounts[2].ID != "second" {
			t.Fatalf("provider accounts = %+v", accounts)
		}
		return nil
	}))
}

func TestStoreRejectsIncompleteAccountSchema(t *testing.T) {
	for _, statement := range []string{"DROP TABLE account_policies", "DROP INDEX provider_default_account"} {
		t.Run(statement, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "target.db")
			db, err := Open(path)
			requireOK(t, err)
			defer db.Close()
			_, err = db.writeDB.Exec(statement)
			requireOK(t, err)
			assertRejectedWithoutChanges(t, path, true)
		})
	}
}

func TestStoreProviderAccountInvalidatesQuotaAndRouteLimits(t *testing.T) {
	f := newFixture(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		account := domain.ProviderAccount{ID: "first", ProviderID: "external", Label: "Work", Priority: 1, Revision: 1, AuthRevision: 1}
		requireOK(t, tx.SaveProviderAccount(account))
		for _, action := range []string{"reauth", "delete"} {
			route := domain.ExecutionRoute{ProviderID: account.ProviderID, AccountID: account.ID, AccountRevision: account.AuthRevision}
			quota := domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: account.ProviderID, AccountID: account.ID}, AuthRevision: account.AuthRevision, Status: "ok"}
			requireOK(t, tx.SaveAccountQuota(quota))
			requireOK(t, tx.RecordRouteLimit(route, "wakeup", domain.RouteLimit{Outcome: domain.ModelRateLimited, ObservedAt: f.at}))
			account.Revision++
			requireOK(t, tx.SaveProviderAccount(account))
			_, err := tx.AccountQuota(route.ProviderID, route.AccountID, route.AccountRevision)
			requireOK(t, err)
			limits, err := tx.RouteLimits(route, "wakeup")
			requireOK(t, err)
			if len(limits) != 1 {
				t.Fatalf("account edit cleared route limit before %s", action)
			}
			if action == "reauth" {
				account.AuthRevision++
				requireOK(t, tx.SaveProviderAccount(account))
			} else {
				requireOK(t, tx.DeleteProviderAccount(account.ID))
			}
			if _, err := tx.AccountQuota(route.ProviderID, route.AccountID, route.AccountRevision); !errors.Is(err, domain.NotFound) {
				t.Fatalf("quota after %s: %v", action, err)
			}
			limits, err = tx.RouteLimits(route, "wakeup")
			requireOK(t, err)
			if len(limits) != 0 {
				t.Fatalf("route limits after %s: %+v", action, limits)
			}
		}
		return nil
	}))
}
