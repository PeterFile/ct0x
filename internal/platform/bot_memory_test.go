package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func (f fixture) readBotMemory(t *testing.T, bot domain.ID) domain.BotMemory {
	t.Helper()
	memory, err := f.s.BotMemory(f.ctx, bot)
	if err != nil || memory.BotID != bot || memory.Revision == "" || memory.Items == nil {
		t.Fatalf("读取记忆失败 %+v %v", memory, err)
	}
	return memory
}

func (f fixture) applyBotMemory(t *testing.T, base domain.BotMemory, action domain.MemoryAction, request string) domain.BotMemory {
	t.Helper()
	action.BaseRevision = base.Revision
	result, err := f.s.ApplyMemoryAction(f.ctx, base.BotID, action, key(request))
	if err != nil || result.Conflict || result.Revision == base.Revision {
		t.Fatalf("修改记忆失败 %+v %v", result, err)
	}
	if next := f.readBotMemory(t, base.BotID); !reflect.DeepEqual(result, next) {
		t.Fatalf("回执与复读结果不符 %+v %+v", result, next)
	}
	return result
}

func (f fixture) writeMemoryFile(t *testing.T, doc domain.BotDocument, content string) domain.BotMemory {
	t.Helper()
	if err := os.WriteFile(doc.Path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return f.readBotMemory(t, doc.BotID)
}

func TestBotMemoryDiskScopeExpiryAndUndo(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "校对")
	doc := f.readDocument(t, id, domain.MemoryDocument)
	const first = "周报保留原始页码。"
	const suffix = "\r\n  \r\n  每周五汇总。<!--待整理-->  \r\n"
	initial := f.writeMemoryFile(t, doc, first+suffix)
	if len(initial.Items) != 2 || initial.Items[0].Content != first || initial.Items[0].Origin != "disk" ||
		initial.Items[0].SourceRevision != initial.Revision || initial.Items[1].Content != "  每周五汇总。<!--待整理-->  " {
		t.Fatalf("普通段落或来源有误 %+v", initial)
	}
	save := domain.MemoryAction{Action: "save", ID: initial.Items[0].ID, Content: first, ProjectID: f.scope.ProjectID}
	project := f.applyBotMemory(t, initial, save, "scope")
	entry := project.Items[0]
	marked := f.readDocument(t, id, doc.Kind)
	want := "<!--aw:m " + string(entry.ID) + "-->\r\n" + first + "\r\n<!--aw:/m " + string(entry.ID) + "-->" + suffix
	if marked.Content != want || marked.Revision != project.Revision || entry.ProjectID != f.scope.ProjectID ||
		entry.SourceRevision != marked.Revision || entry.Origin != "editor" || entry.Issue != "" || !project.CanUndo ||
		!reflect.DeepEqual(project.Items[1], initial.Items[1]) {
		t.Fatalf("设定范围破坏了正文或来源 %q %+v", marked.Content, project)
	}
	expired := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	save.ID, save.ChannelID, save.ExpiresAt = entry.ID, f.scope.ChannelID, &expired
	channel := f.applyBotMemory(t, project, save, "expire")
	if channel.Items[0].ChannelID != f.scope.ChannelID || channel.Items[0].Issue != "expired" ||
		channel.Items[0].SourceRevision != channel.Revision || f.readDocument(t, id, doc.Kind).Content != want {
		t.Fatalf("只改范围或期限应换版本并保留原文 %+v", channel)
	}
	undo := f.applyBotMemory(t, channel, domain.MemoryAction{Action: "undo"}, "undo")
	if !reflect.DeepEqual(undo.Items, project.Items) || undo.CanUndo || f.readDocument(t, id, doc.Kind).Content != want {
		t.Fatalf("撤销未还原范围、来源或有效期 %+v", undo)
	}
	removed := f.applyBotMemory(t, undo, domain.MemoryAction{Action: "remove", ID: entry.ID}, "remove")
	if len(removed.Items) != 1 || removed.Items[0].ID != initial.Items[1].ID || f.readDocument(t, id, doc.Kind).Content != suffix {
		t.Fatalf("移除改变了其他段落 %+v", removed)
	}
	recovered := f.applyBotMemory(t, removed, domain.MemoryAction{Action: "undo"}, "undo-remove")
	if !reflect.DeepEqual(recovered.Items, project.Items) || f.readDocument(t, id, doc.Kind).Content != want {
		t.Fatalf("撤销删除未恢复原文或来源 %+v", recovered)
	}
}

