package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func (f fixture) documentBot(t *testing.T, name string) domain.ID {
	t.Helper()
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: name, Role: "校对", ProviderID: "test"}, key("bot-"+name))
	if err != nil {
		t.Fatal(err)
	}
	return bot.ID
}

func (f fixture) readDocument(t *testing.T, id domain.ID, kind domain.BotDocumentKind) domain.BotDocument {
	t.Helper()
	doc, err := f.s.BotDocument(f.ctx, id, kind)
	if err != nil {
		t.Fatalf("读取 %s 失败 %v", kind, err)
	}
	return doc
}

func (f fixture) saveDocument(t *testing.T, id domain.ID, base domain.BotDocument, content, request string) domain.BotDocument {
	t.Helper()
	result, err := f.s.SaveBotDocument(f.ctx, id, base.Kind, domain.BotDocumentInput{BaseRevision: base.Revision, Content: &content}, key(request))
	if err != nil || result.Content != content || result.Conflict || result.Revision == base.Revision {
		t.Fatalf("保存文档失败 %+v %v", result, err)
	}
	return result
}

func TestBotDocumentWorkspaceAndBotIsolation(t *testing.T) {
	f := newFixture(t)
	a, b := f.documentBot(t, "甲"), f.documentBot(t, "乙")
	for _, path := range []string{"user/USER.md", "bots/" + string(a) + "/SOUL.md", "bots/" + string(b) + "/MEMORY.md"} {
		name := filepath.Join(f.serviceConfig.DataDir, path)
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("未创建私有文件 %s %v", path, err)
		}
		if info, err := os.Stat(filepath.Dir(name)); err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("非私有目录 %s %v", path, err)
		}
	}
	user := f.saveDocument(t, a, f.readDocument(t, a, domain.UserDocument), "每周五发周报", "user")
	if other := f.readDocument(t, b, domain.UserDocument); other.BotID != "" || other.Content != user.Content || other.Revision != user.Revision || other.Path != user.Path {
		t.Fatalf("工作区用户文档未共享 %+v", other)
	}
	soul := f.saveDocument(t, a, f.readDocument(t, a, domain.SoulDocument), "甲的设定", "soul")
	for _, target := range []domain.BotDocument{f.readDocument(t, a, domain.MemoryDocument), f.readDocument(t, b, domain.SoulDocument)} {
		if target.Content != "" || target.Path == soul.Path {
			t.Fatal("文档间数据泄露")
		}
		if _, err := f.s.SaveBotDocument(f.ctx, target.BotID, target.Kind, domain.BotDocumentInput{BaseRevision: target.Revision, RestoreRevision: soul.Revision}, key("cross")); !errors.Is(err, domain.NotFound) {
			t.Fatalf("跨文档恢复 %v", err)
		}
	}
	if _, err := f.s.BotDocument(f.ctx, "not-a-bot", domain.UserDocument); !errors.Is(err, domain.NotFound) {
		t.Fatalf("未知 Bot 可以访问个人资料 %v", err)
	}
}

func TestBotDocumentConcurrentEditors(t *testing.T) {
	f := newFixture(t)
	a, b := f.documentBot(t, "甲"), f.documentBot(t, "乙")
	base := f.readDocument(t, a, domain.UserDocument)
	type result struct {
		doc domain.BotDocument
		err error
	}
	for _, sameKey := range []bool{false, true} {
		start := make(chan struct{})
		results := make(chan result, 2)
		for _, id := range []domain.ID{a, b} {
			go func() {
				<-start
				content := string(id)
				if sameKey {
					content = "同一请求"
				}
				doc, err := f.s.SaveBotDocument(f.ctx, id, domain.UserDocument, domain.BotDocumentInput{BaseRevision: base.Revision, Content: &content}, key(content))
				results <- result{doc, err}
			}()
		}
		close(start)
		first, second := <-results, <-results
		if first.err != nil {
			first, second = second, first
		}
		if first.err != nil || (!sameKey && !errors.Is(second.err, domain.PreconditionFailed)) || (sameKey && (second.err != nil || second.doc.Revision != first.doc.Revision)) {
			t.Fatalf("并发保存结果不符 %+v %+v", first, second)
		}
		base = f.readDocument(t, a, domain.UserDocument)
		if base.Content != first.doc.Content || base.Revision != first.doc.Revision {
			t.Fatal("并发请求覆盖成功回执")
		}
	}
	versions, err := f.s.BotDocumentVersions(f.ctx, a, domain.UserDocument, domain.PageQuery{})
	if err != nil || len(versions.Items) != 3 {
		t.Fatalf("重复记录版本 %+v %v", versions, err)
	}
}

