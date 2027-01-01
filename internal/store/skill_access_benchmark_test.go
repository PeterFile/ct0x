package store

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func BenchmarkWorkspaceSkillSearch(b *testing.B) {
	db, err := Open(filepath.Join(b.TempDir(), "skills.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if err := db.Update(b.Context(), func(tx domain.Transaction) error {
		for i := range 200 {
			name := fmt.Sprintf("check-%03d", i)
			if err := tx.InsertSkill(domain.SkillSnapshot{
				ID: domain.ID(name), Name: name, Source: domain.UserSkill, SourceURI: "user///" + name,
				Description: "草稿核对", ContentSHA256: fmt.Sprintf("%064x", i), CreatedAt: time.Now(),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		err := db.View(b.Context(), func(r domain.Reader) error {
			page, err := r.AvailableSkills(domain.Scope{}, "核对", domain.PageQuery{Limit: 50})
			if err == nil && (len(page.Items) != 50 || page.Items[49].Name != "check-150") {
				b.Fatal("技能读取顺序或数量不符")
			}
			return err
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}
