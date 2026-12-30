package platform

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type artifactCapture struct {
	service   *Service
	ctx       context.Context
	turn      domain.Turn
	remaining int64
	versions  []domain.ArtifactVersion
}

type artifactSource struct {
	domain.ArtifactVersion
	read     func(string, workspacefs.ArtifactConsumer) error
	previous func(string) (string, error)
	ignore   func(context.Context, []string) (map[string]bool, error)
}

type artifactBatch struct {
	*artifactCapture
	src              artifactSource
	cache            map[string]artifactFile
	parseBudget      int64
	checked, ignored map[string]bool
	ignoreErr        error
}

type artifactFile struct {
	domain.ArtifactResource
	source []byte
}

func (a *artifactCapture) captureLocal(parent context.Context, job run) domain.RunChanges {
	var cancel context.CancelFunc
	a.ctx, cancel = context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	var changes domain.RunChanges
	if job.projectBefore != nil {
		files, partial, observed, err := job.projectBefore.CaptureChanges(a.ctx, job.preexisting)
		if err != nil {
			slog.Warn("未能核对项目运行后的文件变化", "turn_id", job.turn.ID)
		} else {
			changes = domain.RunChanges{Scope: job.turn.Scope, RunID: job.turn.ID, AttemptID: job.attempt.ID, MemberID: job.member.ID, Source: "native", Files: files, Partial: partial}
			a.files(job, nil, observed, "native", "observed")
		}
	}

	if job.taskBefore != nil {
		a.captureTask(job)
	}
	return changes
}

func (a *artifactCapture) captureTask(job run) {
	_, _, files, err := job.taskBefore.CaptureChanges(a.ctx, nil)
	if err != nil {
		slog.Warn("未能核对任务产物目录终态", "turn_id", job.turn.ID)
	} else {
		a.files(job, nil, files, "task", "isolated")
	}
}

func (s *Service) observeTaskArtifacts(ctx context.Context, job run, space *domain.TaskArtifactSpace) *workspacefs.ProjectSnapshot {
	if space == nil || space.WriteDir == "" || job.node.ID != s.defaultNode || job.turn.TaskID == "" {
		return nil
	}
	expected, err := taskArtifactReadDir(s.cfg.DataDir, job.turn.ProjectID, job.turn.TaskID)
	if err != nil || expected != space.ReadDir || filepath.Dir(space.WriteDir) != expected {
		return nil
	}
	root, err := localNodeRoot(space.WriteDir)
	if err != nil || root.Path != space.WriteDir || root.Identity.Mode().Perm()&0077 != 0 {
		return nil
	}
	before, err := workspacefs.ObserveProject(ctx, workspacefs.NativeInventoryRoot{Path: root.Path, ResourceKey: root.ResourceKey})
	if err != nil {
		slog.Warn("未能核对运行前的任务产物目录", "turn_id", job.turn.ID)
	}
	return before
}

func (a *artifactCapture) files(job run, tx domain.Reader, files workspacefs.ArtifactFiles, source, attribution string) {
	if len(files.Changes) == 0 || files.Root.ResourceKey == "" {
		return
	}
	base := domain.ArtifactVersion{Source: source, Attribution: attribution}
	root := files.Root.ResourceKey
	var prefix string
	switch source {
	case "task":
		base.Private = true
		prefix = filepath.Base(files.Root.Path) + "/"
		for i := range files.Changes {
			c := &files.Changes[i]
			if c.OldPath != "" {
				c.OldPath = prefix + c.OldPath
			}
			c.Path = prefix + c.Path
		}
		root = string(job.turn.TaskID) + "\x00" + filepath.Base(files.Root.Path) + "\x00" + root
	case "conflict":
		root = string(job.turn.ID) + "\x00" + root
	default:
		if job.project.RootResourceKey == root {
			repo := job.project.PrimaryRepository()
			base.RepositoryID, base.RepositoryName = repo.ID, repo.Name
		} else {
			for _, r := range job.sources {
				if r.ResourceKey == root {
					base.RepositoryID, base.RepositoryName = r.ID, filepath.Base(r.ResolvedRoot)
					break
				}
			}
		}
	}
	base.RootKey = hash(source + "\x00" + string(job.project.NodeID) + "\x00" + root)
	src := artifactSource{ArtifactVersion: base}
	dir, err := files.Open()
	if err != nil {
		src.read = func(string, workspacefs.ArtifactConsumer) error { return err }
	} else {
		defer dir.Close()
		src.read = func(name string, consume workspacefs.ArtifactConsumer) error {
			rel, ok := strings.CutPrefix(name, prefix)
			if !ok {
				return workspacefs.ErrPath
			}
			return dir.Read(rel, consume)
		}
	}
	if source == "native" {
		src.ignore = files.Ignored
	}
	a.collect(tx, src, files.Changes)
}