func TestBotDocumentExternalReplacementAndDeletion(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "甲")
	base := f.saveDocument(t, id, f.readDocument(t, id, domain.MemoryDocument), "相同正文", "base")
	replacement := base.Path + ".new"
	if err := os.WriteFile(replacement, []byte(base.Content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, base.Path); err != nil {
		t.Fatal(err)
	}
	next := f.readDocument(t, id, base.Kind)
	if next.Origin != domain.DocumentDisk || next.Revision == base.Revision || next.Content != base.Content {
		t.Fatalf("未识别同内容另存 %+v", next)
	}
	if err := os.Remove(base.Path); err != nil {
		t.Fatal(err)
	}
	missing := f.readDocument(t, id, base.Kind)
	if !missing.Missing || missing.Content != "" || missing.Origin != domain.DocumentDisk {
		t.Fatalf("外部删除未记录 %+v", missing)
	}
	empty := f.saveDocument(t, id, missing, "", "empty")
	if empty.Missing {
		t.Fatal("空文件被标为已删除")
	}
	deleted, err := f.s.SaveBotDocument(f.ctx, id, base.Kind, domain.BotDocumentInput{BaseRevision: empty.Revision, RestoreRevision: missing.Revision}, key("delete"))
	if err != nil || !deleted.Missing || deleted.Origin != domain.DocumentRestore || deleted.Revision == missing.Revision {
		t.Fatalf("恢复删除版本失败 %+v %v", deleted, err)
	}
	if _, err := os.Stat(base.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("恢复删除版本后文件仍在")
	}
	if err := os.WriteFile(base.Path, []byte("外部创建"), 0600); err != nil {
		t.Fatal(err)
	}
	disk := f.readDocument(t, id, base.Kind)
	if disk.Missing || disk.Content != "外部创建" || disk.Origin != domain.DocumentDisk {
		t.Fatalf("外部重建未记录 %+v", disk)
	}
}

func TestBotDocumentLateWriteAndConflictResolution(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "甲")
	base := f.readDocument(t, id, domain.MemoryDocument)
	fd, err := os.OpenFile(base.Path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	saved := f.saveDocument(t, id, base, "界面修改", "edit")
	if _, err := fd.WriteString("旧句柄迟写"); err != nil {
		t.Fatal(err)
	}
	if err := fd.Sync(); err != nil {
		t.Fatal(err)
	}
	current := f.readDocument(t, id, base.Kind)
	if !current.Conflict || current.Content != saved.Content || current.Revision == saved.Revision {
		t.Fatalf("迟写未提示 %+v", current)
	}
	versions, err := f.s.BotDocumentVersions(f.ctx, id, base.Kind, domain.PageQuery{})
	if err != nil || len(versions.Items) != 4 {
		t.Fatalf("历史不符 %+v %v", versions, err)
	}
	i := slices.IndexFunc(versions.Items, func(doc domain.BotDocument) bool {
		return doc.Content == "旧句柄迟写" && doc.Origin == domain.DocumentConflict
	})
	if i < 0 {
		t.Fatal("历史未保留迟写正文")
	}
	restore := domain.BotDocumentInput{BaseRevision: current.Revision, RestoreRevision: versions.Items[i].Revision}
	if _, err := f.s.SaveBotDocument(f.ctx, id, base.Kind, restore, key("unsafe")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("没有确认就解除了冲突 %v", err)
	}
	restore.ResolveConflict = true
	resolved, err := f.s.SaveBotDocument(f.ctx, id, base.Kind, restore, key("resolve"))
	if err != nil || resolved.Conflict || resolved.Content != "旧句柄迟写" || resolved.Origin != domain.DocumentRestore {
		t.Fatalf("选择迟写版本失败 %+v %v", resolved, err)
	}
	if raw, err := os.ReadFile(base.Path); err != nil || string(raw) != "旧句柄迟写" {
		t.Fatalf("迟写版本未落盘 %q %v", raw, err)
	}
	if read := f.readDocument(t, id, base.Kind); read.Revision != resolved.Revision || read.Conflict {
		t.Fatal("已处理的迟写反复产生冲突")
	}
}

