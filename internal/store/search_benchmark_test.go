package store

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

var historySearchBenchmarkScope = domain.Scope{ProjectID: "search-project-a", ChannelID: "search-channel-a"}

type historySearchCase struct {
	name string
	text string
}

var historySearchBenchmarkCases = []historySearchCase{
	{"rare-chinese", "迁移闩锁"},
	{"rare-english", "zxq-TRACE"},
	{"dense-chinese", "导出测试"},
	{"dense-english", "RETRY"},
	{"other-project", "remote-project-marker"},
	{"other-channel", "remote-channel-marker"},
	{"one-han", "闩"},
	{"two-han", "闩锁"},
	{"no-han-match", "亹闹"},
	{"literal-phrase", `escaped "quoted" identifier`},
}

func BenchmarkHistorySearch(b *testing.B) {
	for _, size := range []int{10_000, 50_000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "history.sqlite")
			seedHistorySearch(b, path, size)
			db, err := OpenWithOptions(path, OpenOptions{SyncMode: SyncFull})
			checkHistorySearch(b, err)
			defer func() { checkHistorySearch(b, db.Close()) }()
			checkHistorySearchCorpus(b, db, size)

			for _, test := range historySearchBenchmarkCases {
				b.Run(test.name, func(b *testing.B) {
					q := domain.HistoryQuery{Text: test.text, PageQuery: domain.PageQuery{Limit: 50}}
					page := checkHistorySearchResult(b, db, historySearchBenchmarkScope, q)
					empty := test.name == "other-project" || test.name == "other-channel" || test.name == "no-han-match"
					if (len(page.Items) == 0) != empty {
						b.Fatalf("unexpected fixture matches for %s: %d", test.name, len(page.Items))
					}
					for _, path := range []struct {
						name   string
						search func(repository, domain.Scope, domain.HistoryQuery) (domain.Page[domain.Message], error)
					}{
						{"fts5", repository.History},
						{"instr", historySearchLiteral},
					} {
						b.Run(path.name, func(b *testing.B) {
							b.ReportAllocs()
							for b.Loop() {
								_, err := queryHistorySearch(db, historySearchBenchmarkScope, q, path.search)
								if err != nil {
									b.Fatal(err)
								}
							}
						})
					}
				})
			}
		})
	}
}

func BenchmarkHistoryIndexBackfill(b *testing.B) {
	for _, size := range []int{10_000, 50_000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			dir := b.TempDir()
			source := filepath.Join(dir, "r6.sqlite")
			destination := filepath.Join(dir, "candidate.sqlite")
			seedHistorySearch(b, source, size)
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				checkHistorySearch(b, copyHistorySearchDatabase(source, destination))
				b.StartTimer()
				db, err := OpenWithOptions(destination, OpenOptions{SyncMode: SyncFull})
				if err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				checkHistorySearchCorpus(b, db, size)
				q := domain.HistoryQuery{Text: "闩锁", PageQuery: domain.PageQuery{Limit: 50}}
				checkHistorySearchResult(b, db, historySearchBenchmarkScope, q)
				checkHistorySearch(b, db.Close())
				checkHistorySearch(b, os.Remove(destination))
				b.StartTimer()
			}
		})
	}
}

