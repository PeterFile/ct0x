package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTeamWorkspaceNodeBinding(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"节点更换", `UPDATE execution_nodes SET id='different' WHERE is_default=1`},
		{"主机标识缺失", `DELETE FROM schema_meta WHERE key='team_host_id'`},
		{"主机标识为空", `UPDATE schema_meta SET value='' WHERE key='team_host_id'`},
		{"个人库标识", `PRAGMA application_id=0x41574354`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "workspace.db")
			db, err := OpenWithOptions(file, OpenOptions{TeamWorkspace: true})
			requireOK(t, err)
			requireOK(t, db.View(t.Context(), func(r domain.Reader) error {
				w, err := r.Workspace()
				requireOK(t, err)
				node, err := r.DefaultExecutionNode()
				requireOK(t, err)
				if w.TeamHostID == "" || w.TeamHostID != node {
					t.Fatal("未绑定主机的默认执行节点")
				}
				return nil
			}))
			_, err = db.writeDB.Exec(tc.change)
			requireOK(t, err)
			requireOK(t, db.Close())
			for _, team := range []bool{true, false} {
				opened, err := OpenWithOptions(file, OpenOptions{TeamWorkspace: team})
				if opened != nil {
					opened.Close()
				}
				if !errors.Is(err, domain.Invalid) {
					t.Fatalf("身份不一致时仍能启动，团队选项 %t，错误 %v", team, err)
				}
			}
		})
	}
}

func initializeFreshTargetDB(absPath string, syncMode SQLiteSyncMode) error {
	return initializeWorkspaceDB(absPath, syncMode, false)
}

func inspectTargetSchema(db schemaQueries) error {
	return inspectWorkspaceSchema(db, "")
}

func TestTeamWorkspaceDirectoryBinding(t *testing.T) {
	for _, scenario := range []string{"缺少数据库", "替换数据库", "缺少主机标识", "标识文件被替换为符号链接"} {
		t.Run(scenario, func(t *testing.T) {
			open := func() string {
				t.Helper()
				file := filepath.Join(t.TempDir(), "workspace.db")
				db, err := OpenWithOptions(file, OpenOptions{TeamWorkspace: true})
				requireOK(t, err)
				requireOK(t, db.Close())
				return file
			}
			file := open()
			switch scenario {
			case "缺少数据库":
				requireOK(t, os.Rename(file, file+".backup"))
			case "替换数据库":
				requireOK(t, os.Rename(file, file+".backup"))
				requireOK(t, os.Rename(open(), file))
			case "缺少主机标识":
				requireOK(t, os.Rename(file+teamMarker, file+".backup"))
			case "标识文件被替换为符号链接":
				requireOK(t, os.Rename(file+teamMarker, file+".backup"))
				requireOK(t, os.Symlink(file+".backup", file+teamMarker))
			}
			for _, team := range []bool{true, false} {
				if db, err := OpenWithOptions(file, OpenOptions{TeamWorkspace: team}); !errors.Is(err, domain.Invalid) {
					if db != nil {
						db.Close()
					}
					t.Fatalf("目录与数据库不匹配时未拒绝启动，团队选项 %t，错误 %v", team, err)
				}
			}
		})
	}
}
