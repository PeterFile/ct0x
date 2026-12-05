package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestThreeTableSearchBenchmark(t *testing.T) {
	if os.Getenv("AW_RUN_SEARCH_BENCHMARK") != "1" {
		t.Skip("set AW_RUN_SEARCH_BENCHMARK=1 to run the 10k and 50k SQLite corpora")
	}
	for _, size := range []int{10_000, 50_000} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "search-benchmark.sqlite")
			seedHistorySearch(t, path, size)
			seedSkillAndExperienceSearch(t, path)
			db, err := OpenWithOptions(path, OpenOptions{SyncMode: SyncFull})
			requireOK(t, err)
			t.Cleanup(func() { requireOK(t, db.Close()) })
			for _, table := range []string{"messages", "skill_snapshots", "project_experiences"} {
				var count int
				requireOK(t, db.readDB.QueryRow("SELECT count(*) FROM "+table).Scan(&count))
				if count != size {
					t.Fatalf("%s contains %d rows, want %d", table, count, size)
				}
			}
			s := historySearchBenchmarkScope
			q := domain.PageQuery{Limit: 50}
			for _, text := range []string{"xq", "闩锁", "RE"} {
				search := domain.HistoryQuery{Text: text, PageQuery: q}
				compareSearchPages(t, db, "messages", text,
					func(r repository) (domain.Page[domain.Message], error) { return historySearchLiteral(r, s, search) },
					func(r repository) (domain.Page[domain.Message], error) { return r.History(s, search) })
			}
			for _, text := range []string{"QZ", "测z", "e"} {
				compareSearchPages(t, db, "skill_snapshots", text,
					func(r repository) (domain.Page[domain.SkillSnapshot], error) {
						return skillSearchLegacyShort(r, s, text, q)
					},
					func(r repository) (domain.Page[domain.SkillSnapshot], error) { return r.Skills(s, text, q) })
			}
			for _, text := range []string{"QZ", "测z", "跨域交接", "qz rc7", "e"} {
				compareSearchPages(t, db, "project_experiences", text,
					func(r repository) (domain.Page[domain.ProjectExperience], error) {
						return experienceSearchLiteral(r, s, text, q)
					},
					func(r repository) (domain.Page[domain.ProjectExperience], error) { return r.Experiences(s, text, q) })
			}
		})
	}
}

func seedSkillAndExperienceSearch(t *testing.T, path string) {
	t.Helper()
	writer, reader, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, reader.Close()); requireOK(t, writer.Close()) })
	_, err = writer.Exec(`BEGIN;
		INSERT INTO skill_snapshots(id,project_id,channel_id,name,source_kind,source_uri,content_sha256,metadata_json,created_at)
		SELECT 'skill-'||m.sequence, CASE WHEN m.sequence % 29<>0 THEN m.project_id END,
			CASE WHEN m.sequence % 29<>0 THEN m.channel_id END,
			CASE WHEN m.sequence % 13=0 THEN '共享协作' ELSE '协作技能-'||m.sequence END,
			'user','fixture/skill-'||m.sequence,printf('%064x',m.sequence),
			json_object('description','操作提示 Search release notes and verification'
				||CASE WHEN m.sequence % 73=0 THEN ' 测Z QZ 跨域交接' ELSE ' 常见部署流程' END),m.created_at
		FROM messages m;
		INSERT INTO project_experiences(id,workspace_id,project_id,channel_id,thread_id,problem,decision,component,
			applicable_version,conditions,original_message_id,confirmed_at,selected_at)
		SELECT 'experience-'||m.sequence,p.workspace_id,m.project_id,m.channel_id,m.thread_id,
			'当前验证上下文 Validate current release notes'
				||CASE WHEN m.sequence % 73=0 THEN ' 测Z QZ 跨域交接' ELSE ' 常见部署流程' END,
			'核验计划 Check the review evidence','release',
			CASE WHEN m.sequence % 2=0 THEN 'v2-rc7' ELSE 'v3-rc9' END,
			'核对历史 Check the acknowledgement',m.id,m.created_at,m.created_at
		FROM messages m JOIN projects p ON p.id=m.project_id;
		COMMIT;`)
	requireOK(t, err)
}

