package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestExecutionNodeUpgradeRebuildsArchivedSearch(t *testing.T) {
	for _, layout := range []string{"legacy derived index", "current index with pending refresh"} {
		t.Run(layout, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "archived-search.db")
			raw := legacyExecutionNodeFixture(t, path)
			_, err := raw.Exec(`
				INSERT INTO projects(id,workspace_id,name,created_at,archived_at)
				VALUES('archived-project','workspace-default','归档检索','2026-12-04T00:00:00Z','2026-12-05T00:00:00Z');
				INSERT INTO channels(id,project_id,name,created_at,archived_at)
				VALUES('archived-channel','archived-project','归档群','2026-12-04T00:00:00Z','2026-12-06T00:00:00Z');
				INSERT INTO threads(id,project_id,channel_id,topic_key,title,issue_id,created_at)
				VALUES('old-topic','archived-project','archived-channel','main','旧话题','原始编号','2026-12-04T00:00:00Z');
				INSERT INTO messages(sequence,id,project_id,channel_id,thread_id,sender_id,source_kind,content,created_at)
				VALUES(1,'old-message','archived-project','archived-channel','old-topic','user','local_user_chat','归档闩锁消息','2026-12-04T00:00:00Z');
				INSERT INTO skill_snapshots(id,project_id,channel_id,name,source_kind,source_uri,content_sha256,metadata_json,created_at)
				VALUES('old-skill','archived-project','archived-channel','缓存技能','user','fixture/archive-skill',
					printf('%064x',1),'{"description":"归档闩锁技能"}','2026-12-04T00:00:00Z');
				INSERT INTO project_experiences(id,workspace_id,project_id,channel_id,thread_id,problem,decision,component,
					applicable_version,conditions,original_message_id,confirmed_at,selected_at)
				VALUES('old-experience','workspace-default','archived-project','archived-channel','old-topic','归档闩锁经验',
					'核对记录','archive','v1','','old-message','2026-12-04T00:00:00Z','2026-12-04T00:00:00Z');
			`)
			requireOK(t, err)

			scope := domain.Scope{ProjectID: "archived-project", ChannelID: "archived-channel", ThreadID: "old-topic"}
			if layout == "legacy derived index" {
				oldSQL, err := os.ReadFile("testdata/search_index_v1.sql")
				requireOK(t, err)
				_, err = raw.Exec(string(oldSQL))
				requireOK(t, err)
				_, err = raw.Exec("INSERT INTO schema_meta(key,value) VALUES('search_index_revision','1/15.0.0')")
				requireOK(t, err)
			} else {
				requireOK(t, initializeSearchIndex(raw))
				tx, err := raw.BeginTx(ctx, nil)
				requireOK(t, err)
				defer tx.Rollback()
				checkArchivedSearch(t, repository{ctx: ctx, tx: tx}, scope)
				requireOK(t, tx.Rollback())
				_, err = raw.Exec("UPDATE threads SET issue_id='迁后核对编号' WHERE id='old-topic'")
				requireOK(t, err)
			}

			upgraded, err := Open(path)
			requireOK(t, err)
			t.Cleanup(func() { requireOK(t, upgraded.Close()) })
			var indexVersion, revision string
			requireOK(t, upgraded.readDB.QueryRow("SELECT value FROM schema_meta WHERE key='search_index_revision'").Scan(&indexVersion))
			requireOK(t, upgraded.readDB.QueryRow("SELECT value FROM schema_meta WHERE key='schema_revision'").Scan(&revision))
			if indexVersion != searchIndexVersion || revision != TargetSchemaRev {
				t.Fatalf("检索版次或数据库版次异常，索引=%s 数据库=%s", indexVersion, revision)
			}
			requireOK(t, upgraded.View(ctx, func(r domain.Reader) error {
				project, err := r.Project(scope.ProjectID)
				requireOK(t, err)
				channel, err := r.Channel(scope)
				requireOK(t, err)
				if project.ArchivedAt == nil || project.ArchivedAt.Format(time.RFC3339) != "2026-12-05T00:00:00Z" ||
					channel.ArchivedAt == nil || channel.ArchivedAt.Format(time.RFC3339) != "2026-12-06T00:00:00Z" {
					t.Fatalf("迁移改变归档时间，项目=%+v 频道=%+v", project, channel)
				}
				checkArchivedSearch(t, r, scope)
				if layout == "current index with pending refresh" {
					page, err := r.Experiences(scope, "迁后核对", domain.PageQuery{})
					requireOK(t, err)
					if len(page.Items) != 1 || page.Items[0].ID != "old-experience" {
						t.Fatalf("r6 挂起的经验重建未执行: %+v", page)
					}
				}
				return nil
			}))
		})
	}
}

func checkArchivedSearch(t *testing.T, r domain.Reader, scope domain.Scope) {
	t.Helper()
	for _, text := range []string{"闩锁", "归档闩锁"} {
		messages, err := r.History(scope, domain.HistoryQuery{Text: text})
		requireOK(t, err)
		skills, err := r.Skills(scope, text, domain.PageQuery{})
		requireOK(t, err)
		experiences, err := r.Experiences(scope, text, domain.PageQuery{})
		requireOK(t, err)
		if len(messages.Items) != 1 || messages.Items[0].ID != "old-message" ||
			len(skills.Items) != 1 || skills.Items[0].ID != "old-skill" ||
			len(experiences.Items) != 1 || experiences.Items[0].ID != "old-experience" {
			t.Fatalf("迁移前后搜索 %q 的归档结果错误，消息=%+v 技能=%+v 经验=%+v", text, messages, skills, experiences)
		}
	}
}
