package platform_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestProjectSkillCatalogAfterDraftRemoval(t *testing.T) {
	const name = "draft-removal"
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("HOME", root)
	dataDir := filepath.Join(root, "data")
	open := func() (fixture, func()) {
		t.Helper()
		db, err := store.Open(filepath.Join(root, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		p := &testProvider{runs: make(chan domain.RunRequest, 1)}
		s, err := platform.New(platform.Config{DataDir: dataDir}, db, p)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		close := func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}
		return fixture{ctx: ctx, s: s, p: p}, close
	}
	f, closeFirst := open()
	defer func() {
		if closeFirst != nil {
			closeFirst()
		}
	}()
	project, err := f.s.CreateProject(ctx, domain.ProjectInput{Name: "技能草稿项目"}, key("draft removal project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "协作"}, key("draft removal channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	scope := f.scope
	run := func(f fixture, selectSkill, label string) domain.AgentRun {
		t.Helper()
		member, err := f.s.SaveMember(ctx, scope, "", domain.MemberInput{
			Name: label, Role: "协作", ProviderID: "test", Lifecycle: domain.Permanent, Skills: []string{selectSkill},
		}, key(label))
		if err != nil {
			t.Fatal(err)
		}
		trigger := f.message(t, domain.MessageInput{Content: "讨论 " + label, RecipientMemberIDs: []domain.ID{member.ID}}, key("message "+label)).Message
		nextRun(t, f.p)
		var out domain.AgentRun
		waitFor(t, func() bool {
			runs, err := f.s.AgentRuns(ctx, trigger.Scope, member.ID, domain.PageQuery{})
			if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunSucceeded {
				return false
			}
			out, err = f.s.AgentRun(ctx, runs.Items[0].ID)
			return err == nil
		})
		return out
	}
	body := skillMarkdown(name, "项目草稿")
	projectsDir := filepath.Join(dataDir, "project-skills")
	projectDir := filepath.Join(projectsDir, string(project.ID))
	draftDir := filepath.Join(projectDir, name)
	draftFile := filepath.Join(draftDir, "SKILL.md")
	if err := os.MkdirAll(draftDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(draftFile, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	prior := run(f, name, "删除前")
	if len(prior.Skills) != 1 || prior.Skills[0].Source != domain.ProjectDraftSkill {
		t.Fatalf("initial run skills = %+v, want project draft", prior.Skills)
	}
	draft := prior.Skills[0]
	user, err := f.s.SaveSkill(ctx, domain.SkillInput{Name: name, Content: skillMarkdown(name, "用户技能")}, key("same-name user skill"))
	if err != nil {
		t.Fatal(err)
	}
	read := func(f fixture, id domain.ID) domain.SkillSnapshot {
		t.Helper()
		skill, err := f.s.Skill(ctx, scope, id)
		if err != nil {
			t.Fatal(err)
		}
		return skill
	}
	if !read(f, user.ID).Conflict {
		t.Fatal("the two current sources did not report a conflict")
	}
	const savedName = "saved-skill-draft"
	saved, err := f.s.SaveSkill(ctx, domain.SkillInput{ProjectID: project.ID, Name: savedName, Content: skillMarkdown(savedName, "库内草稿")}, key("saved draft without directory"))
	if err != nil {
		t.Fatal(err)
	}
	closeFirst()
	closeFirst = nil

	restart := func(check func(fixture)) {
		t.Helper()
		f, shutdown := open()
		defer shutdown()
		f.scope = scope
		if err := f.s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		check(f)
	}
	if err := os.WriteFile(draftFile, []byte("未写完的草稿"), 0600); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) {
		if !read(f, user.ID).Conflict {
			t.Fatal("an incomplete draft scan discarded its last observation")
		}
	})
	if err := os.Remove(draftFile); err != nil {
		t.Fatal(err)
	}
	checkMissing := func(missing fixture, label string) {
		t.Helper()
		if read(missing, user.ID).Conflict {
			t.Errorf("%s still conflicts with the existing user skill after restart", label)
		}
		next := run(missing, name, label+"按名称加载")
		if len(next.Skills) != 1 || next.Skills[0].ID != user.ID {
			t.Errorf("name-based run loaded %+v, want the existing user skill %s", next.Skills, user.ID)
		}
		explicit := run(missing, string(draft.ID), label+"加载历史版本")
		if len(explicit.Skills) != 1 || explicit.Skills[0].ID != draft.ID {
			t.Errorf("explicit run loaded %+v, want archived draft %s", explicit.Skills, draft.ID)
		}
		pinned, err := missing.s.AgentRun(ctx, prior.ID)
		if err != nil || len(pinned.Skills) != 1 || pinned.Skills[0].ID != draft.ID {
			t.Fatalf("historical run lost pinned draft %s: %+v, %v", draft.ID, pinned.Skills, err)
		}
		stored := run(missing, savedName, label+"加载库内草稿")
		if len(stored.Skills) != 1 || stored.Skills[0].ID != saved.ID {
			t.Errorf("%s affected the saved draft: %+v", label, stored.Skills)
		}
	}
	restart(func(f fixture) { checkMissing(f, "删除草稿后") })
	if err := os.WriteFile(draftFile, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) {
		returned := read(f, draft.ID)
		if !returned.Conflict || !read(f, user.ID).Conflict || !returned.CreatedAt.Equal(draft.CreatedAt) {
			t.Fatalf("restored draft did not reactivate its existing snapshot: %+v", returned)
		}
	})
	for _, target := range []struct{ dir, label string }{
		{projectDir, "替换项目草稿根后"},
		{projectsDir, "替换草稿根的父目录后"},
	} {
		backup := target.dir + "-saved"
		if err := os.Rename(target.dir, backup); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), target.dir); err != nil {
			t.Fatal(err)
		}
		restart(func(f fixture) {
			if !read(f, user.ID).Conflict {
				t.Errorf("following the symlink at %s discarded the last draft observation", target.dir)
			}
		})
		if err := os.Remove(target.dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target.dir, []byte("普通文件"), 0600); err != nil {
			t.Fatal(err)
		}
		restart(func(f fixture) { checkMissing(f, target.label) })
		if err := os.Remove(target.dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backup, target.dir); err != nil {
			t.Fatal(err)
		}
		restart(func(f fixture) {
			if !read(f, draft.ID).Conflict || !read(f, user.ID).Conflict {
				t.Errorf("restoring the directory at %s did not reactivate its draft", target.dir)
			}
		})
	}
	if err := os.RemoveAll(projectsDir); err != nil {
		t.Fatal(err)
	}
	restart(func(f fixture) { checkMissing(f, "移除草稿根后") })
}
