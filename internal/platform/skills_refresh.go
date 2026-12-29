package platform

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/skills"
)

const skillRefreshInterval = 2 * time.Second

var errArchivedSkillScan = errors.New("项目已归档")

type skillRootKey struct {
	project domain.ID
	source  domain.SkillSource
	id      string
}

type skillScan struct {
	versions  map[string]string
	uncertain map[string]bool
	missing   bool
}

type skillScanState map[skillRootKey]skillScan

func (s *Service) refreshSkills(ctx context.Context, state skillScanState) {
	timer := time.NewTimer(skillRefreshInterval)
	defer timer.Stop()
	var lastError string
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		err := s.scanSkillCatalog(ctx, state)
		if err == nil {
			lastError = ""
		} else if ctx.Err() == nil && err.Error() != lastError {
			lastError = err.Error()
			slog.Warn("刷新技能目录失败", "error", err)
		}
		timer.Reset(skillRefreshInterval)
	}
}

func (s *Service) registerBundledSkills(ctx context.Context) error {
	snapshots, err := skills.Bundled()
	if err != nil {
		return err
	}
	root := skills.Root{ID: "ct0x", Source: domain.BuiltinSkill}
	current := skillScan{versions: make(map[string]string)}
	records := make([]domain.SkillSnapshot, 0, len(snapshots))
	for _, snapshot := range snapshots {
		record, err := s.saveArchive(snapshot)
		if err != nil {
			return err
		}
		record.SourceURI = scannedSkillURI(root.Scope, root.ID, record.Name)
		current.versions[record.SourceURI] = snapshot.Version()
		records = append(records, record)
	}
	_, err = s.commitSkillScan(ctx, root, current, records)
	return err
}

func (s *Service) scanSkillCatalog(ctx context.Context, state skillScanState) error {
	specs, known := s.DriverSpecs()
	var native []skills.Root
	for _, spec := range specs {
		if spec.NativeSkillDir != "" {
			native = append(native, skills.Root{ID: spec.ID, Path: spec.NativeSkillDir, Source: domain.NativeSkill})
		}
	}
	if known && len(state) == 0 {
		if err := s.reconcileNativeSkillRoots(ctx, native); err != nil {
			return err
		}
	}
	roots := []skills.Root{
		{ID: "builtin", Path: filepath.Join(s.cfg.DataDir, "builtin-skills"), Source: domain.BuiltinSkill},
		{ID: "user", Path: filepath.Join(s.cfg.DataDir, "skills"), Source: domain.UserSkill},
	}
	var scanErr error
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return errors.Join(scanErr, err)
		}
		info, err := os.Stat(root.Path)
		scanErr = errors.Join(scanErr, s.scanSkillRoot(ctx, state, root, info, err))
	}
	return errors.Join(scanErr, s.scanNativeSkills(ctx, state, native), s.scanProjectSkills(ctx, state))
}

func (s *Service) reconcileNativeSkillRoots(ctx context.Context, roots []skills.Root) error {
	declared := make([]string, len(roots))
	for i, root := range roots {
		declared[i] = root.ID
	}
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		ids, err := tx.MarkUndeclaredNativeSkillsMissing(declared)
		if err != nil {
			return err
		}
		for _, id := range ids {
			emit(events, domain.EventSkill, domain.Scope{}, id)
		}
		return nil
	})
}

func (s *Service) scanNativeSkills(ctx context.Context, state skillScanState, roots []skills.Root) error {
	if len(roots) == 0 {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return err
	}
	anchor, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer anchor.Close()
	var scanErr error
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return errors.Join(scanErr, err)
		}
		root.Path = filepath.Join(home, root.Path)
		info, err := nativeSkillRootInfo(anchor, root.Path)
		scanErr = errors.Join(scanErr, s.scanSkillRoot(ctx, state, root, info, err))
	}
	return scanErr
}

func nativeSkillRootInfo(home *os.Root, path string) (os.FileInfo, error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	relative, err := filepath.Rel(home.Name(), target)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return nil, domain.Invalid
	}
	return home.Stat(relative)
}

func (s *Service) scanProjectSkills(ctx context.Context, state skillScanState) error {
	path := filepath.Join(s.cfg.DataDir, "project-skills")
	root := skills.Root{ID: "project-draft", Path: path, Source: domain.ProjectDraftSkill}
	parent, parentErr := os.Lstat(path)
	var anchor *os.Root
	if !skillRootMissing(parent, parentErr) {
		if parentErr != nil {
			return parentErr
		}
		if !parent.IsDir() {
			return domain.Invalid
		}
		var err error
		anchor, err = os.OpenRoot(path + string(os.PathSeparator) + ".")
		if err != nil {
			return err
		}
		defer anchor.Close()
		pinned, err := anchor.Stat(".")
		if err != nil || !os.SameFile(parent, pinned) {
			return skills.ErrChanged
		}
	}

	var scanErr error
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := s.Projects(ctx, q)
		if err != nil {
			return errors.Join(scanErr, err)
		}
		for _, project := range page.Items {
			if err := ctx.Err(); err != nil {
				return errors.Join(scanErr, err)
			}
			if project.ArchivedAt != nil {
				continue
			}
			name := string(project.ID)
			if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
				scanErr = errors.Join(scanErr, domain.Invalid)
				continue
			}
			projectRoot := root
			projectRoot.Scope.ProjectID = project.ID
			info, observedErr := parent, parentErr
			if anchor != nil {
				projectRoot.Path = filepath.Join(path, name)
				info, observedErr = anchor.Lstat(name)
			}
			scanErr = errors.Join(scanErr, s.scanSkillRoot(ctx, state, projectRoot, info, observedErr))
		}
		if page.NextCursor == "" {
			return scanErr
		}
		q.Before = page.NextCursor
	}
}

