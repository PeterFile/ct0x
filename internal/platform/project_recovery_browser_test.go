package platform_test

import (
	"os"
	"testing"
)

func TestProjectRecoveryBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_PROJECT_RECOVERY_E2E") != "1" {
		t.Skip("设置 AW_RUN_PROJECT_RECOVERY_E2E=1 验证创建项目时断线和回执丢失")
	}
	f := newFixture(t)
	runChatBrowser(t, f.s, os.Getenv("AW_PROJECT_RECOVERY_EVIDENCE"), "project-recovery")
	db, err := f.openFixtureWriter()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, name := range []string{"发出前中断", "回执丢失"} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM projects WHERE name=?", name).Scan(&count); err != nil || count != 1 {
			t.Fatalf("项目 %s 应只创建一次，得到 %d，错误 %v", name, count, err)
		}
	}
}