func TestBotMemoryDiskChangeNeedsReviewAndStaleActionsCannotOverwrite(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "校对")
	doc := f.readDocument(t, id, domain.MemoryDocument)
	initial := f.writeMemoryFile(t, doc, "普通资料")
	action := domain.MemoryAction{BaseRevision: initial.Revision, Action: "save", Content: "频道暗号\n\n核对附件", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}
	saved := f.applyBotMemory(t, initial, action, "add")
	current := f.readDocument(t, id, doc.Kind)
	item := saved.Items[1]
	if item.Content != action.Content || item.ProjectID != f.scope.ProjectID || item.ChannelID != f.scope.ChannelID {
		t.Fatalf("多段受限记忆不完整 %+v", saved)
	}
	repeated, err := f.s.ApplyMemoryAction(f.ctx, id, action, key("add"))
	if err != nil || !reflect.DeepEqual(repeated, saved) {
		t.Fatalf("重复请求不一致 %+v %v", repeated, err)
	}
	action.Content = "键冲突"
	if _, err := f.s.ApplyMemoryAction(f.ctx, id, action, key("add")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("未拒绝幂等键冲突 %v", err)
	}
	action.Content = item.Content
	raw := strings.Replace(current.Content, "核对附件", "检查附件", 1)
	changed := f.writeMemoryFile(t, current, raw)
	if changed.Conflict || changed.CanUndo || !reflect.DeepEqual(changed.Items[0], initial.Items[0]) || len(changed.Items) != 2 {
		t.Fatalf("局部改写影响了无关资料 %+v", changed)
	}
	entry := changed.Items[1]
	if entry.ID != item.ID || entry.Issue != "conflict" || entry.Content != "频道暗号\n\n检查附件" || entry.ProjectID != item.ProjectID ||
		entry.ChannelID != item.ChannelID || entry.SourceRevision != changed.Revision || entry.Origin != "disk" {
		t.Fatalf("改动未保留范围或来源 %+v", entry)
	}
	if _, err := f.s.ApplyMemoryAction(f.ctx, id, action, key("add")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("旧重试应返回已过时 %v", err)
	}
	for _, in := range []domain.MemoryAction{{Action: "undo"}, {Action: "save", ID: item.ID, Content: "覆盖"}} {
		in.BaseRevision = saved.Revision
		if _, err := f.s.ApplyMemoryAction(f.ctx, id, in, key(in.Action)); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("迟到操作未拒绝 %v", err)
		}
		in.BaseRevision = changed.Revision
		if _, err := f.s.ApplyMemoryAction(f.ctx, id, in, key(in.Action)); !errors.Is(err, domain.Conflict) {
			t.Fatalf("跳过核对 %v", err)
		}
	}
	if read, err := os.ReadFile(doc.Path); err != nil || string(read) != raw {
		t.Fatalf("外部修改被覆盖 %q %v", read, err)
	}
	resolved := f.applyBotMemory(t, changed, domain.MemoryAction{Action: "resolve", ID: entry.ID, Content: "确认附件\n\n检查页码", ProjectID: entry.ProjectID, ChannelID: entry.ChannelID}, "resolve")
	if resolved.Items[1].Issue != "" || resolved.Items[1].Content != "确认附件\n\n检查页码" || resolved.Items[1].ChannelID != f.scope.ChannelID {
		t.Fatalf("核对未生效 %+v", resolved)
	}
	undo := f.applyBotMemory(t, resolved, domain.MemoryAction{Action: "undo"}, "undo-review")
	if !reflect.DeepEqual(undo.Items, changed.Items) || f.readDocument(t, id, doc.Kind).Content != raw {
		t.Fatalf("撤销核对应恢复待核对状态 %+v", undo)
	}
}