func (tree worktreeRun) artifactSource(project domain.Project) domain.ArtifactVersion {
	repo := tree.repository
	if repo.ID == "" {
		repo = project.PrimaryRepository()
	}
	key := func(id domain.ID) string {
		return hash("worktree\x00" + string(project.NodeID) + "\x00" + repo.ResourceKey + "\x00" + string(repo.ID) + "\x00" + string(id))
	}
	base := domain.ArtifactVersion{Source: "worktree", Attribution: "observed", RootKey: key(tree.treeID), TreeID: tree.treeID, RepositoryID: repo.ID, RepositoryName: repo.Name}
	if tree.previousWorktree != "" && tree.continuation != nil {
		base.PreviousRootKey = key(tree.previousWorktree)
	}
	return base
}

func (a *artifactCapture) worktree(job run, diff workspacefs.WorktreeDiff, files []domain.FileChange) {
	if len(files) == 0 || job.treeID == "" {
		return
	}
	changes, err := diff.ArtifactFiles(files)
	if err != nil {
		return
	}
	if job.repository.ID != "" {
		for i := range changes {
			changes[i].Key = hash(string(job.treeID) + "\x00" + changes[i].Key)
		}
	}
	base := job.worktreeRun.artifactSource(job.project)
	tree, err := diff.OpenArtifacts(artifactSizeLimit)
	if err != nil {
		slog.Warn("未能打开工作树产物快照", "turn_id", job.turn.ID)
		return
	}
	src := artifactSource{ArtifactVersion: base, read: tree.Read}
	if base.PreviousRootKey != "" {
		src.previous = tree.PreviousDigest
	}
	before := len(a.versions)
	a.collect(nil, src, changes)
	if err := tree.Close(); err != nil {
		slog.Warn("工作树产物读取未完成", "turn_id", job.turn.ID)
		a.versions = a.versions[:before]
	}
}

func (a *artifactCapture) collect(tx domain.Reader, src artifactSource, changes []workspacefs.ArtifactChange) {
	names := make([]string, 0, len(changes))
	seen := make(map[string]bool, len(changes))
	for _, c := range changes {
		for _, name := range []string{c.Path, c.OldPath} {
			if !seen[name] && workspacefs.ArtifactPath(name) {
				names = append(names, name)
				seen[name] = true
			}
		}
	}
	if len(names) == 0 {
		return
	}
	var request string
	load := func(r domain.Reader) error {
		entries, err := r.ArtifactEntrypoints(a.turn.ProjectID, cmp.Or(src.PreviousRootKey, src.RootKey), names)
		if err != nil {
			return err
		}
		for _, name := range entries {
			if !seen[name] && workspacefs.ArtifactPath(name) {
				seen[name] = true
				names = append(names, name)
				changes = append(changes, workspacefs.ArtifactChange{WorktreeDiffFile: domain.WorktreeDiffFile{Path: name, Type: "dependency"}})
			}
		}
		if d, err := r.Delivery(a.turn.Scope, a.turn.DeliveryID); err == nil {
			if m, err := r.Message(a.turn.Scope, d.MessageID); err == nil && m.SourceKind == domain.SourceUser {
				request = m.Content
			}
		}
		return nil
	}
	var err error
	if tx != nil {
		err = load(tx)
	} else {
		err = a.service.read(a.ctx, load)
	}
	if err != nil {
		slog.Warn("未能查找依赖更新的历史网页", "turn_id", a.turn.ID)
	}
	ignored := map[string]bool{}
	var ignoreErr error
	if src.ignore != nil {
		ignored, ignoreErr = src.ignore(a.ctx, names)
		if ignored == nil {
			ignored = make(map[string]bool)
		}
	}
	batch := artifactBatch{artifactCapture: a, src: src, cache: make(map[string]artifactFile), parseBudget: 16 << 20, checked: seen, ignored: ignored, ignoreErr: ignoreErr}
	for i, c := range changes {
		if !captureArtifactPath(c.Path, request, ignored[c.Path], src.Private, c.Type) {
			continue
		}
		v := src.ArtifactVersion
		v.ID, v.Path, v.FileKey = newID(), c.Path, c.Key
		if len(a.versions) >= 4096 {
			v.Unavailable = fmt.Sprintf("本轮已达 4096 个文件上限，此来源还有 %d 项变更未留存", len(changes)-i)
			a.versions = append(a.versions, v)
			break
		}
		v.Created, v.Deleted = c.Type == "add" || c.Type == "copy", c.Type == "delete"
		v.PreviousDigest = c.PreviousDigest
		if c.Type == "rename" && workspacefs.ArtifactPath(c.OldPath) && !ignored[c.OldPath] {
			v.OldPath = c.OldPath
		}
		if src.previous != nil && !v.Created && a.ctx.Err() == nil {
			if prior, err := src.previous(cmp.Or(v.OldPath, v.Path)); err == nil {
				v.PreviousDigest = prior
			} else {
				v.PreviousRootKey = ""
			}
		}
		if !v.Deleted {
			item := batch.read(v.Path)
			v.Digest, v.Size, v.Chunks, v.Unavailable = item.Digest, item.Size, item.Chunks, item.Unavailable
			if c.Type == "dependency" && v.Digest != "" {
				v.PreviousDigest = v.Digest
			}
			if artifactEntry(v.Path) && item.Unavailable == "" {
				v.Resources = batch.manifest(v.Path, item)
			}
		}
		a.versions = append(a.versions, v)
	}
}