func skillRootMissing(info os.FileInfo, err error) bool {
	return errors.Is(err, os.ErrNotExist) || (err == nil && info.Mode().IsRegular())
}

func (s *Service) scanSkillRoot(ctx context.Context, state skillScanState, root skills.Root, info os.FileInfo, err error) error {
	key := skillRootKey{project: root.Scope.ProjectID, source: root.Source, id: root.ID}
	previous, known := state[key]
	if skillRootMissing(info, err) {
		if known && previous.missing {
			return nil
		}
		var latest os.FileInfo
		if root.Source == domain.ProjectDraftSkill {
			latest, err = os.Lstat(root.Path)
		} else {
			latest, err = os.Stat(root.Path)
		}
		if !skillRootMissing(latest, err) {
			return skills.ErrChanged
		}
		if committed, err := s.commitSkillScan(ctx, root, skillScan{missing: true}, nil); !committed || err != nil {
			return err
		}
		state[key] = skillScan{missing: true}
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return domain.Invalid
	}
	root.Expected = info
	current, records, err := s.readSkillRoot(ctx, root, previous.versions)
	if err != nil {
		return err
	}
	if known && !previous.missing && maps.Equal(previous.versions, current.versions) &&
		maps.Equal(previous.uncertain, current.uncertain) {
		return nil
	}
	latest, err := os.Stat(root.Path)
	if err != nil || !os.SameFile(info, latest) {
		return skills.ErrChanged
	}
	if committed, err := s.commitSkillScan(ctx, root, current, records); !committed || err != nil {
		return err
	}
	state[key] = current
	return nil
}

func (s *Service) readSkillRoot(ctx context.Context, root skills.Root, prior map[string]string) (skillScan, []domain.SkillSnapshot, error) {
	current := skillScan{versions: make(map[string]string), uncertain: make(map[string]bool)}
	catalog, err := skills.Open([]skills.Root{root}, skills.DefaultLimits())
	if err != nil {
		return current, nil, err
	}
	defer catalog.Close()
	listing, err := catalog.ListScope(root.Scope)
	if err != nil {
		return current, nil, err
	}
	for _, problem := range listing.Problems {
		if !errors.Is(problem.Err, os.ErrNotExist) {
			current.uncertain[scannedSkillURI(root.Scope, root.ID, problem.Name)] = true
		}
	}
	var records []domain.SkillSnapshot
	for _, entry := range listing.Entries {
		if err := ctx.Err(); err != nil {
			return current, nil, err
		}
		uri := scannedSkillURI(root.Scope, root.ID, entry.ID.Name)
		snapshot, err := catalog.SelectScope(root.Scope, entry.ID)
		if err != nil {
			current.uncertain[uri] = true
			continue
		}
		current.versions[uri] = snapshot.Version()
		if prior[uri] == snapshot.Version() {
			continue
		}
		record, err := s.saveArchive(snapshot)
		if err != nil {
			return current, nil, err
		}
		record.SourceURI = uri
		records = append(records, record)
	}
	return current, records, nil
}

func (s *Service) commitSkillScan(ctx context.Context, root skills.Root, scan skillScan, records []domain.SkillSnapshot) (bool, error) {
	observed := slices.Sorted(maps.Keys(scan.versions))
	uncertain := slices.Sorted(maps.Keys(scan.uncertain))
	err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if root.Scope.ProjectID != "" {
			project, err := tx.Project(root.Scope.ProjectID)
			if err != nil {
				return err
			}
			if project.ArchivedAt != nil {
				return errArchivedSkillScan
			}
		}
		changes, err := tx.ReconcileSkillSources(root.Scope.ProjectID, root.Source, root.ID, observed, uncertain)
		if err != nil {
			return err
		}
		for _, record := range records {
			if _, err := saveSkillRecord(tx, events, record); err != nil {
				return err
			}
		}
		emitted := make(map[domain.ID]bool, len(*events))
		for _, event := range *events {
			if event.Type == domain.EventSkill {
				emitted[event.EntityID] = true
			}
		}
		for _, change := range changes {
			if !emitted[change.ID] {
				emit(events, domain.EventSkill, domain.Scope{ProjectID: change.ProjectID}, change.ID)
			}
		}
		return nil
	})
	if errors.Is(err, errArchivedSkillScan) {
		return false, nil
	}
	return err == nil, err
}

func scannedSkillURI(scope domain.Scope, root, name string) string {
	uri := root + "/" + name + "/SKILL.md"
	if scope.ProjectID != "" {
		return string(scope.ProjectID) + "/" + uri
	}
	return uri
}
