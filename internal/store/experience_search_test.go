package store

import (
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestExperienceSearchScopesAndRefresh(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	project := domain.Scope{ProjectID: f.scope.ProjectID}
	channel := domain.Scope{ProjectID: project.ProjectID, ChannelID: f.scope.ChannelID}
	sameChannel := channel
	sibling := domain.Scope{ProjectID: project.ProjectID, ChannelID: "c2"}
	other := domain.Scope{ProjectID: "other", ChannelID: "oc"}
	assert := func(r domain.Reader, scope domain.Scope, text string, want ...domain.ID) {
		t.Helper()
		page, err := r.Experiences(scope, text, domain.PageQuery{})
		requireOK(t, err)
		ids := make([]domain.ID, 0, len(page.Items))
		for _, x := range page.Items {
			ids = append(ids, x.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("scope %+v search %q results %v, want %v", scope, text, ids, want)
		}
	}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {

		for i, scope := range []domain.Scope{f.scope, sameChannel, sibling, other} {
			id := []domain.ID{"entry", "sibling", "other-channel", "other-project"}[i]
			m := f.message("origin-" + id)
			m.Scope = scope
			_, err := tx.InsertMessage(m)
			requireOK(t, err)
			at := f.at.Add(time.Duration(i) * time.Second)
			x := domain.ProjectExperience{ID: "record-" + id, ProjectID: scope.ProjectID, ConfirmedAt: at, SelectedAt: at,
				ExperienceInput: domain.ExperienceInput{ChannelID: scope.ChannelID,
					Problem: "核对测Z NUL\x00boxed", Decision: "修正导出", Component: "report", ApplicableVersion: "V2-RC7",
					Conditions: "📦 build", OriginalMessageID: m.ID}}
			if i == 1 {
				x.Conditions = "ticket-zqx9"
			}
			requireOK(t, tx.SaveExperience(x))
		}
		assert(tx, f.scope, "测z rc7 修正 📦", "record-entry")
		assert(tx, f.scope, "NUL\x00boxed", "record-sibling", "record-entry")
		assert(tx, channel, "ticket-zqx9", "record-sibling")
		assert(tx, sibling, "ticket-zqx9")
		assert(tx, project, "RC7", "record-other-channel", "record-sibling", "record-entry")

		page, err := tx.Experiences(channel, "e", domain.PageQuery{Limit: 1})
		requireOK(t, err)
		if len(page.Items) != 1 || page.Items[0].ID != "record-sibling" || page.NextCursor == "" {
			t.Fatalf("first page %+v", page)
		}
		page, err = tx.Experiences(channel, "e", domain.PageQuery{Limit: 1, Before: page.NextCursor})
		requireOK(t, err)
		if len(page.Items) != 1 || page.Items[0].ID != "record-entry" || page.NextCursor != "" {
			t.Fatalf("second page %+v", page)
		}

		x, err := tx.Experience(project.ProjectID, "record-entry")
		requireOK(t, err)
		retired := f.at.Add(3 * time.Second)
		x.RetiredAt = &retired
		x.Retirement = &domain.RetireExperienceInput{RetirementMessageID: x.OriginalMessageID, ReplacementVersion: "V8-Omega"}
		requireOK(t, tx.SaveExperience(x))
		assert(tx, f.scope, "8-oMEGA", "record-entry")
		return nil
	}))

	var path string
	requireOK(t, f.db.writeDB.QueryRowContext(f.ctx, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path))
	requireOK(t, f.db.Close())
	writer, reader, err := openWALPools(path, SyncFull)
	requireOK(t, err)
	_, err = writer.ExecContext(f.ctx, `UPDATE project_experiences SET conditions='ticket-offline' WHERE id='record-sibling';
		DELETE FROM project_experiences WHERE id='record-entry';`)
	requireOK(t, err)
	requireOK(t, reader.Close())
	requireOK(t, writer.Close())
	reopened, err := Open(path)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, reopened.Close()) })
	requireOK(t, reopened.View(f.ctx, func(r domain.Reader) error {
		assert(r, f.scope, "8-omega")
		assert(r, channel, "ticket-zqx9")
		assert(r, channel, "ticket-offline", "record-sibling")
		return nil
	}))
}

func TestSkillAndExperienceSearchPlans(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	skills := func(s domain.Scope, text string, ordered bool) (string, []any) {
		return skillsStatement(s, text, ordered)
	}
	experiences := func(s domain.Scope, text string, ordered bool) (string, []any) {
		return experiencesStatement(s, strings.Fields(text), ordered)
	}
	for _, tc := range []struct {
		makeQuery func(domain.Scope, string, bool) (string, []any)
		text      string
		table     string
		lookup    string
		order     string
		ordered   bool
	}{
		{skills, "特效", "search_skill_short", "SEARCH s", "s.name DESC,s.id DESC", false},
		{skills, "mX", "search_skill_short", "SEARCH s", "s.name DESC,s.id DESC", false},
		{skills, "字段验证", "search_skill_trigram", "SEARCH s", "s.name DESC,s.id DESC", false},
		{skills, "e", "search_skill_short", "USING INDEX search_skill_page", "s.name DESC,s.id DESC", true},
		{experiences, "特效", "search_experience_short", "SEARCH e", "e.confirmed_at DESC,e.id DESC", false},
		{experiences, "mX", "search_experience_short", "SEARCH e", "e.confirmed_at DESC,e.id DESC", false},
		{experiences, "字段验证", "search_experience_trigram", "SEARCH e", "e.confirmed_at DESC,e.id DESC", false},
		{experiences, "e", "search_experience_short", "USING INDEX search_experience_page_scope", "e.confirmed_at DESC,e.id DESC", true},
	} {
		query, args := tc.makeQuery(f.scope, tc.text, tc.ordered)
		plan := explainHistorySearch(t, f.db, query+" ORDER BY "+tc.order+" LIMIT 51", args)
		t.Logf("%s %q plan = %s", tc.table, tc.text, plan)
		if !strings.Contains(query, tc.table) || !strings.Contains(plan, "VIRTUAL TABLE INDEX") || !strings.Contains(plan, tc.lookup) {
			t.Fatalf("expected indexed candidate lookup for %s %q, got %s", tc.table, tc.text, plan)
		}
	}
}
