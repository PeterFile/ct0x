package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSearchIndexRefreshesStoredMessageAndSkillChanges(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "history.sqlite")
	seedHistorySearch(t, path, 1_500)
	db, err := Open(path)
	requireOK(t, err)
	checkHistorySearchResult(t, db, historySearchBenchmarkScope, domain.HistoryQuery{Text: "迁移闩锁"})
	requireOK(t, db.Close())

	writeDB, readDB, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = writeDB.ExecContext(ctx, `INSERT INTO messages(sequence,id,project_id,channel_id,sender_id,source_kind,content,created_at)
		SELECT MAX(sequence)+1,'offline-insert',?, ?, 'local-user','local_user_chat','外部新增锦囊',MAX(created_at)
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
		{"ÉCOLE unicode case", "ÉC"},
		{"qZ非纯汉字 🪲", "QZ"},
		{"检索测Z的方法", "测z"},
		{"\"Emoji\" 🪲", "🪲"},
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
	globalSkill := domain.SkillSnapshot{ID: "global-remedy", Name: "围栏使用", Description: "局部锦囊 测Z 🪲",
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
			{f.scope, "测z", []domain.ID{"global-remedy"}},
			{f.scope, "🪲", []domain.ID{"global-remedy"}},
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

func TestHistoryFuzzySearch(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	entries := []struct {
		id   domain.ID
		body string
	}{
		{"csv", "导入 CSV[1] 成功"},
		{"engineer", "王五创建了临时成员「数据工程师」"},
		{"pipeline", "擅长数据采集，构建数据管道"},
		{"agent", "ready agent runner"},
		{"noise", "alpha beta gamma delta epsilon eta north tail"},
		{"secret-bearer", "Authorization: Bearer supersecret999"},
		{"secret-token", "token=supersecret999"},
		{"accent", "école differs"},
	}
	for i := 1; i <= 5; i++ {
		entries = append(entries, struct {
			id   domain.ID
			body string
		}{domain.ID("page-" + strconv.Itoa(i)), "执行锚点快速巡检任务 " + strconv.Itoa(i)})
		if i < 5 {
			for j := 0; j < 30; j++ {
				entries = append(entries, struct {
					id   domain.ID
					body string
				}{domain.ID("decoy-" + strconv.Itoa(i) + "-" + strconv.Itoa(j)), "锚一二三四五六七八点九十巡甲乙检"})
			}
		}
	}
	seqs := make(map[domain.ID]int64, len(entries))
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, entry := range entries {
			m := f.message(entry.id)
			m.Content = entry.body
			saved, err := tx.InsertMessage(m)
			requireOK(t, err)
			seqs[entry.id] = saved.Sequence
		}
		return nil
	}))
	messageIDs := func(items []domain.Message) []domain.ID {
		ids := make([]domain.ID, 0, len(items))
		for _, item := range items {
			ids = append(ids, item.ID)
		}
		return ids
	}
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		for _, tc := range []struct {
			text  string
			fuzzy bool
			want  []domain.ID
		}{
			{"csv[1]", true, []domain.ID{"csv"}},
			{"数据", true, []domain.ID{"pipeline", "engineer"}},
			{"管道 数据", true, []domain.ID{"pipeline"}},
			{"创建成员", true, []domain.ID{"engineer"}},
			{"数据师", true, []domain.ID{"engineer"}},
			{"agnt", true, []domain.ID{"agent"}},
			{"agent", true, []domain.ID{"agent"}},
			{"supersecret", true, []domain.ID{}},
			{"srct", true, []domain.ID{}},
			{"ÉCOLE", true, []domain.ID{"accent"}},
			{"É", true, []domain.ID{"accent"}},
			{"创建成员", false, []domain.ID{}},
			{"管道 数据", false, []domain.ID{}},
		} {
			page, err := r.History(f.scope, domain.HistoryQuery{Text: tc.text, Fuzzy: tc.fuzzy})
			requireOK(t, err)
			if got := messageIDs(page.Items); !slices.Equal(got, tc.want) {
				t.Fatalf("history text=%q fuzzy=%v = %v, want %v", tc.text, tc.fuzzy, got, tc.want)
			}
		}
		if _, err := r.History(f.scope, domain.HistoryQuery{Text: "agent", Fuzzy: true, PageQuery: domain.PageQuery{Before: "bad"}}); !errors.Is(err, domain.Invalid) {
			t.Fatalf("invalid before err = %v, want %v", err, domain.Invalid)
		}
		blank, err := r.History(f.scope, domain.HistoryQuery{Text: "   \t ", Fuzzy: true, PageQuery: domain.PageQuery{Limit: 3}})
		requireOK(t, err)
		plain, err := r.History(f.scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 3}})
		requireOK(t, err)
		if !slices.Equal(messageIDs(blank.Items), messageIDs(plain.Items)) {
			t.Fatalf("blank fuzzy = %v, want %v", messageIDs(blank.Items), messageIDs(plain.Items))
		}
		var collected []domain.ID
		var cursor string
		for pageNum := 0; pageNum < 10; pageNum++ {
			page, err := r.History(f.scope, domain.HistoryQuery{
				Text:      "锚点巡检",
				Fuzzy:     true,
				PageQuery: domain.PageQuery{Before: cursor, Limit: 2},
			})
			requireOK(t, err)
			collected = append(collected, messageIDs(page.Items)...)
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		wantPages := []domain.ID{"page-5", "page-4", "page-3", "page-2", "page-1"}
		if !slices.Equal(collected, wantPages) {
			t.Fatalf("paginated fuzzy = %v, want %v", collected, wantPages)
		}
		forward, err := r.History(f.scope, domain.HistoryQuery{
			Text:          "锚点巡检",
			Fuzzy:         true,
			AfterSequence: seqs["page-1"],
			PageQuery:     domain.PageQuery{Before: strconv.FormatInt(seqs["page-5"], 10), Limit: 10},
		})
		requireOK(t, err)
		wantForward := []domain.ID{"page-2", "page-3", "page-4"}
		if got := messageIDs(forward.Items); !slices.Equal(got, wantForward) {
			t.Fatalf("forward fuzzy = %v, want %v", got, wantForward)
		}
		return nil
	}))
}