const legacyConflicts = `WITH conflicts AS (
	SELECT name FROM (SELECT DISTINCT name,source_kind,source_uri FROM skill_snapshots s
		INDEXED BY idx_skill_snapshots_name_scope_source WHERE ` + skillScope + `
		AND ` + skillSourcePresent + `)
	GROUP BY name HAVING count(*)>1
)`

func skillSearchLegacyShort(r repository, s domain.Scope, text string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	query := legacyConflicts + ` SELECT ` + skillColumns + `,c.name IS NOT NULL
		FROM skill_snapshots s INDEXED BY idx_skill_snapshots_name_scope_source LEFT JOIN conflicts c ON c.name=s.name WHERE ` + skillScope + `
		AND (instr(lower(s.name),lower(?))>0 OR instr(lower(COALESCE(json_extract(s.metadata_json,'$.description'),'')),lower(?))>0)`
	return readPage(r, scanSkill, q, func(s domain.SkillSnapshot) []string { return []string{s.Name, string(s.ID)} },
		query, "s.name, s.id", s.ProjectID, s.ChannelID, s.ProjectID, s.ChannelID, text, text)
}

func experienceSearchLiteral(r repository, s domain.Scope, text string, q domain.PageQuery) (domain.Page[domain.ProjectExperience], error) {
	query := `SELECT ` + experienceColumns + ` FROM project_experiences e INDEXED BY idx_project_experiences_scope
		WHERE e.project_id=?` + experienceVisible + ` AND e.channel_id=? AND NOT EXISTS(SELECT 1 FROM json_each(?) term
		WHERE instr(lower(e.component),lower(term.value))=0
		AND instr(lower(e.problem),lower(term.value))=0
		AND instr(lower(e.decision),lower(term.value))=0
		AND instr(lower(e.applicable_version),lower(term.value))=0
		AND instr(lower(e.conditions),lower(term.value))=0
		AND instr(lower(e.replacement_version),lower(term.value))=0
		AND NOT EXISTS(SELECT 1 FROM threads t WHERE t.id=e.thread_id AND instr(lower(t.issue_id),lower(term.value))>0))`
	return readPage(r, scanExperience, q, func(x domain.ProjectExperience) []string { return timeKey(x.ConfirmedAt, x.ID) },
		query, "e.confirmed_at, e.id", s.ProjectID, s.ChannelID, jsonArray(strings.Fields(text)))
}

func compareSearchPages[T any](t *testing.T, db *Store, table, text string,
	literal, indexed func(repository) (domain.Page[T], error),
) {
	t.Helper()
	search := func(query func(repository) (domain.Page[T], error)) (page domain.Page[T], err error) {
		err = db.View(context.Background(), func(r domain.Reader) error {
			page, err = query(r.(repository))
			return err
		})
		return page, err
	}
	want, err := search(literal)
	requireOK(t, err)
	if len(want.Items) == 0 {
		t.Fatalf("%s query %q has no positive control", table, text)
	}
	var timings [2][]time.Duration
	for run := range 5 {
		for offset := range 2 {
			path := (run + offset) % 2
			query, name := literal, "literal"
			if path == 1 {
				query, name = indexed, "FTS"
			}
			const reads = 8
			start := time.Now()
			pages := make([]domain.Page[T], 0, reads)
			for range reads {
				page, err := search(query)
				requireOK(t, err)
				pages = append(pages, page)
			}
			elapsed := time.Since(start) / reads
			for _, page := range pages {
				if !reflect.DeepEqual(page, want) {
					t.Fatalf("%s %s query %q returned a different page: got %d rows, want %d", table, name, text, len(page.Items), len(want.Items))
				}
			}
			timings[path] = append(timings[path], elapsed)
			t.Logf("%s %q %s run %d = %v/read, rows %d, errors 0", table, text, name, run+1, elapsed, len(want.Items))
		}
	}
	for i, name := range []string{"literal", "FTS"} {
		samples := timings[i]
		slices.Sort(samples)
		t.Logf("%s %q %s median %v/read [%v..%v]", table, text, name, samples[2], samples[0], samples[4])
	}
}