func (a *artifactBatch) read(name string) artifactFile {
	if result, ok := a.cache[name]; ok {
		return result
	}
	result := artifactFile{ArtifactResource: domain.ArtifactResource{Path: name}}
	switch {
	case a.ctx.Err() != nil:
		result.Unavailable = artifactUnavailable(a.ctx.Err())
	case a.ignoreErr != nil:
		result.Unavailable = "未能核对忽略规则"
	case a.ignored[name]:
		result.Unavailable = "项目已忽略此文件"
	default:
		var body bytes.Buffer
		var size int64
		err := a.src.read(name, func(reader io.Reader, n int64) error {
			size = n
			if n > a.remaining {
				return workspacefs.ErrNativeInventoryLimit
			}
			a.remaining -= n
			ext := artifactExtension(name)
			if n <= 2<<20 && n <= a.parseBudget && (artifactEntry(name) || ext == ".js" || ext == ".mjs" || ext == ".css") {
				a.parseBudget -= n
				reader = io.TeeReader(reader, &body)
			}
			res, err := a.service.storeArtifact(a.ctx, reader, n)
			res.Path = name
			result.ArtifactResource = res
			return err
		})
		if err != nil {
			result.ArtifactResource = domain.ArtifactResource{Path: name, Size: size, Unavailable: artifactUnavailable(err)}
		} else {
			result.source = body.Bytes()
		}
	}
	a.cache[name] = result
	return result
}

func artifactUnavailable(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "留存时间不足"
	case errors.Is(err, artifactfs.ErrTooLarge), errors.Is(err, workspacefs.ErrNativeInventoryLimit):
		return "文件或本轮产物超过留存上限"
	case errors.Is(err, workspacefs.ErrPath):
		return "文件缺失或不允许读取"
	case errors.Is(err, workspacefs.ErrConflict), errors.Is(err, workspacefs.ErrRootChanged):
		return "文件已变动，无法核实当时内容"
	default:
		return "未能完整保存文件"
	}
}

func (a *artifactBatch) manifest(entry string, item artifactFile) []domain.ArtifactResource {
	queue := []artifactFile{item}
	seen := map[string]bool{entry: true}
	var resources []domain.ArtifactResource
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next.Size > 0 && len(next.source) == 0 {
			if next.Path == entry {
				resources = append(resources, domain.ArtifactResource{Path: next.Path, Unavailable: "依赖源文件超过解析上限"})
			} else {
				for i := range resources {
					if resources[i].Path == next.Path {
						resources[i].Unavailable = "依赖源文件超过解析上限"
					}
				}
			}
			continue
		}
		var names, unknown []string
		for _, name := range artifactDependencies(entry, next.Path, next.source) {
			if seen[name] {
				continue
			}
			seen[name] = true
			if len(seen) > artifactResourceLimit+1 {
				resources = append(resources, domain.ArtifactResource{Path: name, Unavailable: "页面关联资源超过留存上限"})
				return resources
			}
			names = append(names, name)
			if !a.checked[name] {
				unknown = append(unknown, name)
			}
		}
		if len(unknown) > 0 && a.src.ignore != nil {
			missing, err := a.src.ignore(a.ctx, unknown)
			for _, name := range unknown {
				a.checked[name] = true
				a.ignored[name] = err != nil || missing[name]
			}
		}
		for _, name := range names {
			file := a.read(name)
			resources = append(resources, file.ArtifactResource)
			if file.Unavailable == "" {
				switch artifactExtension(name) {
				case ".css", ".js", ".mjs":
					queue = append(queue, file)
				}
			}
		}
	}
	return resources
}

func (job run) mayRecordArtifacts(r domain.Reader, t domain.Turn) bool {
	if t.Scope != job.turn.Scope || t.MemberID != job.member.ID || checkRunAuthorization(r, job) != nil {
		return false
	}
	if !usesTaskLocalContext(job.wakeup.Reason) {
		return true
	}
	task, err := r.Task(t.Scope, t.TaskID)
	if err != nil || task.Assignment == nil || task.Assignment.ID != job.wakeup.AssignmentID || task.Mandate == nil || task.Assignment.MandateID != task.Mandate.ID || runtimeMemberCurrent(r, job) != nil {
		return false
	}
	_, err = taskAuthority(r, t.Scope, task)
	return err == nil
}
