package platform

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type botDocument struct {
	service *Service
	key     domain.BotDocumentKey
	disk    *workspacefs.BotDocument
}

var (
	documentChanged  = domain.Problem{Code: domain.PreconditionFailed, Message: "文档已修改，请对照最新内容后再保存"}
	documentConflict = domain.Problem{Code: domain.Conflict, Message: "文档有并发修改，请在版本历史中核对保留的内容，再选择要保存的版本"}
	documentOverlap  = domain.Problem{Code: domain.Forbidden, Message: "私密文档与本机项目目录重叠，请将工作区数据与项目分开存放"}
)

func documentDirectoriesOverlap(a, b string) bool {
	if containsPath(a, b) || containsPath(b, a) {
		return true
	}
	depth := strings.Count(a, "/") - strings.Count(b, "/")
	if depth < 0 {
		a, b, depth = b, a, -depth
	}
	for range depth {
		a = filepath.Dir(a)
	}
	left, err := os.Lstat(a)
	if err != nil || !left.IsDir() {
		return false
	}
	right, err := os.Lstat(b)
	return err == nil && right.IsDir() && os.SameFile(left, right)
}

func (s *Service) resolveProjectDirectory(node *executionNode, path string) (NodeRoot, error) {
	root, err := node.ResolveRoot(path)
	if err != nil {
		return root, err
	}
	local := root.LocalPath
	if node.ID != s.defaultNode {
		if canonical, err := filepath.EvalSymlinks(local); err == nil {
			local = canonical
		}
	}
	for _, name := range []string{"user", "bots"} {
		private := filepath.Join(s.cfg.DataDir, name)
		if documentDirectoriesOverlap(local, private) {
			if _, err := os.Lstat(private); !errors.Is(err, os.ErrNotExist) {
				return NodeRoot{}, documentOverlap
			}
		}
	}
	return root, nil
}

func documentError(err error) error {
	switch {
	case err == nil || errors.Is(err, domain.Invalid):
		return err
	case errors.Is(err, workspacefs.ErrConflict):
		return domain.Problem{Code: domain.Conflict, Message: "文档正在修改，请保留草稿并重新读取"}
	case errors.Is(err, workspacefs.ErrStage), errors.Is(err, workspacefs.ErrRootChanged), errors.Is(err, workspacefs.ErrNotDirectory):
		return domain.Problem{Code: domain.Forbidden, Message: "文档仅支持私有目录中的普通文件，请核对目录权限、符号链接和硬链接"}
	default:
		return domain.Problem{Code: domain.Unavailable, Message: "无法核对文档，请保留草稿并检查磁盘和访问权限"}
	}
}

func (s *Service) initializeBotDocuments(ctx context.Context) {
	q := domain.PageQuery{Limit: 200}
	for ctx.Err() == nil {
		page, err := s.Bots(ctx, q)
		if err != nil {
			slog.Warn("启动时未能读取 Bot 列表，打开文档时将重新核对")
			return
		}
		s.ensureBotDocuments(ctx, page.Items, q.Before == "")
		if page.NextCursor == "" {
			return
		}
		q.Before = page.NextCursor
	}
}

func (s *Service) ensureBotDocuments(ctx context.Context, bots []domain.Bot, includeUser bool) {
	if len(bots) == 0 {
		return
	}
	roots, err := s.openDocumentRoots(ctx)
	if err != nil {
		slog.Warn("未能核对私密文档位置，打开时将重试")
		return
	}
	defer roots.data.Close()
	for i, bot := range bots {
		for _, kind := range []domain.BotDocumentKind{domain.UserDocument, domain.SoulDocument, domain.MemoryDocument} {
			if ctx.Err() != nil {
				return
			}
			if kind == domain.UserDocument && (!includeUser || i > 0) {
				continue
			}
			if _, err := s.accessDocument(ctx, bot.ID, kind, roots, nil); err != nil {
				slog.Warn("未能初始化 Bot 文档，打开时将重新核对", "kind", kind)
			}
		}
	}
}

type documentRoots struct {
	data     *workspacefs.Root
	projects []string
}

