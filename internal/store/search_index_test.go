package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSearchIndexMigrationRollbackAndOfflineWrites(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "history.sqlite")
	seedHistorySearch(t, path, 1_500)
	writeDB, readDB, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = writeDB.ExecContext(ctx, "CREATE TABLE search_skill_han(owned_test_value TEXT)")
	requireOK(t, err)
	requireOK(t, readDB.Close())
	requireOK(t, writeDB.Close())

	failed, err := Open(path)
	if failed != nil || err == nil || !strings.Contains(err.Error(), "构建全文检索索引失败") {
		t.Fatalf("migration with a conflicting fixture = %v, %v", failed, err)
	}
	writeDB, readDB, err = openWALPools(path, SyncFull)
	requireOK(t, err)
	var count int
	requireOK(t, readDB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema
		WHERE name IN ('search_pending_messages','search_message_trigram','search_message_insert')`).Scan(&count))
	if count != 0 {
		t.Fatalf("rollback left %d derived objects", count)
	}
	requireOK(t, readDB.QueryRowContext(ctx, `SELECT count(*) FROM schema_meta WHERE key='search_index_revision'`).Scan(&count))
	if count != 0 {
		t.Fatal("rollback published a completion marker")
	}
	_, err = writeDB.ExecContext(ctx, "DROP TABLE search_skill_han")
	requireOK(t, err)
	requireOK(t, readDB.Close())
	requireOK(t, writeDB.Close())

	db, err := Open(path)
	requireOK(t, err)
	checkHistorySearchResult(t, db, historySearchBenchmarkScope, domain.HistoryQuery{Text: "迁移闩锁"})
	requireOK(t, db.Close())

	writeDB, readDB, err = openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = writeDB.ExecContext(ctx, `INSERT INTO messages(sequence,id,project_id,channel_id,thread_id,sender_id,source_kind,content,created_at)
		SELECT MAX(sequence)+1,'offline-insert',?, ?, 'search-thread-a','local-user','local_user_chat','外部新增锦囊',MAX(created_at)
		FROM messages`, historySearchBenchmarkScope.ProjectID, historySearchBenchmarkScope.ChannelID)
	requireOK(t, err)
	_, err = writeDB.ExecContext(ctx, `INSERT INTO skill_snapshots(id,name,source_kind,source_uri,content_sha256,metadata_json,created_at)
		VALUES('offline-skill','offline','user','offline-stream',?, '{"description":"旧版添加锦囊"}', ?)`, strings.Repeat("a", 64), nowUTC())
	requireOK(t, err)
	requireOK(t, readDB.Close())
	requireOK(t, writeDB.Close())

	for i := 0; i < 2; i++ {
		db, err = Open(path)
		requireOK(t, err)
		requireOK(t, db.View(ctx, func(r domain.Reader) error {
			for _, text := range []string{"外部新增锦囊", "锦囊"} {
				page, err := r.History(historySearchBenchmarkScope, domain.HistoryQuery{Text: text})
				requireOK(t, err)
				if len(page.Items) != 1 || page.Items[0].ID != "offline-insert" {
					t.Fatalf("offline message after reopen for %q = %+v", text, page)
				}
			}
			for _, text := range []string{"添加锦囊", "锦囊"} {
				page, err := r.Skills(historySearchBenchmarkScope, text, domain.PageQuery{})
				requireOK(t, err)
				if len(page.Items) != 1 || page.Items[0].ID != "offline-skill" {
					t.Fatalf("offline skill after reopen for %q = %+v", text, page)
				}
			}
			return nil
		}))
		requireOK(t, db.Close())
	}
}

func TestSearchIndexRebuildsAfterUnicodeVersionChange(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	message := f.message("unicode-version")
	message.Content = "重建短词索引 稽核"
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(message)
		return err
	}))

	var path string
	requireOK(t, f.db.writeDB.QueryRowContext(f.ctx, `SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path))
	_, err := f.db.writeDB.ExecContext(f.ctx, `UPDATE schema_meta SET value='1/0.0.0' WHERE key='search_index_revision';
		INSERT INTO search_message_han(search_message_han) VALUES('delete-all');`)
	requireOK(t, err)
	q := domain.HistoryQuery{Text: "稽核"}
	page, err := queryHistorySearch(f.db, f.scope, q, repository.History)
	requireOK(t, err)
	if len(page.Items) != 0 {
		t.Fatalf("fixture unexpectedly retained derived term: %+v", page)
	}
	requireOK(t, f.db.Close())

	reopened, err := Open(path)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, reopened.Close()) })
	var version string
	requireOK(t, reopened.readDB.QueryRowContext(f.ctx, `SELECT value FROM schema_meta WHERE key='search_index_revision'`).Scan(&version))
	if version != searchIndexVersion {
		t.Fatalf("version after reindex = %q", version)
	}
	page = checkHistorySearchResult(t, reopened, f.scope, q)
	if len(page.Items) != 1 || page.Items[0].ID != message.ID {
		t.Fatalf("reopened results %+v", page)
	}
}