func TestBotMemoryCopiesAndDamagedMarkers(t *testing.T) {
	const body = "甲频道暗号"
	for _, kind := range []string{"加粗", "节选", "嵌入", "拆段", "去标记", "去标记改写", "复制标记", "伪造", "嵌套", "缺闭合", "错配"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			id := f.documentBot(t, "审阅")
			doc := f.readDocument(t, id, domain.MemoryDocument)
			const plain = "每周五汇总"
			initial := f.writeMemoryFile(t, doc, plain)
			saved := f.applyBotMemory(t, initial, domain.MemoryAction{Action: "save", Content: body, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}, "add")
			current := f.readDocument(t, id, doc.Kind)
			raw := current.Content
			prefix := plain + "\n\n"
			block := strings.TrimPrefix(raw, prefix)
			marker := string(saved.Items[1].ID)
			var broken bool
			switch kind {
			case "加粗":
				raw += "\n\n甲频道**暗号**"
			case "节选":
				raw += "\n\n频道暗号"
			case "嵌入":
				raw += "\n\n前言 甲频道暗号！后记"
			case "拆段":
				raw += "\n\n甲频\n\n道暗号"
			case "去标记":
				raw = prefix + body
			case "去标记改写":
				raw = prefix + "新渠道说明"
			case "复制标记":
				raw += "\n\n" + block
			case "伪造":
				raw = strings.ReplaceAll(raw, marker, strings.Repeat("a", 32))
			case "嵌套":
				raw = strings.Replace(raw, body, block, 1)
				broken = true
			case "缺闭合":
				raw = raw[:strings.Index(raw, "<!--aw:/m")]
				broken = true
			case "错配":
				raw = strings.Replace(raw, marker, strings.Repeat("b", 32), 1)
				broken = true
			}
			review := f.writeMemoryFile(t, current, raw)
			if review.Conflict != broken || review.CanUndo {
				t.Fatalf("文档冲突判定错误 %+v", review)
			}
			if broken {
				if len(review.Items) != 0 {
					t.Fatalf("损坏标记回退为普通段落 %+v", review)
				}
				if _, err := f.s.ApplyMemoryAction(f.ctx, id, domain.MemoryAction{BaseRevision: review.Revision, Action: "save", Content: "覆盖"}, key("blocked")); !errors.Is(err, domain.Conflict) {
					t.Fatalf("允许覆盖损坏的原文 %v", err)
				}
				f.saveDocument(t, id, f.readDocument(t, id, doc.Kind), current.Content, "repair")
				review = f.readBotMemory(t, id)
				if review.Conflict || len(review.Items) != 2 || review.Items[1].Issue != "conflict" {
					t.Fatalf("修复标记后未经核对恢复许可 %+v", review)
				}
				return
			}
			if len(review.Items) < 2 || !reflect.DeepEqual(review.Items[0], initial.Items[0]) {
				t.Fatalf("普通段落受影响 %+v", review)
			}
			for i, e := range review.Items[1:] {
				original := i == 0 && (kind == "加粗" || kind == "节选" || kind == "嵌入" || kind == "拆段")
				if original && (e.Issue != "" || e.ChannelID != f.scope.ChannelID) || !original && e.Issue != "conflict" {
					t.Fatalf("副本未经确认可用或原件失效 %+v", review)
				}
			}
			if kind == "去标记" || kind == "复制标记" || kind == "伪造" {
				for _, item := range review.Items[1:] {
					if item.ChannelID != f.scope.ChannelID || item.ProjectID != f.scope.ProjectID {
						t.Fatalf("核对界面丢失原范围 %+v", review)
					}
				}
			}
			if kind == "复制标记" {
				if len(review.Items) != 3 || review.Items[1].ID == review.Items[2].ID {
					t.Fatalf("重复标记无法单独核对 %+v", review)
				}
				resolved := f.applyBotMemory(t, review, domain.MemoryAction{Action: "resolve", ID: review.Items[2].ID, Content: body, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}, "resolve-copy")
				if resolved.Items[2].Issue != "" || resolved.Items[1].Issue != "conflict" || resolved.Items[1].ChannelID != f.scope.ChannelID {
					t.Fatalf("核对副本改变了另一条记忆 %+v", resolved)
				}
			}
		})
	}
}