func (s *Service) openDocumentRoots(ctx context.Context) (documentRoots, error) {
	projects, err := view(ctx, s, func(r domain.Reader) ([]string, error) {
		var roots []string
		q := domain.PageQuery{Limit: 200}
		for {
			page, err := r.Projects(q)
			if err != nil {
				return nil, err
			}
			for _, project := range page.Items {
				if project.NodeID == s.defaultNode && project.RootPath != "" && documentDirectoriesOverlap(project.RootPath, s.cfg.DataDir) {
					roots = append(roots, project.RootPath)
				}
			}
			if page.NextCursor == "" {
				return roots, nil
			}
			q.Before = page.NextCursor
		}
	})
	if err != nil {
		return documentRoots{}, err
	}
	root, err := workspacefs.Open(s.cfg.DataDir, s.dataIdentity)
	if err != nil {
		return documentRoots{}, documentError(err)
	}
	return documentRoots{data: root, projects: projects}, nil
}

type documentEdit func(botDocument, domain.BotDocument) (domain.BotDocument, error)

func (s *Service) withBotDocument(ctx context.Context, id domain.ID, kind domain.BotDocumentKind, edit documentEdit) (domain.BotDocument, error) {
	if _, err := s.Bot(ctx, id); err != nil {
		return domain.BotDocument{}, err
	}
	roots, err := s.openDocumentRoots(ctx)
	if err != nil {
		return domain.BotDocument{}, err
	}
	defer roots.data.Close()
	return s.accessDocument(ctx, id, kind, roots, edit)
}

func (s *Service) lockDocument(key domain.BotDocumentKey, roots documentRoots, create bool) (botDocument, func(), error) {
	if key.RelativePath() == "" {
		return botDocument{}, nil, domain.Invalid
	}
	dir := filepath.Dir(filepath.Join(s.cfg.DataDir, key.RelativePath()))
	for _, root := range roots.projects {
		if documentDirectoriesOverlap(root, dir) {
			return botDocument{}, nil, documentOverlap
		}
	}
	release := s.guardFiles("documents:" + dir)
	open := roots.data.OpenExistingBotDocument
	if create {
		open = roots.data.OpenBotDocument
	}
	disk, err := open(key)
	if err != nil {
		release()
		return botDocument{}, nil, documentError(err)
	}
	return botDocument{service: s, key: key, disk: disk}, func() {
		disk.Close()
		release()
	}, nil
}

func (s *Service) accessDocument(ctx context.Context, id domain.ID, kind domain.BotDocumentKind, roots documentRoots, edit documentEdit) (domain.BotDocument, error) {
	key := domain.BotDocumentKey{BotID: id, Kind: kind}
	if kind == domain.UserDocument {
		key.BotID = ""
	}
	doc, release, err := s.lockDocument(key, roots, true)
	if err != nil {
		return domain.BotDocument{}, err
	}
	defer release()
	current, err := doc.reconcile(ctx)
	var invalidBackup string
	if cursor, ok := s.documentScans.Load(key); ok {
		if issue := cursor.(documentScan).invalid; issue != "" {
			invalidBackup = doc.disk.BackupPath(issue)
		}
	}
	if err == nil && edit != nil {
		current.InvalidBackup = invalidBackup
		current, err = edit(doc, current)
	}
	if err != nil {
		return domain.BotDocument{}, err
	}
	current.Path, current.InvalidBackup = doc.disk.Path, invalidBackup
	return current, nil
}

func (s *Service) BotDocument(ctx context.Context, id domain.ID, kind domain.BotDocumentKind) (domain.BotDocument, error) {
	return s.withBotDocument(ctx, id, kind, nil)
}

func (s *Service) BotDocumentVersions(ctx context.Context, id domain.ID, kind domain.BotDocumentKind, q domain.PageQuery) (domain.Page[domain.BotDocument], error) {
	current, err := s.BotDocument(ctx, id, kind)
	if err != nil {
		return domain.Page[domain.BotDocument]{}, err
	}
	page, err := view(ctx, s, func(r domain.Reader) (domain.Page[domain.BotDocument], error) {
		return r.BotDocumentVersions(current.BotDocumentKey, q)
	})
	for i := range page.Items {
		page.Items[i].Path = current.Path
	}
	return page, err
}

