package platform_test

import (
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
	"agentworkspace/internal/workspacefs"
)

func TestBotReferencesOnWorkspaceExecutionNode(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	const node domain.ExecutionNodeID = "workspace-host-b"
	const projectID domain.ID = "remote-project"
	root, resource, _, err := workspacefs.ResolveRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx domain.Transaction) error {
		if err := tx.InsertExecutionNode(node); err != nil {
			return err
		}
		ws, err := tx.Workspace()
		if err != nil {
			return err
		}
		return tx.InsertProject(domain.Project{
			ID: projectID, WorkspaceID: ws.ID, NodeID: node, RootResourceKey: resource, CreatedAt: time.Now().UTC(),
			ProjectInput: domain.ProjectInput{Name: "远端", RootPath: root},
		})
	}); err != nil {
		t.Fatal(err)
	}
	resolve := func(path string) (platform.NodeRoot, error) {
		if path != root {
			return platform.NodeRoot{}, domain.Invalid
		}
		local, key, identity, err := workspacefs.ResolveRoot(path)
		return platform.NodeRoot{Path: local, LocalPath: local, ResourceKey: key, Identity: identity}, err
	}
	local := &testProvider{runs: make(chan domain.RunRequest, 4)}
	remote := &testProvider{runs: make(chan domain.RunRequest, 4)}
	s, err := platform.New(platform.Config{
		DataDir: filepath.Join(dir, "data"), MaxActive: 2,
		MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MessageRouter: testMessageRouter(fixtureDiscussion),
		ExecutionNodes: []platform.ExecutionNode{{ID: node, Transport: remote, ResolveRoot: resolve}},
	}, db, local)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	channelRecord, err := s.CreateChannel(ctx, projectID, domain.ChannelInput{Name: "协作"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{ctx: ctx, db: db, s: s, p: remote, scope: domain.Scope{ProjectID: projectID, ChannelID: channelRecord.ID}}
	peer, other := sliceChannel(t, f, false), sliceChannel(t, f, true)
	other.p = local
	bot := f.documentBot(t, "跨主机核对员")
	member, sibling, home := f.joinReferenceBot(t, bot), peer.joinReferenceBot(t, bot), other.joinReferenceBot(t, bot)
	pref := contextpack.BotReference{Kind: domain.UserDocument, Content: "偏好按日期列举"}
	persona := contextpack.BotReference{Kind: domain.SoulDocument, Content: "重视引文准确性"}
	common := contextpack.BotReference{Kind: domain.MemoryDocument, Content: "每月收集附件"}
	project := contextpack.BotReference{Kind: domain.MemoryDocument, Content: "报表归档在项目首页"}
	channel := contextpack.BotReference{Kind: domain.MemoryDocument, Content: "渠道编号二十五"}
	for _, doc := range []contextpack.BotReference{pref, persona, common} {
		f.saveDocument(t, bot, f.readDocument(t, bot, doc.Kind), doc.Content, string(doc.Kind))
	}
	memory := f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{
		Action: "save", ProjectID: f.scope.ProjectID, Content: project.Content,
	}, "project-memory")
	memory = f.applyBotMemory(t, memory, domain.MemoryAction{
		Action: "save", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID, Content: channel.Content,
	}, "channel-memory")
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	first := f.referenceTurn(t, member, "", "请核对全部资料", pref, persona, common, project, channel)
	peer.referenceTurn(t, sibling, "", "再查项目要求", pref, persona, common, project)
	other.referenceTurn(t, home, "", "看看月度计划", pref, persona, common)
	f.applyBotMemory(t, memory, domain.MemoryAction{Action: "remove", ID: memory.Items[2].ID}, "remove-channel")
	next := f.referenceTurn(t, member, "", "再次核对资料", pref, persona, common, project)
	if next.SessionID == first.SessionID || next.NativeSessionID != "" {
		t.Fatal("撤销后远端继续沿用含旧资料的会话")
	}
}