func TestHistorySearchPlans(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.sqlite")
	seedHistorySearch(t, path, 1_500)
	db, err := OpenWithOptions(path, OpenOptions{SyncMode: SyncFull})
	checkHistorySearch(t, err)
	t.Cleanup(func() { checkHistorySearch(t, db.Close()) })
	var version string
	checkHistorySearch(t, db.readDB.QueryRow("SELECT sqlite_version()").Scan(&version))
	pragmas, err := db.InspectPragmas(context.Background())
	checkHistorySearch(t, err)
	t.Logf("SQLite %s, WAL pragmas %+v", version, pragmas)

	for _, tc := range []struct{ text, table string }{
		{"迁移闩锁", "search_message_trigram"},
		{"闩锁", "search_message_short"},
		{"RE", "search_message_short"},
	} {
		t.Run(tc.table, func(t *testing.T) {
			q := domain.HistoryQuery{Text: tc.text, PageQuery: domain.PageQuery{Limit: 1}}
			for _, cursor := range []struct {
				name  string
				query domain.HistoryQuery
			}{
				{"latest", q},
				{"forward", domain.HistoryQuery{Text: q.Text, AfterSequence: 100, PageQuery: domain.PageQuery{Limit: 1}}},
				{"bounded", domain.HistoryQuery{Text: q.Text, PageQuery: domain.PageQuery{Before: "1200", Limit: 1}}},
			} {
				query, args, err := historyStatement(historySearchBenchmarkScope, cursor.query)
				checkHistorySearch(t, err)
				plan := explainHistorySearch(t, db, query, args)
				t.Logf("%s plan = %s", cursor.name, plan)
				if !strings.Contains(query, tc.table) || !strings.Contains(plan, "VIRTUAL TABLE INDEX") ||
					(!strings.Contains(plan, "idx_messages_channel_seq") && !strings.Contains(plan, "sqlite_autoindex_messages_1")) ||
					strings.Contains(plan, "USE TEMP B-TREE") {
					t.Fatalf("%s plan does not use bounded FTS and indexed message lookup: %s", cursor.name, plan)
				}
				first := checkHistorySearchResult(t, db, historySearchBenchmarkScope, cursor.query)
				if len(first.Items) != 1 || first.NextCursor == "" {
					t.Fatalf("no next page for %s: %+v", cursor.name, first)
				}
				nextQuery := cursor.query
				if nextQuery.AfterSequence > 0 {
					nextQuery.AfterSequence = first.Items[0].Sequence
				} else {
					nextQuery.Before = first.NextCursor
				}
				next := checkHistorySearchResult(t, db, historySearchBenchmarkScope, nextQuery)
				if len(next.Items) != 1 || next.Items[0].ID == first.Items[0].ID || (tc.text != "RE" && next.NextCursor != "") {
					t.Fatalf("unexpected next page for %s: %+v", cursor.name, next)
				}
			}
		})
	}

	for _, tc := range []historySearchCase{
		{"topic-first-page", "闩锁"},
		{"cross-channel", "remote-channel-marker"},
		{"cross-project", "remote-project-marker"},
		{"phrase", `escaped "quoted" identifier`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := historySearchBenchmarkScope
			if tc.name == "topic-first-page" {
				scope.ThreadID = "search-thread-reclassified"
			}
			q := domain.HistoryQuery{Text: tc.text, PageQuery: domain.PageQuery{Limit: 1}}
			page := checkHistorySearchResult(t, db, scope, q)
			if tc.name == "topic-first-page" && (len(page.Items) != 1 || page.Items[0].ID != "search-message-211" || page.NextCursor != "") {
				t.Fatalf("corrected history = %+v", page)
			}
			if strings.HasPrefix(tc.name, "cross-") && len(page.Items) != 0 {
				t.Fatalf("out-of-scope results: %+v", page)
			}
		})
	}
	for _, q := range []domain.HistoryQuery{
		{Text: "迁移闩锁", MessageID: "search-message-211"},
	} {
		query, args, err := historyStatement(historySearchBenchmarkScope, q)
		checkHistorySearch(t, err)
		plan := explainHistorySearch(t, db, query, args)
		if strings.Contains(plan, "VIRTUAL TABLE INDEX") {
			t.Fatalf("query %+v should use the bounded relational lookup: %s", q, plan)
		}
		checkHistorySearchResult(t, db, historySearchBenchmarkScope, q)
	}
}

func explainHistorySearch(t *testing.T, db *Store, query string, args []any) string {
	t.Helper()
	rows, err := db.readDB.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query, args...)
	checkHistorySearch(t, err)
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		checkHistorySearch(t, rows.Scan(&id, &parent, &unused, &detail))
		details = append(details, detail)
	}
	checkHistorySearch(t, rows.Err())
	return strings.Join(details, "\n")
}

func checkHistorySearchResult(t testing.TB, db *Store, scope domain.Scope, q domain.HistoryQuery) domain.Page[domain.Message] {
	t.Helper()
	got, err := queryHistorySearch(db, scope, q, repository.History)
	checkHistorySearch(t, err)
	want, err := queryHistorySearch(db, scope, q, historySearchLiteral)
	checkHistorySearch(t, err)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("history mismatch for scope %+v query %+v\nFTS: %+v\ninstr: %+v", scope, q, got, want)
	}
	for _, m := range got.Items {
		if m.ProjectID != scope.ProjectID || m.ChannelID != scope.ChannelID ||
			(scope.ThreadID != "" && m.EffectiveThreadID != scope.ThreadID) {
			t.Fatalf("out-of-scope message: %+v", m)
		}
	}
	return got
}