func TestSearchIndexLiteralsRollbackAndReadYourWrites(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	cases := []struct{ body, query string }{
		{"prefix\x00after phrase闩锁", "after phrase"},
		{"prefix\x00after phrase闩锁", "闩锁"},
		{"zero\x00byte", "zero\x00"},
		{"柑🌟🌕🚀·bar", "🌟🌕🚀"},
		{"A\xff GARBLED TEXT", "garbled text"},
		{"a\xffc", "a\xffc"},
		{"a literal \"FINDER\" after", "\"finder\""},
		{"ÉCOLE unicode case", "ÉCOLE"},
		{"école differs", "ÉCOLE"},
		{"case-substring %_* punctuation", "%_*"},
		{"prefix" + strings.Repeat("页", 683) + "超长末尾", strings.Repeat("页", 682)},
	}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for i, tc := range cases {
			m := f.message(domain.ID("literal-" + string(rune('a'+i))))
			m.Content = tc.body
			_, err := tx.InsertMessage(m)
			requireOK(t, err)
		}
		page, err := tx.History(f.scope, domain.HistoryQuery{Text: "闩锁"})
		requireOK(t, err)
		if len(page.Items) != 2 {
			t.Fatalf("same-transaction text read = %+v", page)
		}
		return nil
	}))
	for _, tc := range cases {
		checkHistorySearchResult(t, f.db, f.scope, domain.HistoryQuery{Text: tc.query})
	}
	cancel := errors.New("rollback the staged edit")
	err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		m := f.message("rollback-insert")
		m.Content = "这份资料不能可见 寒铠"
		if _, err := tx.InsertMessage(m); err != nil {
			return err
		}
		page, err := tx.History(f.scope, domain.HistoryQuery{Text: "寒铠"})
		requireOK(t, err)
		if len(page.Items) != 1 || page.Items[0].ID != m.ID {
			t.Fatalf("staged results = %+v", page)
		}
		return cancel
	})
	if !errors.Is(err, cancel) {
		t.Fatalf("rollback returned %v", err)
	}
	for _, text := range []string{"不能可见", "寒铠"} {
		if page := checkHistorySearchResult(t, f.db, f.scope, domain.HistoryQuery{Text: text}); len(page.Items) != 0 {
			t.Fatalf("rollback exposed query %q = %+v", text, page)
		}
	}
}

func TestSkillSearchScopedLiteralAndPinnedSnapshot(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	globalSkill := domain.SkillSnapshot{ID: "global-remedy", Name: "围栏使用", Description: "局部锦囊",
		Source: domain.UserSkill, SourceURI: "user/draft", ContentSHA256: strings.Repeat("a", 64), CreatedAt: f.at}
	channelSkill := domain.SkillSnapshot{ID: "channel-remedy", Name: "执行密盒", Description: "说明中有围栏与短词锦囊",
		ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, Source: domain.UserSkill, SourceURI: "user/channel",
		ContentSHA256: strings.Repeat("b", 64), CreatedAt: f.at}
	siblingSkill := domain.SkillSnapshot{ID: "other-remedy", Name: "仅在其他项目", Description: "只在此处的锦囊",
		ProjectID: "other", ChannelID: "oc", Source: domain.UserSkill, SourceURI: "user/other",
		ContentSHA256: strings.Repeat("c", 64), CreatedAt: f.at}
	fieldsSkill := domain.SkillSnapshot{ID: "boundaries", Name: "断锦", Description: "囊不能和标题相连",
		Source: domain.UserSkill, SourceURI: "user/fields", ContentSHA256: strings.Repeat("d", 64), CreatedAt: f.at}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, skill := range []domain.SkillSnapshot{globalSkill, channelSkill, siblingSkill, fieldsSkill} {
			requireOK(t, tx.InsertSkill(skill))
		}
		page, err := tx.Skills(f.scope, "锦囊", domain.PageQuery{})
		requireOK(t, err)
		if got := foundSkillIDs(page); !slices.Equal(got, []domain.ID{"channel-remedy", "global-remedy"}) {
			t.Fatalf("same-transaction skill results %v", got)
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for _, tc := range []struct {
			scope domain.Scope
			text  string
			want  []domain.ID
		}{
			{f.scope, "局部锦囊", []domain.ID{"global-remedy"}},
			{f.scope, "说明中有围栏", []domain.ID{"channel-remedy"}},
			{f.scope, `列出"所有"`, nil},
			{f.scope, "锦囊", []domain.ID{"channel-remedy", "global-remedy"}},
			{f.scope, "錦", nil},
			{domain.Scope{ProjectID: "p", ChannelID: "c2"}, "锦囊", []domain.ID{"global-remedy"}},
			{domain.Scope{ProjectID: "other", ChannelID: "oc"}, "锦囊", []domain.ID{"global-remedy", "other-remedy"}},
		} {
			page, err := r.Skills(tc.scope, tc.text, domain.PageQuery{})
			requireOK(t, err)
			if got := foundSkillIDs(page); !slices.Equal(got, tc.want) {
				t.Fatalf("skill scope %+v query %q = %v, want %v", tc.scope, tc.text, got, tc.want)
			}
		}
		skill, err := r.Skill(f.scope, globalSkill.ID)
		requireOK(t, err)
		if skill.Description != globalSkill.Description || skill.ContentSHA256 != globalSkill.ContentSHA256 {
			t.Fatalf("indexed source changed = %+v", skill)
		}
		return nil
	}))
}

func foundSkillIDs(page domain.Page[domain.SkillSnapshot]) []domain.ID {
	ids := make([]domain.ID, 0, len(page.Items))
	for _, s := range page.Items {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	return ids
}
