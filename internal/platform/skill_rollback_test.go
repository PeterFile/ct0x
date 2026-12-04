package platform_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestProjectSkillRollbackSelectsRestoredSnapshot(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	dbPath := filepath.Join(root, "workspace.db")

	open := func() (*store.Store, *platform.Service, *testProvider, func()) {
		db, err := store.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		p := &testProvider{runs: make(chan domain.RunRequest, 1)}
		s, err := platform.New(platform.Config{MessageRouter: testMessageRouter(fixtureDiscussion), DataDir: dataDir, MaxActive: 2,
			MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath}, db, p)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if err := s.Start(ctx); err != nil {
			_ = s.Close()
			_ = db.Close()
			t.Fatal(err)
		}
		return db, s, p, func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}
	}

	_, s, _, closeService := open()
	project, err := s.CreateProject(ctx, domain.ProjectInput{Name: "技能回退项目"}, key("skill-rollback-project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := s.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "主频道"}, key("skill-rollback-channel"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	member, err := s.SaveMember(ctx, scope, "", domain.MemberInput{
		Name: "技能成员", Role: "分析", ProviderID: "test", Lifecycle: domain.Permanent, Skills: []string{"rollback-draft"},
	}, key("skill-rollback-member"))
	if err != nil {
		t.Fatal(err)
	}
	closeService()

	skillDir := filepath.Join(dataDir, "project-skills", string(project.ID), "rollback-draft")
	if err := os.MkdirAll(skillDir, 0700); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillDir, "SKILL.md")
	versionA := skillMarkdown("rollback-draft", "版本 A 指导")
	versionB := skillMarkdown("rollback-draft", "版本 B 指导")

	runTurn := func(tag string) domain.AgentRun {
		_, svc, prov, shutdown := open()
		defer shutdown()
		sent, err := svc.SendMessage(ctx, scope, domain.MessageInput{
			Content: "执行 " + tag, RecipientMemberIDs: []domain.ID{member.ID},
		}, key("msg-"+tag))
		if err != nil {
			t.Fatal(err)
		}
		req := nextRun(t, prov)
		var out domain.AgentRun
		waitFor(t, func() bool {
			runs, err := svc.AgentRuns(ctx, sent.Message.Scope, member.ID, domain.PageQuery{})
			if err != nil {
				return false
			}
			for _, item := range runs.Items {
				if item.SessionID == req.SessionID && item.State == domain.RunSucceeded && item.Trigger != nil && item.Trigger.ID == sent.Message.ID {
					detail, err := svc.AgentRun(ctx, item.ID)
					if err != nil {
						return false
					}
					out = detail
					return true
				}
			}
			return false
		})
		return out
	}

	if err := os.WriteFile(skillFile, []byte(versionA), 0600); err != nil {
		t.Fatal(err)
	}
	turn1 := runTurn("vA-1")
	if len(turn1.Skills) != 1 || !strings.Contains(turn1.Skills[0].Content, "版本 A 指导") {
		t.Fatalf("turn 1 skills = %+v, want version A", turn1.Skills)
	}
	snapA := turn1.Skills[0]

	if err := os.WriteFile(skillFile, []byte(versionB), 0600); err != nil {
		t.Fatal(err)
	}
	turn2 := runTurn("vB")
	if len(turn2.Skills) != 1 || !strings.Contains(turn2.Skills[0].Content, "版本 B 指导") || turn2.Skills[0].ID == snapA.ID {
		t.Fatalf("turn 2 skills = %+v, want version B distinct from %s", turn2.Skills, snapA.ID)
	}
	snapB := turn2.Skills[0]

	if err := os.WriteFile(skillFile, []byte(versionA), 0600); err != nil {
		t.Fatal(err)
	}
	turn3 := runTurn("vA-restored")
	if len(turn3.Skills) != 1 || turn3.Skills[0].ID != snapA.ID || !strings.Contains(turn3.Skills[0].Content, "版本 A 指导") {
		t.Fatalf("turn 3 skills = %+v, want restored version A (%s)", turn3.Skills, snapA.ID)
	}
	if !turn3.Skills[0].CreatedAt.Equal(snapA.CreatedAt) {
		t.Fatalf("restored snapshot mutated created_at: got %s, want %s", turn3.Skills[0].CreatedAt, snapA.CreatedAt)
	}

	_, svc, _, shutdown := open()
	defer shutdown()
	pinned2, err := svc.AgentRun(ctx, turn2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pinned2.Skills) != 1 || pinned2.Skills[0].ID != snapB.ID {
		t.Fatalf("earlier turn 2 skills = %+v, want pinned version B (%s)", pinned2.Skills, snapB.ID)
	}
	pinned1, err := svc.AgentRun(ctx, turn1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pinned1.Skills) != 1 || pinned1.Skills[0].ID != snapA.ID {
		t.Fatalf("earlier turn 1 skills = %+v, want pinned version A (%s)", pinned1.Skills, snapA.ID)
	}
}
