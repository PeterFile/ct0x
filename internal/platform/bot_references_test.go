package platform

import (
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func referenceMutation(id string) domain.Mutation {
	return domain.Mutation{Key: id, PayloadSHA256: hash(id)}
}

func referenceFixture(t *testing.T) (*Service, domain.Bot, domain.Scope) {
	t.Helper()
	ctx := t.Context()
	service := newSkillScanService(t, t.TempDir(), batchFixtureProvider{})
	bot, err := service.SaveBot(ctx, "", domain.BotInput{Name: "核对员", Role: "校对", ProviderID: "batch-fixture"}, referenceMutation("bot"))
	if err != nil {
		t.Fatal(err)
	}
	project, err := service.CreateProject(ctx, domain.ProjectInput{Name: "限项目资料"}, referenceMutation("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "限频道资料"}, referenceMutation("channel"))
	if err != nil {
		t.Fatal(err)
	}
	return service, bot, domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
}

func TestBotReferencesPrivateSessionIsolation(t *testing.T) {
	ctx := t.Context()
	service, bot, scope := referenceFixture(t)
	memory, err := service.BotMemory(ctx, bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	deadline := now().Add(time.Hour)
	for _, edit := range []domain.MemoryAction{
		{Content: "跨频道参考", ExpiresAt: &deadline},
		{Content: "项目限定", ProjectID: scope.ProjectID},
		{Content: "频道限定", ProjectID: scope.ProjectID, ChannelID: scope.ChannelID},
	} {
		edit.Action, edit.BaseRevision = "save", memory.Revision
		memory, err = service.ApplyMemoryAction(ctx, bot.ID, edit, referenceMutation(edit.Content))
		if err != nil {
			t.Fatal(err)
		}
	}
	direct := directConversation{OwnerID: domain.LocalUser, ConversationID: "private"}
	branch := branchConversation{directConversation: directConversation{OwnerID: domain.LocalUser, ConversationID: "fork"},
		ParentID: direct.ConversationID, ParentGeneration: 1, AnchorID: "anchor"}
	ref := botSessionRef{WorkspaceID: bot.WorkspaceID, NodeID: service.defaultNode, BotID: bot.ID, Generation: 1}
	prepare := func(checked checkedBotDocuments, at time.Time, progress sessionProgress) preparedBotSession {
		t.Helper()
		session, err := view(ctx, service, func(r domain.Reader) (preparedBotSession, error) {
			return prepareBotSession(ref, func() (botSessionData, error) {
				current, err := r.Bot(ref.BotID)
				return botSessionData{ref: ref, bot: current, progress: progress,
					status: domain.ProviderStatus{DriverSpec: domain.DriverSpec{Capabilities: domain.DriverCapabilities{Resume: true}}},
					references: func(ref botSessionRef, scope domain.Scope) []botSessionReference {
						return checked.references(r, ref, scope, at)
					}}, err
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	for _, conversation := range []botConversation{direct, branch} {
		ref.Conversation = conversation
		checked := service.checkBotDocuments(ctx, ref)
		fresh := prepare(checked, deadline.Add(-time.Second), sessionProgress{})
		if len(fresh.references) != 1 || fresh.references[0].Content != "跨频道参考" {
			t.Fatal("私聊或分支没有只收到该 Bot 跨频道的参考")
		}
		progress := sessionProgress{revision: fresh.continuation("").revision, nativeID: "private-native", delivered: 17}
		if same := prepare(checked, deadline.Add(-time.Millisecond), progress).continuation(""); same.nativeID != progress.nativeID || same.afterSequence != 17 {
			t.Fatal("过期前没有续接私聊或分支")
		}
		progress.revision = "compacted:" + progress.revision
		expired := prepare(checked, deadline, progress)
		if next := expired.continuation(""); len(expired.references) != 0 || !next.rotate || next.nativeID != "" || next.afterSequence != 0 {
			t.Fatal("到期时仍通过压缩后的原生会话读取私密资料")
		}
	}
	ref.Conversation = direct
	checked := service.checkBotDocuments(ctx, ref)
	foreign := ref
	foreign.WorkspaceID = "unrelated"
	if len(service.checkBotDocuments(ctx, foreign).versions) != 0 {
		t.Fatal("外部工作区读取了私密资料")
	}
	for _, change := range []func(*botSessionRef){
		func(r *botSessionRef) { r.NodeID = "unregistered-host" },
		func(r *botSessionRef) {
			r.Conversation = directConversation{OwnerID: "other", ConversationID: "private"}
		},
	} {
		original := ref
		change(&ref)
		if len(prepare(checked, now(), sessionProgress{}).references) != 0 ||
			len(prepare(service.checkBotDocuments(ctx, ref), now(), sessionProgress{}).references) != 0 {
			t.Fatal("未注册的执行主机或其他所有者借用了私密资料")
		}
		ref = original
	}
	if _, err := service.ApplyMemoryAction(ctx, bot.ID, domain.MemoryAction{
		Action: "save", BaseRevision: memory.Revision, Content: "新版本的参考",
	}, referenceMutation("newer")); err != nil {
		t.Fatal(err)
	}
	if len(prepare(checked, now(), sessionProgress{}).references) != 0 {
		t.Fatal("核盘后版本发生变化，仍传入了未经核验的内容")
	}
	checked = service.checkBotDocuments(ctx, ref)
	if err := service.db.Update(ctx, func(tx domain.Transaction) error {
		key := domain.BotDocumentKey{Kind: domain.MemoryDocument, BotID: bot.ID}
		current, err := tx.BotDocumentVersion(key, "")
		if err != nil {
			return err
		}
		return tx.SaveDocumentWrite(key, domain.DocumentWrite{Request: domain.IdempotencyRecord{RecordID: newID()},
			BaseRevision: current.Revision, Original: current.File, Content: "尚未安装的内容"})
	}); err != nil {
		t.Fatal(err)
	}
	if len(prepare(checked, now(), sessionProgress{}).references) != 0 {
		t.Fatal("文件安装尚未完成时使用了资料")
	}
}

func TestBotReferencesRecheckTaskMandate(t *testing.T) {
	ctx := t.Context()
	service, bot, scope := referenceFixture(t)
	if _, err := service.ReprobeProviders(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.initializeExecutionNodes(ctx); err != nil {
		t.Fatal(err)
	}
	user, err := service.BotDocument(ctx, bot.ID, domain.UserDocument)
	if err != nil {
		t.Fatal(err)
	}
	text := "仅授权任务可见的资料"
	if _, err := service.SaveBotDocument(ctx, bot.ID, user.Kind, domain.BotDocumentInput{BaseRevision: user.Revision, Content: &text}, referenceMutation("save")); err != nil {
		t.Fatal(err)
	}
	member, err := service.SaveMember(ctx, scope, "", domain.MemberInput{BotID: bot.ID}, referenceMutation("member"))
	if err != nil {
		t.Fatal(err)
	}
	task, err := service.CreateTask(ctx, scope, domain.TaskInput{Title: "检查原文", AssigneeMemberID: member.ID}, referenceMutation("task"))
	if err != nil {
		t.Fatal(err)
	}
	wakes, err := view(ctx, service, func(r domain.Reader) ([]domain.Wakeup, error) {
		return r.WakeupQueue(10, domain.Wakeup{})
	})
	if err != nil || len(wakes) != 1 {
		t.Fatalf("待处理任务数 %d，错误 %v", len(wakes), err)
	}
	job, err := service.claim(ctx, wakes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if initial, err := service.prepareRun(ctx, job); err != nil || !strings.Contains(initial.request.Prompt, text) {
		t.Fatalf("负责人未收到资料 %v", err)
	}
	if err := service.db.Update(ctx, func(tx domain.Transaction) error {
		current, err := tx.Task(scope, task.ID)
		if err != nil {
			return err
		}
		next := *current.Mandate
		if err := tx.EndMandate(scope, next.ID, domain.MandateSuperseded, "变更授权", now()); err != nil {
			return err
		}
		next.ID, next.AssigneeMemberID = newID(), ""
		next.AuthorityGeneration++
		return tx.InsertMandate(next)
	}); err != nil {
		t.Fatal(err)
	}
	if stale, err := service.prepareRun(ctx, job); err != nil || strings.Contains(stale.request.Prompt, text) {
		t.Fatalf("任务授权变更后应排除私密资料，错误 %v", err)
	}
}