func TestBotMemoryInterruptedWriteAndRecovery(t *testing.T) {
	for _, stage := range []string{"before", "after", "late-write", "replaced"} {
		t.Run(stage, func(t *testing.T) {
			f := newFixture(t)
			id := f.documentBot(t, "值班")
			before := f.readBotMemory(t, id)
			doc := f.readDocument(t, id, domain.MemoryDocument)
			held, err := os.OpenFile(doc.Path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			at := "after"
			if stage == "before" {
				at = "before"
			}
			s, err := platform.New(f.serviceConfig, &interruptedDocumentStore{Store: f.db, at: at}, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			in := domain.MemoryAction{BaseRevision: before.Revision, Action: "save", Content: "仅限目标频道", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}
			if _, err := s.ApplyMemoryAction(f.ctx, id, in, key("crash")); !errors.Is(err, domain.Unavailable) {
				t.Fatalf("故障未触发 %v", err)
			}
			if err := errors.Join(s.Close(), f.s.Close(), f.db.Close()); err != nil {
				t.Fatal(err)
			}
			switch stage {
			case "late-write":
				if _, err := held.WriteString("晚到的原文"); err != nil {
					t.Fatal(err)
				}
			case "replaced":
				if err := os.WriteFile(doc.Path, []byte("较新的文件"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			db, err := store.Open(f.databasePath)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			restarted, err := platform.New(f.serviceConfig, db, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			defer restarted.Close()
			memory, err := restarted.BotMemory(f.ctx, id)
			if err != nil || memory.Conflict != (stage != "after") || memory.CanUndo != (stage == "after") {
				t.Fatalf("中断恢复错误 %+v %v", memory, err)
			}
			replay, err := restarted.ApplyMemoryAction(f.ctx, id, in, key("crash"))
			if stage == "after" {
				if err != nil || !reflect.DeepEqual(memory, replay) || len(memory.Items) != 1 || memory.Items[0].ChannelID != f.scope.ChannelID || memory.Items[0].Issue != "" {
					t.Fatalf("安装后的权限或重放有误 %+v %v", replay, err)
				}
			} else {
				if !errors.Is(err, domain.Conflict) {
					t.Fatalf("中断后重试未阻止 %v", err)
				}
				for _, entry := range memory.Items {
					if entry.Issue != "conflict" || entry.ChannelID != "" {
						t.Fatalf("未安装的条目获得权限 %+v", entry)
					}
				}
			}
			history, err := restarted.BotDocumentVersions(f.ctx, id, doc.Kind, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			var combined strings.Builder
			for _, v := range history.Items {
				combined.WriteString(v.Content)
			}
			if !strings.Contains(combined.String(), in.Content) || stage == "late-write" && !strings.Contains(combined.String(), "晚到的原文") || stage == "replaced" && !strings.Contains(combined.String(), "较新的文件") {
				t.Fatal("冲突未保留全部原文")
			}
		})
	}
}

func TestBotMemorySimultaneousRequests(t *testing.T) {
	for _, same := range []bool{false, true} {
		f := newFixture(t)
		id := f.documentBot(t, "统计")
		base := f.readBotMemory(t, id)
		type receipt struct {
			memory domain.BotMemory
			err    error
		}
		ready := make(chan struct{})
		done := make(chan receipt, 2)
		for _, text := range []string{"首份", "另一份"} {
			go func() {
				<-ready
				content := text
				if same {
					content = "同一份"
				}
				memory, err := f.s.ApplyMemoryAction(f.ctx, id, domain.MemoryAction{BaseRevision: base.Revision, Action: "save", Content: content}, key(content))
				done <- receipt{memory, err}
			}()
		}
		close(ready)
		a, b := <-done, <-done
		if a.err != nil {
			a, b = b, a
		}
		if a.err != nil || same && (b.err != nil || !reflect.DeepEqual(a.memory, b.memory)) || !same && !errors.Is(b.err, domain.PreconditionFailed) {
			t.Fatalf("并发回执不符 %+v %+v", a, b)
		}
		if latest := f.readBotMemory(t, id); !reflect.DeepEqual(latest, a.memory) {
			t.Fatalf("保存被覆盖 %+v", latest)
		}
		versions, err := f.s.BotDocumentVersions(f.ctx, id, domain.MemoryDocument, domain.PageQuery{})
		if err != nil || len(versions.Items) != 2 {
			t.Fatalf("重试写入多次 %+v %v", versions, err)
		}
	}
}

func TestBotMemoryScopeValidationAndIsolation(t *testing.T) {
	f := newFixture(t)
	a, b := f.documentBot(t, "甲"), f.documentBot(t, "乙")
	base := f.readBotMemory(t, a)
	other, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "其他项目"}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	in := domain.MemoryAction{BaseRevision: base.Revision, Action: "save", Content: "私有汇总", ChannelID: f.scope.ChannelID}
	denied := func(want domain.Code) {
		t.Helper()
		if _, err := f.s.ApplyMemoryAction(f.ctx, a, in, key("denied")); !errors.Is(err, want) {
			t.Fatalf("未拒绝无效范围 %+v %v", in, err)
		}
	}
	denied(domain.Invalid)
	in.ProjectID = other.ID
	denied(domain.NotFound)
	in.ProjectID = f.scope.ProjectID
	saved := f.applyBotMemory(t, base, in, "scoped")
	otherMemory := f.readBotMemory(t, b)
	if len(otherMemory.Items) != 0 {
		t.Fatal("私有记忆进入其他 Bot")
	}
	if _, err := f.s.ApplyMemoryAction(f.ctx, b, domain.MemoryAction{BaseRevision: otherMemory.Revision, Action: "remove", ID: saved.Items[0].ID}, key("wrong-bot")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("其他 Bot 可删除记忆 %v", err)
	}
	copy := f.writeMemoryFile(t, f.readDocument(t, b, domain.MemoryDocument), f.readDocument(t, a, domain.MemoryDocument).Content)
	if len(copy.Items) != 1 || copy.Items[0].Issue != "conflict" || copy.Items[0].ProjectID != "" || copy.Items[0].ID == saved.Items[0].ID {
		t.Fatalf("其他 Bot 文件中的标记继承权限 %+v", copy)
	}
	archived := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archived}, key("archive-channel")); err != nil {
		t.Fatal(err)
	}
	in.BaseRevision = saved.Revision
	denied(domain.Conflict)
	removed := f.applyBotMemory(t, saved, domain.MemoryAction{Action: "remove", ID: saved.Items[0].ID}, "remove")
	if _, err := f.s.ApplyMemoryAction(f.ctx, a, domain.MemoryAction{BaseRevision: removed.Revision, Action: "undo"}, key("restore-archived")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("撤销恢复了已归档目标 %v", err)
	}
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive-project")); err != nil {
		t.Fatal(err)
	}
	in.BaseRevision, in.ChannelID = removed.Revision, ""
	denied(domain.Conflict)
	if latest := f.readBotMemory(t, a); !reflect.DeepEqual(latest, removed) {
		t.Fatalf("拒绝的请求修改了记忆 %+v", latest)
	}
}

func TestBotMemoryExactOccurrenceSwapAndHistoricalRestore(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "统计")
	doc := f.readDocument(t, id, domain.MemoryDocument)
	const body = "特殊计价方式"
	const duplicate = body + "\n\n" + body
	initial := f.writeMemoryFile(t, doc, duplicate)
	scoped := f.applyBotMemory(t, initial, domain.MemoryAction{Action: "save", ID: initial.Items[1].ID, Content: body, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}, "scope-second")
	current := f.readDocument(t, id, doc.Kind)
	if !strings.HasPrefix(current.Content, body+"\n\n<!--aw:m ") || scoped.Items[0].Issue != "conflict" || scoped.Items[1].Issue != "" {
		t.Fatalf("同文选区或待核对状态错误 %q %+v", current.Content, scoped)
	}
	undo := f.applyBotMemory(t, scoped, domain.MemoryAction{Action: "undo"}, "undo")
	if !reflect.DeepEqual(undo.Items, initial.Items) || f.readDocument(t, id, doc.Kind).Content != duplicate {
		t.Fatalf("撤销未恢复同文选区 %+v", undo)
	}
	other := f.applyBotMemory(t, undo, domain.MemoryAction{Action: "save", ID: undo.Items[0].ID, Content: "项目记法", ProjectID: f.scope.ProjectID}, "first")
	both := f.applyBotMemory(t, other, domain.MemoryAction{Action: "save", ID: other.Items[1].ID, Content: body, ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}, "second")
	original := f.readDocument(t, id, doc.Kind)
	swapped := strings.NewReplacer(string(both.Items[0].ID), string(both.Items[1].ID), string(both.Items[1].ID), string(both.Items[0].ID)).Replace(original.Content)
	review := f.writeMemoryFile(t, original, swapped)
	if review.Conflict || len(review.Items) != 2 || review.Items[0].Issue != "conflict" || review.Items[1].Issue != "conflict" {
		t.Fatalf("互换标记承袭授权 %+v", review)
	}
	removed := f.applyBotMemory(t, review, domain.MemoryAction{Action: "remove", ID: review.Items[0].ID}, "clear-one")
	removed = f.applyBotMemory(t, removed, domain.MemoryAction{Action: "remove", ID: removed.Items[0].ID}, "clear-all")
	for _, revision := range []string{original.Revision, initial.Revision} {
		restored, err := f.s.SaveBotDocument(f.ctx, id, doc.Kind, domain.BotDocumentInput{BaseRevision: removed.Revision, RestoreRevision: revision}, key(revision))
		if err != nil {
			t.Fatal(err)
		}
		removed = f.readBotMemory(t, id)
		if removed.Conflict || removed.Revision != restored.Revision || len(removed.Items) != 2 || removed.CanUndo {
			t.Fatalf("历史恢复结果有误 %+v", removed)
		}
		for _, item := range removed.Items {
			if item.Issue != "conflict" || item.Origin != "restore" || item.SourceRevision != restored.Revision {
				t.Fatalf("历史正文恢复了旧许可 %+v", item)
			}
		}
	}
}

func TestBotMemoryExistingR25FileAndDiskDeletion(t *testing.T) {
	f := newFixture(t)
	const bot domain.ID = "9ca5d796c3f94f5aacbc88d8eb3f4153"
	key := domain.BotDocumentKey{BotID: bot, Kind: domain.MemoryDocument}
	const original = "已有的原文<!--aw:meta 说明-->\r\n"
	path := filepath.Join(f.serviceConfig.DataDir, key.RelativePath())
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		if err != nil {
			return err
		}
		if err := tx.SaveBot(domain.Bot{ID: bot, WorkspaceID: w.ID, Name: "已有编辑"}); err != nil {
			return err
		}
		return tx.InsertDocumentVersion(domain.BotDocument{BotDocumentKey: key, Revision: "existing", ParentRevision: "earlier", Origin: domain.DocumentEditor, UpdatedAt: time.Now().UTC(), Content: original})
	})
	if err != nil {
		t.Fatal(err)
	}
	got := f.readBotMemory(t, bot)
	if got.Conflict || len(got.Items) != 1 || got.Items[0].SourceRevision != "existing" || got.Items[0].Origin != "editor" || got.Items[0].Content != strings.TrimSpace(original) {
		t.Fatalf("未保留既有来源 %+v", got)
	}
	saved := f.applyBotMemory(t, got, domain.MemoryAction{Action: "save", ID: got.Items[0].ID, Content: got.Items[0].Content, ProjectID: f.scope.ProjectID}, "scope")
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	if err := os.Remove(doc.Path); err != nil {
		t.Fatal(err)
	}
	empty := f.readBotMemory(t, bot)
	if len(empty.Items) != 0 || empty.Revision == saved.Revision || empty.CanUndo {
		t.Fatalf("删除后仍可用 %+v", empty)
	}
	replayed := f.writeMemoryFile(t, doc, doc.Content)
	if len(replayed.Items) != 1 || replayed.Items[0].Issue != "conflict" || replayed.Items[0].ProjectID != f.scope.ProjectID || replayed.Items[0].ID == saved.Items[0].ID {
		t.Fatalf("重放删除的文件复活了许可 %+v", replayed)
	}
}