func TestBotDocumentRejectsUnsafeFiles(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "甲")
	base := f.readDocument(t, id, domain.MemoryDocument)
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, []byte("不可读取"), 0600); err != nil {
		t.Fatal(err)
	}
	unsafe := func(want domain.Code) {
		t.Helper()
		if doc, err := f.s.BotDocument(f.ctx, id, base.Kind); !errors.Is(err, want) || doc.Content != "" {
			t.Fatalf("读取未拒绝 %+v %v", doc, err)
		}
		if _, err := f.s.SaveBotDocument(f.ctx, id, base.Kind, domain.BotDocumentInput{BaseRevision: base.Revision, Content: &base.Content}, key("unsafe")); !errors.Is(err, want) {
			t.Fatalf("写入未拒绝 %v", err)
		}
	}
	for _, data := range []string{strings.Repeat("x", 65537), "\xff", "\x00"} {
		if err := os.WriteFile(base.Path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		unsafe(domain.Invalid)
	}
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := os.Remove(base.Path); err != nil {
			t.Fatal(err)
		}
		if err := link(target, base.Path); err != nil {
			t.Fatal(err)
		}
		unsafe(domain.Forbidden)
	}
	dir := filepath.Dir(base.Path)
	if err := os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(target), dir); err != nil {
		t.Fatal(err)
	}
	unsafe(domain.Forbidden)
	if data, err := os.ReadFile(target); err != nil || string(data) != "不可读取" {
		t.Fatal("链接目标被修改")
	}
}

func (f fixture) existingDocumentProject(t *testing.T, path string) {
	t.Helper()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		project, err := tx.Project(f.scope.ProjectID)
		if err != nil {
			return err
		}
		project.ID, project.Name = "existing", "已有项目"
		project.RootPath, project.RootResourceKey = path, "existing-root"
		return tx.InsertProject(project)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBotDocumentRejectsProjectOverlap(t *testing.T) {
	f := newFixture(t)
	root := filepath.Dir(f.serviceConfig.DataDir)
	if _, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "上级目录", RootPath: root}, key("contains")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("不应允许新注册的项目包含工作区目录 %v", err)
	}
	f.existingDocumentProject(t, root)
	id := f.documentBot(t, "甲")
	if doc, err := f.s.BotDocument(f.ctx, id, domain.UserDocument); !errors.Is(err, domain.Forbidden) || doc.Content != "" {
		t.Fatalf("项目中读写私密文档 %+v %v", doc, err)
	}
	if _, err := os.Stat(filepath.Join(f.serviceConfig.DataDir, "user", "USER.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("在项目内创建了私密文档")
	}
}

type interruptedDocumentStore struct {
	domain.Store
	at     string
	inject func()
}

type interruptedDocumentTx struct {
	domain.Transaction
	fault *interruptedDocumentStore
}

func (s *interruptedDocumentStore) Update(ctx context.Context, change func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error { return change(interruptedDocumentTx{tx, s}) })
}

func (tx interruptedDocumentTx) SaveDocumentWrite(key domain.BotDocumentKey, write domain.DocumentWrite) error {
	if write.Candidate != nil {
		if tx.fault.at == "before" {
			return domain.Unavailable
		}
		if tx.fault.inject != nil {
			tx.fault.inject()
		}
	}
	return tx.Transaction.SaveDocumentWrite(key, write)
}

func (tx interruptedDocumentTx) FinishDocumentWrite(key domain.BotDocumentKey, operation domain.ID) error {
	if tx.fault.at == "after" {
		return domain.Unavailable
	}
	return tx.Transaction.FinishDocumentWrite(key, operation)
}

