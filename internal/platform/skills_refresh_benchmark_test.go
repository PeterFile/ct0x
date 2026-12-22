package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/skills"
	"agentworkspace/internal/store"
)

func BenchmarkSkillCatalogRefresh(b *testing.B) {
	for _, count := range []int{24, 144} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			ctx := context.Background()
			dir := b.TempDir()
			db, err := store.Open(filepath.Join(dir, "workspace.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = db.Close() })
			registry, err := provider.NewProductionRegistry(nil, filepath.Join(dir, "providers"), "")
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = registry.Close() })
			service, err := New(Config{DataDir: dir}, db, registry)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = service.Close() })
			root := skills.Root{ID: "user", Path: filepath.Join(dir, "skills"), Source: domain.UserSkill}
			resource := []byte(strings.Repeat("a", 1024))
			for index := range count {
				name := fmt.Sprintf("skill-%04d", index)
				path := filepath.Join(root.Path, name)
				if err := os.MkdirAll(path, 0700); err != nil {
					b.Fatal(err)
				}
				body := "---\nname: " + name + "\ndescription: 搜索技能\n---\n\n" + strings.Repeat("读", 64)
				if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte(body), 0600); err != nil {
					b.Fatal(err)
				}
				for part := range 4 {
					if err := os.WriteFile(filepath.Join(path, fmt.Sprintf("p-%d.txt", part)), resource, 0600); err != nil {
						b.Fatal(err)
					}
				}
			}
			info, err := os.Stat(root.Path)
			if err != nil {
				b.Fatal(err)
			}
			state := make(skillScanState)
			if err := service.scanSkillRoot(ctx, state, root, info, nil); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := service.scanSkillRoot(ctx, state, root, info, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