func (d botDocument) version(parent string, source domain.BotDocumentOrigin, snap workspacefs.DocumentSnapshot, conflict bool) domain.BotDocument {
	return domain.BotDocument{
		BotDocumentKey: d.key, Revision: string(newID()), ParentRevision: parent, Origin: source,
		Content: snap.Content, File: snap.File, Missing: snap.File.Identity == "", Conflict: conflict, UpdatedAt: now(),
	}
}

const documentScanBatch = 16

type documentScan struct {
	before  int64
	invalid domain.ID
}

func (d botDocument) reconcile(ctx context.Context) (domain.BotDocument, error) {
	var current domain.BotDocument
	var pending *domain.DocumentWrite
	var backups []domain.DocumentBackup
	var initializeMemory bool
	cursor, _ := d.service.documentScans.Load(d.key)
	scan, _ := cursor.(documentScan)
	err := d.service.read(ctx, func(r domain.Reader) error {
		var err error
		current, err = r.BotDocumentVersion(d.key, "")
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if current.Revision != "" && d.key.Kind == domain.MemoryDocument {
			indexed, err := r.MemoryIndexed(d.key.BotID)
			if err != nil {
				return err
			}
			initializeMemory = !indexed
		}
		pending, err = r.PendingDocumentWrite(d.key)
		if err != nil {
			return err
		}
		backups, err = r.DocumentBackups(d.key, scan.before, documentScanBatch)
		return err
	})
	if err != nil {
		return current, err
	}
	if initializeMemory {
		if err := d.service.db.Update(ctx, func(tx domain.Transaction) error {
			original := current
			original.ParentRevision = ""
			return indexBotMemory(tx, original, nil)
		}); err != nil {
			return current, err
		}
	}
	if pending != nil {
		current, err = d.finish(ctx, *pending)
		if err != nil {
			return current, err
		}
	}
	var copies []domain.BotDocument
	var updates []domain.DocumentBackup
	for _, backup := range backups {
		snap, err := d.disk.Read(backup.Operation)
		if errors.Is(err, domain.Invalid) {
			if scan.invalid == "" {
				scan.invalid = backup.Operation
			}
			continue
		}
		if err != nil {
			return current, documentError(err)
		}
		if scan.invalid == backup.Operation {
			scan.invalid = ""
		}
		if snap.File != backup.File && snap.File.Identity != "" {
			copies = append(copies, d.version(current.Revision, domain.DocumentConflict, snap, true))
			backup.File = snap.File
			updates = append(updates, backup)
		}
	}
	var created domain.DocumentFile
	if current.Revision == "" {
		created, err = d.disk.Create("", "")
		if err != nil && !errors.Is(err, os.ErrExist) {
			return current, documentError(err)
		}
	}
	snap, err := d.disk.Read("")
	if err != nil {
		return current, documentError(err)
	}
	if current.Revision == "" || current.File != snap.File || len(copies) > 0 {
		next := d.version(current.Revision, domain.DocumentDisk, snap, current.Conflict || len(copies) > 0)
		if created.Identity != "" && created == snap.File {
			next.Origin = domain.DocumentInitial
		} else if current.Revision != "" && current.File == snap.File {
			next.Origin, next.RestoreRevision = current.Origin, current.RestoreRevision
		}
		current = next
		err = d.service.db.Update(ctx, func(tx domain.Transaction) error {
			for i, copy := range copies {
				if err := tx.InsertDocumentVersion(copy); err != nil {
					return err
				}
				if err := tx.SaveDocumentBackup(d.key, updates[i]); err != nil {
					return err
				}
			}
			return insertCurrentDocument(tx, current, nil)
		})
	}
	if err == nil {
		scan.before = 0
		if len(backups) == documentScanBatch {
			scan.before = backups[len(backups)-1].Sequence
		}
		if scan == (documentScan{}) {
			d.service.documentScans.Delete(d.key)
		} else {
			d.service.documentScans.Store(d.key, scan)
		}
	}
	return current, err
}
