package platform

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestBotSessionDirectAndBranch(t *testing.T) {
	ctx := t.Context()
	service := newSkillScanService(t, t.TempDir(), batchFixtureProvider{})
	mutation := func(id string) domain.Mutation {
		return domain.Mutation{Key: id, PayloadSHA256: hash(id)}
	}
	project, err := service.CreateProject(ctx, domain.ProjectInput{Name: "技能来源项目"}, mutation("project"))
	if err != nil {
		t.Fatal(err)
	}
	save := func(project domain.ID, name string) domain.ID {
		t.Helper()
		skill, err := service.SaveSkill(ctx, domain.SkillInput{ProjectID: project, Name: name,
			Content: "---\nname: " + name + "\ndescription: 核对\n---\n# 规则\n"}, mutation(name))
		if err != nil {
			t.Fatal(err)
		}
		return skill.ID
	}
	global := save("", "check-global")
	local := save(project.ID, "check-project")
	model := "default-model"
	bot, err := service.SaveBot(ctx, "", domain.BotInput{Name: "小周", Role: "整理周报", ProviderID: "batch-fixture",
		Model: &model, Skills: []string{"check-global", string(local)}}, mutation("bot"))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.db.Update(ctx, func(tx domain.Transaction) error {
		direct := directConversation{OwnerID: domain.LocalUser, ConversationID: "personal"}
		current := botSessionRef{WorkspaceID: bot.WorkspaceID, NodeID: service.DefaultExecutionNode(), BotID: bot.ID,
			Conversation: direct, Generation: 1}
		active := true
		progress := sessionProgress{}
		route := domain.ExecutionRoute{ProviderID: bot.ProviderID, Model: model}
		resume := true
		read := func() (botSessionData, error) {
			if !active {
				return botSessionData{}, domain.Forbidden
			}
			currentBot, err := tx.Bot(bot.ID)
			if err != nil {
				return botSessionData{}, err
			}
			return botSessionData{
				ref: current, bot: currentBot, progress: progress, route: route, nativeNode: service.defaultNode,
				status: domain.ProviderStatus{DriverSpec: domain.DriverSpec{ID: route.ProviderID, Capabilities: domain.DriverCapabilities{Resume: resume}}},
				skills: func(q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
					return tx.Skills(domain.Scope{}, "", q)
				},
			}, nil
		}
		type sessionCheck struct {
			role string
			sessionContinuation
		}
		prepare := func() sessionCheck {
			t.Helper()
			got, err := prepareBotSession(current, read)
			if err != nil || got.model != bot.BotModel || !slices.Equal(got.skillIDs, []domain.ID{global}) {
				t.Fatalf("私聊或分支的模型、技能不符 %+v %v %v", got.model, got.skillIDs, err)
			}
			return sessionCheck{got.role, got.continuation("")}
		}
		first := prepare()
		if first.role != bot.Role || first.revision == "" || first.nativeID != "" || first.rotate {
			t.Fatal("私聊起始配置不符")
		}
		progress = sessionProgress{revision: first.revision, nativeID: "personal-native", delivered: 12}
		if same := prepare(); same.nativeID != progress.nativeID || same.afterSequence != 12 || same.rotate {
			t.Fatal("相同私聊没有续接")
		}
		route.AccountID = "different"
		if changed := prepare(); !changed.rotate || changed.nativeID != "" || changed.afterSequence != 0 {
			t.Fatal("切换账号后复用了旧的原生上下文")
		}
		route.AccountID = ""
		resume = false
		if changed := prepare(); !changed.rotate || changed.nativeID != "" || changed.afterSequence != 0 {
			t.Fatal("运行器不支持续接时仍复用了旧的原生上下文")
		}
		resume = true
		progress.revision = "compacted:" + first.revision
		if compacted := prepare(); compacted.nativeID != progress.nativeID || compacted.afterSequence != 0 || compacted.rotate {
			t.Fatal("压缩后的私聊没有从头重送上下文")
		}
		progress.revision = first.revision
		previous := current
		branch := branchConversation{directConversation: directConversation{OwnerID: direct.OwnerID, ConversationID: "fork"},
			ParentID: direct.ConversationID, ParentGeneration: 1, AnchorID: "message-12"}
		current.Conversation = branch
		fork := prepare()
		if !fork.rotate || fork.nativeID != "" || fork.afterSequence != 0 || fork.revision == first.revision {
			t.Fatal("分支带入父会话的原生 ID 或游标")
		}
		current.Generation++
		progress = sessionProgress{revision: fork.revision, nativeID: "branch-native", delivered: 3}
		if same := prepare(); same.nativeID != progress.nativeID || same.afterSequence != 3 || same.rotate {
			t.Fatal("分支没有复用自己的新代")
		}
		for _, change := range []func(*botSessionRef){
			func(r *botSessionRef) { r.WorkspaceID = "other" },
			func(r *botSessionRef) { r.NodeID = "other" },
			func(r *botSessionRef) { r.BotID = "other" },
			func(r *botSessionRef) { b := branch; b.OwnerID = "other"; r.Conversation = b },
			func(r *botSessionRef) { b := branch; b.ConversationID = "other"; r.Conversation = b },
			func(r *botSessionRef) { b := branch; b.ParentID = "other"; r.Conversation = b },
			func(r *botSessionRef) { b := branch; b.ParentGeneration++; r.Conversation = b },
			func(r *botSessionRef) { b := branch; b.AnchorID = "other"; r.Conversation = b },
			func(r *botSessionRef) { r.Conversation = direct },
		} {
			foreign := current
			change(&foreign)
			if _, err := prepareBotSession(foreign, read); !errors.Is(err, domain.Forbidden) {
				t.Fatalf("越权读取返回 %v", err)
			}
			if foreign.BotID == current.BotID && foreign.WorkspaceID == current.WorkspaceID {
				original := current
				current = foreign
				if next := prepare(); !next.rotate || next.nativeID != "" || next.afterSequence != 0 {
					t.Fatal("不同身份或来源复用了分支的原生上下文")
				}
				current = original
			}
		}
		stale := current
		current.Generation++
		if _, err := prepareBotSession(stale, read); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("允许旧代读取 %v", err)
		}
		if got := prepare(); !got.rotate || got.nativeID != "" || got.afterSequence != 0 {
			t.Fatal("新代复用了旧代的原生上下文")
		}
		current = previous
		progress = sessionProgress{revision: first.revision, nativeID: "personal-native", delivered: 12}
		bot.Role = "审核周报"
		if err := tx.SaveBot(bot); err != nil {
			return err
		}
		if changed := prepare(); changed.role != bot.Role || !changed.rotate || changed.nativeID != "" || changed.afterSequence != 0 {
			t.Fatal("修改角色后仍沿用旧配置")
		}
		active = false
		if _, err := prepareBotSession(current, read); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("撤权后仍可读取私聊 %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBotSessionRechecksClaimBeforeBindingSkills(t *testing.T) {
	ctx := t.Context()
	service := newSkillScanService(t, t.TempDir(), batchFixtureProvider{})
	if _, err := service.ReprobeProviders(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.initializeExecutionNodes(ctx); err != nil {
		t.Fatal(err)
	}
	mutation := func(id string) domain.Mutation {
		return domain.Mutation{Key: id, PayloadSHA256: hash(id)}
	}
	project, err := service.CreateProject(ctx, domain.ProjectInput{Name: "会话核对"}, mutation("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := service.CreateChannel(ctx, project.ID, domain.ChannelInput{Name: "讨论"}, mutation("channel"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	skill, err := service.SaveSkill(ctx, domain.SkillInput{ProjectID: project.ID, Name: "report",
		Content: "---\nname: report\ndescription: 报表\n---\n# 核对\n"}, mutation("skill"))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := service.SaveBot(ctx, "", domain.BotInput{Name: "核对员", Role: "核对报表", ProviderID: "batch-fixture",
		Skills: []string{string(skill.ID)}}, mutation("bot"))
	if err != nil {
		t.Fatal(err)
	}
	member, err := service.SaveMember(ctx, scope, "", domain.MemberInput{BotID: bot.ID}, mutation("member"))
	if err != nil {
		t.Fatal(err)
	}
	sent, err := service.SendMessage(ctx, scope, domain.MessageInput{Content: "请核对", RecipientMemberIDs: []domain.ID{member.ID}}, mutation("send"))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.AdvanceMessageRouteForTest(ctx, scope, sent.Message.ID); err != nil {
		t.Fatal(err)
	}
	wakes, err := view(ctx, service, func(r domain.Reader) ([]domain.Wakeup, error) {
		return r.PendingChatWakeups(scope, member.ID, 1)
	})
	if err != nil || len(wakes) != 1 {
		t.Fatalf("待处理消息数 %d，错误 %v", len(wakes), err)
	}
	job, err := service.claim(ctx, wakes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.read(ctx, func(r domain.Reader) error {
		ref := channelSessionRef(job.project, bot.ID, job.session, "")
		read := func() (botSessionData, error) {
			return service.readChannelSession(r, job, "", service.nodeProviderStatus(job.node, member.ProviderID), false)
		}
		valid, err := prepareBotSession(ref, read)
		if err != nil || !slices.Equal(valid.skillIDs, []domain.ID{skill.ID}) {
			t.Fatalf("当前成员没有读取到项目技能 %v %v", valid.skillIDs, err)
		}
		for _, alter := range []func(*domain.Member){
			func(m *domain.Member) { m.ID = "former-member" },
			func(m *domain.Member) { m.Status = domain.MemberLeft },
			func(m *domain.Member) { m.TaskID = "other-task" },
		} {
			_, err := prepareBotSession(ref, func() (botSessionData, error) {
				data, err := read()
				if err == nil {
					alter(data.member)
				}
				return data, err
			})
			if !errors.Is(err, domain.Forbidden) {
				t.Fatalf("成员身份与会话不匹配时应拒绝读取 %v", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stale := job
	stale.turn.ClaimToken = "old"
	if _, err := service.prepareRun(ctx, stale); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("旧认领凭据未被拒绝 %v", err)
	}
	if err := service.db.Update(ctx, func(tx domain.Transaction) error {
		replacement := job.session
		replacement.Generation++
		replacement.ID, replacement.ResumedFromID = newID(), job.session.ID
		return tx.SaveSession(replacement)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.prepareRun(ctx, job); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("代次变化后仍允许准备 %v", err)
	}
	skills, err := view(ctx, service, func(r domain.Reader) ([]domain.SkillSnapshot, error) {
		return r.TurnSkills(job.turn.ID)
	})
	if err != nil || len(skills) != 0 {
		t.Fatalf("过期会话绑定了技能，数量 %d，错误 %v", len(skills), err)
	}
}

func TestBotSessionNativeSkillStaysOnOwningNode(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeScannedSkill(t, filepath.Join(home, ".runner", "skills"), "local-only")
	registry := provider.NewDriverRegistry()
	t.Cleanup(func() { _ = registry.Close() })
	if err := registry.Register(nativeSkillDriver{id: "runner", dir: ".runner/skills"}); err != nil {
		t.Fatal(err)
	}
	service := newSkillScanService(t, t.TempDir(), registry)
	if err := service.scanSkillCatalog(ctx, make(skillScanState)); err != nil {
		t.Fatal(err)
	}
	page, err := service.Skills(ctx, domain.Scope{}, "", domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].Source != domain.NativeSkill {
		t.Fatalf("未扫描到原生技能 %v", err)
	}
	id := page.Items[0].ID
	bot, err := service.SaveBot(ctx, "", domain.BotInput{Name: "小周", Role: "核对", ProviderID: "runner",
		Skills: []string{string(id)}}, domain.Mutation{Key: "bot", PayloadSHA256: hash("bot")})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.read(ctx, func(r domain.Reader) error {
		for _, node := range []domain.ExecutionNodeID{service.defaultNode, "other"} {
			ref := botSessionRef{WorkspaceID: bot.WorkspaceID, NodeID: node, BotID: bot.ID, Generation: 1,
				Conversation: directConversation{OwnerID: domain.LocalUser, ConversationID: "private"}}
			session, err := prepareBotSession(ref, func() (botSessionData, error) {
				current, err := r.Bot(bot.ID)
				return botSessionData{ref: ref, bot: current, nativeNode: service.defaultNode,
					skills: func(q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
						return r.Skills(domain.Scope{}, "", q)
					}}, err
			})
			if err != nil || slices.Contains(session.skillIDs, id) != (node == service.defaultNode) {
				t.Fatalf("宿主 %q 读取原生技能的范围不符 %v %v", node, session.skillIDs, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
