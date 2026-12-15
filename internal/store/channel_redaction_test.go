package store

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChannelHistoryRedactionBeforeIndex(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	bodies := []string{
		"结论 Bearer fixturesecret",
		"结论 Authorization: Basic fixturesecret",
		"结论 access_token=fixturesecret",
		"结论 密码：fixturesecret",
		"结论 https://example.invalid/link?signature=fixturesecret",
		"结论 https://user:fixturesecret@example.invalid/path",
		"结论 sk-fixturesecret123456789",
		"结论 -----BEGIN PRIVATE KEY-----\nfixturesecret\n-----END PRIVATE KEY-----",
		"结论 " + `{"api_key": "fixturesecret"}`,
	}
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for i, b := range bodies {
			m := f.message(domain.ID(string(rune('a' + i))))
			m.Content = b
			if _, err := tx.InsertMessage(m); err != nil {
				return err
			}
		}
		return nil
	}))
	requireOK(t, f.db.View(f.ctx, func(r domain.Reader) error {
		hits, err := r.History(f.scope, domain.HistoryQuery{Text: "fixturesecret"})
		requireOK(t, err)
		if len(hits.Items) != 0 {
			t.Fatalf("%d credentials indexed", len(hits.Items))
		}
		public, err := r.ChannelHistory(f.scope, domain.ToolReadHistoryInput{Query: "结论"})
		requireOK(t, err)
		if len(public.Items) != len(bodies) {
			t.Fatal("missing non-sensitive search results")
		}
		for _, row := range public.Items {
			if !row.Redacted || strings.Contains(row.Content, "fixturesecret") {
				t.Fatalf("credential leaked from %s", row.ID)
			}
			original, err := r.Message(f.scope, row.ID)
			requireOK(t, err)
			if !strings.Contains(original.Content, "fixturesecret") {
				t.Fatal("user source rewritten")
			}
		}
		return nil
	}))
}