func queryHistorySearch(db *Store, scope domain.Scope, q domain.HistoryQuery,
	search func(repository, domain.Scope, domain.HistoryQuery) (domain.Page[domain.Message], error),
) (page domain.Page[domain.Message], err error) {
	err = db.View(context.Background(), func(r domain.Reader) error {
		page, err = search(r.(repository), scope, q)
		return err
	})
	return page, err
}

func historySearchLiteral(r repository, s domain.Scope, q domain.HistoryQuery) (domain.Page[domain.Message], error) {
	query := messageSelect + ` WHERE m.project_id=? AND m.channel_id=?`
	args := []any{s.ProjectID, s.ChannelID}
	if s.ThreadID != "" {
		query += ` AND (m.thread_id=? OR m.id IN (SELECT target_message_id FROM thread_corrections
			WHERE project_id=? AND channel_id=? AND effective_thread_id=? AND previous_thread_id<>effective_thread_id))
			AND ` + effectiveThread + `=?`
		args = append(args, s.ThreadID, s.ProjectID, s.ChannelID, s.ThreadID, s.ThreadID)
	}
	query, args = optionalFilter(query, "m.id", q.MessageID, args)
	if q.Text != "" {
		query += ` AND instr(lower(m.content), lower(?))>0`
		args = append(args, q.Text)
	}
	if q.Before != "" {
		before, err := strconv.ParseInt(q.Before, 10, 64)
		if err != nil || before <= 0 {
			return domain.Page[domain.Message]{}, domain.Invalid
		}
		query += ` AND m.sequence<?`
		args = append(args, before)
	}
	order := " DESC"
	if q.AfterSequence > 0 {
		query += ` AND m.sequence>?`
		args = append(args, q.AfterSequence)
		order = " ASC"
	}
	n := limit(q.Limit)
	items, err := readList(r, scanMessage, query+` ORDER BY m.sequence`+order+` LIMIT ?`, append(args, n+1)...)
	page := domain.Page[domain.Message]{Items: items}
	if len(items) > n {
		page.Items = items[:n]
		page.NextCursor = strconv.FormatInt(items[n-1].Sequence, 10)
	}
	return page, err
}