func TestBotMemoryScopePreservesMixedNewlines(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "校对")
	first := f.applyBotMemory(t, f.readBotMemory(t, id), domain.MemoryAction{Action: "save", Content: "标题\n\n页码", ProjectID: f.scope.ProjectID}, "scope")
	doc := f.readDocument(t, id, domain.MemoryDocument)
	const suffix = "\r\n\r\n其他原文  \r\n"
	mixed := f.writeMemoryFile(t, doc, doc.Content+suffix)
	if !reflect.DeepEqual(mixed.Items[0], first.Items[0]) {
		t.Fatalf("增加无关段落改变了原条目 %+v", mixed)
	}
	f.applyBotMemory(t, mixed, domain.MemoryAction{Action: "save", ID: mixed.Items[0].ID, Content: "标题\n\n页码", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}, "narrow")
	if data, err := os.ReadFile(doc.Path); err != nil || string(data) != doc.Content+suffix {
		t.Fatalf("仅调整范围改变了文件换行 %q %v", data, err)
	}
}

func TestBotMemoryNarrowerScopeAlsoChecksManagedCopies(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "校对")
	all := f.applyBotMemory(t, f.readBotMemory(t, id), domain.MemoryAction{Action: "save", Content: "资料摘要\n\n内部合同金额"}, "all")
	limit := domain.MemoryAction{Action: "save", Content: "内部合同金额", ProjectID: f.scope.ProjectID}
	scoped := f.applyBotMemory(t, all, limit, "project")
	if scoped.Items[0].Issue != "conflict" || scoped.Items[1].Issue != "" {
		t.Fatalf("旧有较宽副本仍可跨项目使用 %+v", scoped)
	}
	same := f.applyBotMemory(t, scoped, limit, "same-scope")
	if same.Items[1].Issue != "" || same.Items[2].Issue != "" {
		t.Fatalf("相同范围被误判为扩大权限 %+v", same)
	}
	expired := time.Now().UTC().Add(-time.Hour)
	limit.ID, limit.ExpiresAt = same.Items[2].ID, &expired
	limited := f.applyBotMemory(t, same, limit, "limit")
	if limited.Items[1].Issue != "conflict" || limited.Items[2].Issue != "expired" {
		t.Fatalf("无期限副本绕过了到期设置 %+v", limited)
	}
	copy := f.applyBotMemory(t, limited, domain.MemoryAction{Action: "save", Content: "内部合同金额"}, "global")
	if item := copy.Items[3]; item.Issue != "conflict" || item.ProjectID != "" || item.ExpiresAt != nil {
		t.Fatalf("新提交的范围被静默改写 %+v", item)
	}
}