func TestBotDocumentRechecksExternalEditsBeforeExchange(t *testing.T) {
	for _, kind := range []string{"另存", "原地写", "删除"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			id := f.documentBot(t, "甲")
			base := f.readDocument(t, id, domain.SoulDocument)
			inject := func() {
				switch kind {
				case "另存":
					if err := os.WriteFile(base.Path+".tmp", []byte("外部"), 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(base.Path+".tmp", base.Path); err != nil {
						t.Fatal(err)
					}
				case "原地写":
					if err := os.WriteFile(base.Path, []byte("外部"), 0600); err != nil {
						t.Fatal(err)
					}
				case "删除":
					if err := os.Remove(base.Path); err != nil {
						t.Fatal(err)
					}
				}
			}
			s, err := platform.New(f.serviceConfig, &interruptedDocumentStore{Store: f.db, inject: inject}, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			content := "并发草稿"
			if _, err := s.SaveBotDocument(f.ctx, id, base.Kind, domain.BotDocumentInput{BaseRevision: base.Revision, Content: &content}, key("race")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("未拒绝并发修改 %v", err)
			}
			current := f.readDocument(t, id, base.Kind)
			if !current.Conflict || (kind == "删除" && !current.Missing) || (kind != "删除" && current.Content != "外部") {
				t.Fatalf("磁盘修改未保留 %+v", current)
			}
			versions, err := s.BotDocumentVersions(f.ctx, id, base.Kind, domain.PageQuery{})
			if err != nil || !slices.ContainsFunc(versions.Items, func(d domain.BotDocument) bool { return d.Content == content && d.Origin == domain.DocumentConflict }) {
				t.Fatalf("未保留并发草稿 %+v %v", versions, err)
			}
		})
	}
}

func TestBotDocumentRestartReconcilesBothFiles(t *testing.T) {
	for _, scenario := range []string{"before", "after", "same-bytes", "late-write", "third-writer"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			id := f.documentBot(t, "甲")
			base := f.saveDocument(t, id, f.readDocument(t, id, domain.MemoryDocument), "原始", "base")
			held, err := os.OpenFile(base.Path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			at := "after"
			if scenario == "before" {
				at = "before"
			}
			s, err := platform.New(f.serviceConfig, &interruptedDocumentStore{Store: f.db, at: at}, f.executor)
			if err != nil {
				t.Fatal(err)
			}
			content := "界面草稿"
			in := domain.BotDocumentInput{BaseRevision: base.Revision, Content: &content}
			if _, err := s.SaveBotDocument(f.ctx, id, base.Kind, in, key("crash")); !errors.Is(err, domain.Unavailable) {
				t.Fatalf("故障未触发 %v", err)
			}
			if err := errors.Join(s.Close(), f.s.Close(), f.db.Close()); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "late-write":
				if _, err := held.WriteString("迟写"); err != nil {
					t.Fatal(err)
				}
			case "same-bytes":
				info, err := held.Stat()
				if err != nil {
					t.Fatal(err)
				}
				entries, err := os.ReadDir(filepath.Dir(base.Path))
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, entry := range entries {
					other, err := entry.Info()
					if err != nil {
						t.Fatal(err)
					}
					if os.SameFile(other, info) {
						path := filepath.Join(filepath.Dir(base.Path), entry.Name())
						if err := os.WriteFile(path+".new", []byte(base.Content), 0600); err != nil {
							t.Fatal(err)
						}
						if err := os.Rename(path+".new", path); err != nil {
							t.Fatal(err)
						}
						found = true
					}
				}
				if !found {
					t.Fatal("换出的旧文件已丢失")
				}
			case "third-writer":
				if err := os.WriteFile(base.Path, []byte("下一次修改"), 0600); err != nil {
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
			current, err := restarted.BotDocument(f.ctx, id, base.Kind)
			want := content
			if scenario == "before" {
				want = base.Content
			}
			if scenario == "third-writer" {
				want = "下一次修改"
			}
			if err != nil || current.Content != want || current.Conflict != (scenario != "after") {
				t.Fatalf("恢复结果 %+v %v", current, err)
			}
			replayed, err := restarted.SaveBotDocument(f.ctx, id, base.Kind, in, key("crash"))
			if current.Conflict && !errors.Is(err, domain.Conflict) || !current.Conflict && (err != nil || replayed.Revision != current.Revision) {
				t.Fatalf("重试结果错误 %+v %v", replayed, err)
			}
			history, err := restarted.BotDocumentVersions(f.ctx, id, base.Kind, domain.PageQuery{})
			if err != nil || !slices.ContainsFunc(history.Items, func(d domain.BotDocument) bool { return d.Content == content }) || history.Items[0].Revision != current.Revision {
				t.Fatalf("草稿丢失或重试重复记账 %+v %v", history, err)
			}
			if scenario == "late-write" && !slices.ContainsFunc(history.Items, func(d domain.BotDocument) bool { return d.Content == "迟写" && d.Origin == domain.DocumentConflict }) {
				t.Fatal("恢复未记录旧句柄迟写")
			}
		})
	}
}