func seedHistorySearch(t testing.TB, path string, count int) {
	t.Helper()
	checkHistorySearch(t, initializeFreshTargetDB(path, SyncFull))
	writer, reader, err := openWALPools(path, SyncFull)
	checkHistorySearch(t, err)
	defer func() {
		checkHistorySearch(t, reader.Close())
		checkHistorySearch(t, writer.Close())
	}()
	ctx := context.Background()
	if tableExists(reader, "search_message_trigram") {
		t.Fatal("fixture was already full-text indexed")
	}
	tx, err := writer.BeginTx(ctx, nil)
	checkHistorySearch(t, err)
	defer tx.Rollback()
	at := "2026-01-01T01:00:00.000000000Z"
	channels := []domain.Scope{
		{ProjectID: historySearchBenchmarkScope.ProjectID, ChannelID: historySearchBenchmarkScope.ChannelID, ThreadID: "search-thread-a"},
		{ProjectID: historySearchBenchmarkScope.ProjectID, ChannelID: "search-channel-b", ThreadID: "search-thread-b"},
		{ProjectID: "search-project-b", ChannelID: "search-channel-c", ThreadID: "search-thread-c"},
		{ProjectID: "search-project-b", ChannelID: "search-channel-d", ThreadID: "search-thread-d"},
		{ProjectID: "search-project-b", ChannelID: "search-channel-e", ThreadID: "search-thread-e"},
	}
	for _, id := range []domain.ID{channels[0].ProjectID, channels[2].ProjectID} {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(id,workspace_id,name,created_at,node_id) VALUES(?,?,?,?,(SELECT id FROM execution_nodes WHERE is_default=1))`, id, defaultWorkspaceID, id, at)
		checkHistorySearch(t, err)
	}
	for _, c := range channels {
		_, err := tx.ExecContext(ctx, `INSERT INTO channels(id,project_id,name,created_at) VALUES(?,?,?,?)`, c.ChannelID, c.ProjectID, c.ChannelID, at)
		checkHistorySearch(t, err)
		_, err = tx.ExecContext(ctx, `INSERT INTO threads(id,project_id,channel_id,topic_key,title,created_at) VALUES(?,?,?,'main','主话题',?)`,
			c.ThreadID, c.ProjectID, c.ChannelID, at)
		checkHistorySearch(t, err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO threads(id,project_id,channel_id,topic_key,title,created_at)
		VALUES('search-thread-reclassified',?,?,'reclassified','纠偏话题',?)`, channels[0].ProjectID, channels[0].ChannelID, at)
	checkHistorySearch(t, err)
	insert, err := tx.PrepareContext(ctx, `INSERT INTO messages(sequence,id,project_id,channel_id,thread_id,sender_id,source_kind,
		content,reply_to_message_id,quote_excerpt,quoted_source_kind,created_at) VALUES(?,?,?,?,?,?,'local_user_chat',?,?,?,?,?)`)
	checkHistorySearch(t, err)
	defer insert.Close()
	distribution := [...]int{0, 0, 0, 0, 0, 1, 1, 2, 3, 4}
	for i := 1; i <= count; i++ {
		channel := distribution[i%len(distribution)]
		c := channels[channel]
		var reply any
		var quote, source string
		if i == 211 {
			reply, quote, source = "search-message-201", "验收计划", "local_user_chat"
		}
		_, err := insert.ExecContext(ctx, i, fmt.Sprintf("search-message-%d", i), c.ProjectID, c.ChannelID, c.ThreadID,
			domain.LocalUser, historySearchFixtureText(i, channel), reply, quote, source, at)
		checkHistorySearch(t, err)
	}
	for _, correction := range []struct{ id, target, command, previous, effective string }{
		{"search-correction-1", "search-message-211", "search-message-212", "search-thread-a", "search-thread-reclassified"},
		{"search-correction-2", "search-message-301", "search-message-302", "search-thread-a", "search-thread-reclassified"},
		{"search-correction-3", "search-message-301", "search-message-303", "search-thread-reclassified", "search-thread-a"},
	} {
		_, err := tx.ExecContext(ctx, `INSERT INTO thread_corrections(id,project_id,channel_id,command_message_id,target_message_id,
			original_thread_id,previous_thread_id,effective_thread_id,created_at) VALUES(?,?,?,?,?,'search-thread-a',?,?,?)`,
			correction.id, channels[0].ProjectID, channels[0].ChannelID, correction.command, correction.target,
			correction.previous, correction.effective, at)
		checkHistorySearch(t, err)
	}
	checkHistorySearch(t, tx.Commit())
}

func historySearchFixtureText(i, channel int) string {
	const chinese = "验收计划更新。正在核对消息历史、渠道隔离、运行状态和证据记录。检查变更后同步接力结论。"
	const english = "The provider receipt and workspace patch are ready for a review. Confirm the reference, the affected package, and the verification logs before acceptance."
	var text string
	if i%2 == 0 {
		text = "导出测试已排队。" + chinese
	} else {
		text = "RETRY after the clean build. " + english
	}
	switch {
	case channel == 1:
		text += " remote-channel-marker"
	case channel > 1:
		text += " remote-project-marker"
	}
	if i == 211 || i == 301 || i%997 == 0 {
		text += " 迁移闩锁"
	}
	if i%887 == 0 {
		text += " zxq-TRACE"
	}
	if i%743 == 0 {
		text += ` escaped "quoted" identifier`
	}
	return text + " " + strconv.Itoa(i)
}

func copyHistorySearchDatabase(source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func checkHistorySearchCorpus(t testing.TB, db *Store, want int) {
	t.Helper()
	var count int
	checkHistorySearch(t, db.readDB.QueryRow("SELECT count(*) FROM messages").Scan(&count))
	if count != want {
		t.Fatalf("fixture contains %d messages, want %d", count, want)
	}
}

func checkHistorySearch(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
