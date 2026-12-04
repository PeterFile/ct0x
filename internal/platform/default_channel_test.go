package platform_test

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestProjectCreatesOneDefaultChannelOnRetry(t *testing.T) {
	f := newFixture(t)
	input := domain.ProjectInput{Name: "本机项目", RootPath: t.TempDir(), CreateDefaultChannel: true}
	change := key("project with default channel")
	project, err := f.s.CreateProject(f.ctx, input, change)
	if err != nil || project.DefaultChannelID == "" || project.PolicyTier != domain.ChatOnly {
		t.Fatalf("create project: %+v %v", project, err)
	}
	retried, err := f.s.CreateProject(f.ctx, input, change)
	if err != nil || retried.ID != project.ID || retried.DefaultChannelID != project.DefaultChannelID {
		t.Fatalf("retry create project: %+v %v", retried, err)
	}
	channels, err := f.s.Channels(f.ctx, project.ID, domain.PageQuery{})
	if err != nil || len(channels.Items) != 1 || channels.Items[0].ID != project.DefaultChannelID || channels.Items[0].Name != "日常" {
		t.Fatalf("default channel: %+v %v", channels, err)
	}
	grants, err := f.s.Grants(f.ctx, domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}, domain.PageQuery{})
	if err != nil || len(grants.Items) != 0 {
		t.Fatalf("creation implicitly granted access: %+v %v", grants, err)
	}
}