func TestBotDocumentRejectsLaterProjectRegistration(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "甲")
	doc := f.readDocument(t, id, domain.SoulDocument)
	alias := filepath.Join(t.TempDir(), "链接")
	if err := os.Symlink(filepath.Dir(doc.Path), alias); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(filepath.Dir(doc.Path), "子目录")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Dir(f.serviceConfig.DataDir), f.serviceConfig.DataDir, filepath.Dir(doc.Path), child, alias} {
		_, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "重叠", RootPath: path}, key("overlap"))
		if !errors.Is(err, domain.Forbidden) {
			t.Fatalf("允许注册私密文档目录 %q %v", path, err)
		}
	}
	if _, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "普通项目", RootPath: t.TempDir()}, key("ordinary")); err != nil {
		t.Fatal(err)
	}
	if got := f.readDocument(t, id, domain.SoulDocument); got.Revision != doc.Revision {
		t.Fatal("项目注册影响已有文档")
	}
}

func TestBotDocumentRejectsRemotePrivateMapping(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "甲")
	doc := f.readDocument(t, id, domain.UserDocument)
	const remote domain.ExecutionNodeID = "remote"
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.InsertExecutionNode(remote) }); err != nil {
		t.Fatal(err)
	}
	cfg := f.serviceConfig
	normal, resolve := nodeBehaviorRoot(t)
	private := filepath.Dir(doc.Path)
	physical := normal
	cfg.ExecutionNodes = []platform.ExecutionNode{{ID: remote, Transport: f.executor, ResolveRoot: func(path string) (platform.NodeRoot, error) {
		root, err := resolve(path)
		if err != nil {
			return root, err
		}
		root.LocalPath = physical
		root.Identity, err = os.Stat(physical)
		return root, err
	}}}
	s, err := platform.New(cfg, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := nodeBehaviorProject(t, f.db, s, remote, "remote-doc", "远程项目")
	if _, err := s.ReferenceFiles(f.ctx, p.scope, "", ""); err != nil {
		t.Fatalf("普通远程项目无法引用文件 %v", err)
	}
	physical = private
	if refs, err := s.ReferenceFiles(f.ctx, p.scope, "", ""); !errors.Is(err, domain.PreconditionFailed) || len(refs.Items) != 0 {
		t.Fatalf("远程映射暴露用户文档 %+v %v", refs, err)
	}
}

func TestBotDocumentStartupPreservesExistingFiles(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.serviceConfig.DataDir, "user")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "USER.md")
	if err := os.WriteFile(path, []byte("已有偏好\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const id domain.ID = "1234567890abcdef1234567890abcdef"
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		w, err := tx.Workspace()
		if err != nil {
			return err
		}
		return tx.SaveBot(domain.Bot{ID: id, Name: "已有 Bot", WorkspaceID: w.ID})
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, err := os.Stat(filepath.Join(f.serviceConfig.DataDir, "bots", string(id), "MEMORY.md"))
		return err == nil
	})
	if user := f.readDocument(t, id, domain.UserDocument); user.Origin != domain.DocumentDisk || user.Content != "已有偏好\r\n" {
		t.Fatalf("启动覆盖已有文档 %+v", user)
	}
}

