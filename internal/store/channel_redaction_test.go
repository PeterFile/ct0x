package store

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelHistoryRedactionBeforeIndex(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	bodies := map[domain.ID]string{
		"token":         "Authorization: Token fixturesecret",
		"cookies":       "Cookie: theme=light; SID=fixturesecret",
		"quoted-cookie": `cookie: theme=; mode = dark; SID = "a fixturesecret"; lang=zh`,
		"bearer":        "Bearer fixturesecret",
		"basic":         "Authorization: Basic fixturesecret",
		"access-token":  "access_token=fixturesecret",
		"password":      "密码：fixturesecret",
		"signed-link":   "https://example.invalid/link?signature=fixturesecret",
		"url-userinfo":  "https://user:fixturesecret@example.invalid/path",
		"key":           "sk-fixturesecret123456789",
		"private-key":   "-----BEGIN PRIVATE KEY-----\nfixturesecret\n-----END PRIVATE KEY-----",
		"json":          `{"api_key": "fixturesecret"}`,
	}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for id, b := range bodies {
			m := f.message(id)
			m.Content = "结论 " + b + " 继续核对"
			if _, err := tx.InsertMessage(m); err != nil {
				return err
			}
		}
		return nil
	}))
	check := func(r domain.Reader) error {
		for _, term := range []string{"fixturesecret", "xt"} {
			hits, err := r.History(f.scope, domain.HistoryQuery{Text: term})
			requireOK(t, err)
			for _, hit := range hits.Items {
				t.Errorf("%d-character credential query matched %s", len(term), hit.ID)
			}
		}
		public, err := r.ChannelHistory(f.scope, domain.ToolReadHistoryInput{Query: "结论 继续核对", ToolPage: domain.ToolPage{Limit: len(bodies)}})
		requireOK(t, err)
		if len(public.Items) != len(bodies) {
			t.Fatal("missing non-sensitive search results")
		}
		for _, row := range public.Items {
			if !row.Redacted || strings.Contains(row.Content, "fixturesecret") {
				t.Errorf("credential leaked from %s", row.ID)
			}
			byID, err := r.ChannelHistory(f.scope, domain.ToolReadHistoryInput{SourceID: row.SourceID})
			requireOK(t, err)
			if len(byID.Items) != 1 || !byID.Items[0].Redacted || byID.Items[0].Content != row.Content {
				t.Errorf("inconsistent redaction on direct read of %s", row.ID)
			}
			original, err := r.Message(f.scope, row.ID)
			requireOK(t, err)
			if original.Content != "结论 "+bodies[row.ID]+" 继续核对" {
				t.Fatalf("user source rewritten for %s", row.ID)
			}
		}
		return nil
	}
	requireOK(t, f.db.View(f.ctx, check))
	var path string
	requireOK(t, f.db.readDB.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path))
	requireOK(t, f.db.Close())
	db, err := Open(path)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, db.Close()) })
	requireOK(t, db.View(f.ctx, check))
}