func TestBotDocumentProjectCaseAliases(t *testing.T) {
	for _, order := range []string{"before", "after"} {
		t.Run(order, func(t *testing.T) {
			f := newFixture(t)
			data := f.serviceConfig.DataDir
			alias := filepath.Join(filepath.Dir(data), "DATA")
			if err := os.Mkdir(alias, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				t.Fatal(err)
			}
			base, err := os.Stat(data)
			if err != nil {
				t.Fatal(err)
			}
			other, err := os.Stat(alias)
			if err != nil {
				t.Fatal(err)
			}
			same := os.SameFile(base, other)
			register := func(path string) error {
				_, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "大小写别名", RootPath: path}, key("alias"))
				return err
			}
			if order == "before" {
				f.existingDocumentProject(t, alias)
				id := f.documentBot(t, "甲")
				doc, err := f.s.BotDocument(f.ctx, id, domain.UserDocument)
				if same && !errors.Is(err, domain.Forbidden) || !same && err != nil {
					t.Fatalf("先注册项目后创建私密文档，目录相同 %v，结果 %+v %v", same, doc, err)
				}
				if _, err := os.Stat(filepath.Join(data, "user", "USER.md")); same && !errors.Is(err, os.ErrNotExist) {
					t.Fatal("在项目别名下写入用户文档")
				}
				return
			}
			id := f.documentBot(t, "甲")
			if !same {
				if err := register(alias); err != nil {
					t.Fatalf("大小写不同的独立目录被拒绝 %v", err)
				}
				return
			}
			child := filepath.Join(alias, "BOTS", string(id), "child")
			if err := os.Mkdir(child, 0700); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{alias, filepath.Join(data, "USER"), child} {
				if err := register(path); !errors.Is(err, domain.Forbidden) {
					t.Errorf("未拒绝私密目录别名 %s %v", path, err)
				}
			}
		})
	}
}

func TestBotDocumentInvalidLateWriteKeepsCurrentAndHistory(t *testing.T) {
	f := newFixture(t)
	id := f.documentBot(t, "校对")
	base := f.readDocument(t, id, domain.MemoryDocument)
	writer, err := os.OpenFile(base.Path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	saved := f.saveDocument(t, id, base, "已保存的记忆", "save")
	if _, err := writer.WriteString(strings.Repeat("x", domain.MaxBotDocumentBytes+1)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	current := f.readDocument(t, id, base.Kind)
	if current.Revision != saved.Revision || current.Content != saved.Content || current.InvalidBackup == "" || current.InvalidBackup == base.Path {
		t.Fatalf("旧文件超限不应阻止读取主文件 %+v", current)
	}
	if info, err := os.Stat(current.InvalidBackup); err != nil || info.Size() != domain.MaxBotDocumentBytes+1 {
		t.Fatalf("旧文件副本未原样保留 %v", err)
	}
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	reopened, err := service.BotDocument(f.ctx, id, base.Kind)
	if err != nil || reopened.Content != saved.Content || reopened.InvalidBackup != current.InvalidBackup {
		t.Fatalf("重启后副本提示或正文丢失 %+v %v", reopened, err)
	}
	history, err := service.BotDocumentVersions(f.ctx, id, base.Kind, domain.PageQuery{})
	if err != nil || len(history.Items) != 2 {
		t.Fatalf("旧文件超限影响版本历史 %v", err)
	}
	if err := os.WriteFile(current.InvalidBackup, []byte("已修正的迟写"), 0600); err != nil {
		t.Fatal(err)
	}
	repaired, err := service.BotDocument(f.ctx, id, base.Kind)
	if err != nil || repaired.InvalidBackup != "" || !repaired.Conflict || repaired.Content != saved.Content {
		t.Fatalf("修正副本后未提示核对 %+v %v", repaired, err)
	}
	history, err = service.BotDocumentVersions(f.ctx, id, base.Kind, domain.PageQuery{})
	if err != nil || !slices.ContainsFunc(history.Items, func(d domain.BotDocument) bool {
		return d.Origin == domain.DocumentConflict && d.Content == "已修正的迟写"
	}) {
		t.Fatalf("未保留修正的副本 %v", err)
	}
}
