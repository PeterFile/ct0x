package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/skills"
)

func (s *Service) PublishArtifact(ctx context.Context, scope domain.Scope, in domain.PublishInput, m domain.Mutation) (domain.ArtifactVersion, error) {
	if in.Content == nil || in.Path != "" || in.WriteGrantID != "" || in.WritePath != "" {
		return domain.ArtifactVersion{}, domain.Invalid
	}
	if in.ArtifactID != "" {
		release := s.guardFiles("artifact:" + string(in.ArtifactID))
		defer release()
	}
	blob, err := s.blobs.Put(strings.NewReader(*in.Content))
	if err != nil {
		return domain.ArtifactVersion{}, err
	}
	return mutate(ctx, s, "publish_artifact", domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.ArtifactVersion, error) {
		return publishArtifact(tx, events, scope, in, blob, domain.LocalUser, "")
	})
}

func publishArtifact(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.PublishInput, blob artifactfs.Blob, actor, op domain.ID) (domain.ArtifactVersion, error) {
	v := domain.ArtifactVersion{ID: newID(), ArtifactID: in.ArtifactID, SourceTaskID: in.SourceTaskID, SourceOperationID: op,
		AuthorID: actor, BlobHash: blob.Hash, Size: blob.Size, ExpectedVersionID: in.ExpectedVersionID, CreatedAt: now()}
	if in.SourceTaskID != "" {
		if _, err := tx.Task(scope, in.SourceTaskID); err != nil {
			return v, err
		}
	}
	if v.ArtifactID == "" {
		if in.ExpectedVersionID != "" || strings.TrimSpace(in.Name) == "" {
			return v, domain.Invalid
		}
		a := domain.Artifact{ID: newID(), ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, Name: in.Name, CurrentVersionID: v.ID, CreatedAt: v.CreatedAt}
		v.ArtifactID, v.Applied = a.ID, true
		if err := tx.SaveArtifact(a); err != nil {
			return v, err
		}
	} else {
		a, err := tx.Artifact(scope, v.ArtifactID)
		if err != nil {
			return v, err
		}
		v.ObservedVersionID = a.CurrentVersionID
		if in.ExpectedVersionID == "" {
			return v, domain.PreconditionFailed
		}
		v.Applied = in.ExpectedVersionID == a.CurrentVersionID
		if v.Applied {
			a.CurrentVersionID = v.ID
			if err := tx.SaveArtifact(a); err != nil {
				return v, err
			}
		}
	}
	if err := tx.InsertArtifactVersion(scope, v); err != nil {
		return v, err
	}
	emit(events, domain.EventArtifact, scope, v.ArtifactID)
	return v, nil
}

func (s *Service) ArtifactContent(ctx context.Context, scope domain.Scope, ref domain.ArtifactRef) (domain.ArtifactContent, error) {
	v, err := view(ctx, s, func(r domain.Reader) (domain.ArtifactVersion, error) { return r.ArtifactVersion(scope, ref) })
	if err != nil {
		return domain.ArtifactContent{}, err
	}
	return s.blobs.ReadVersion(v)
}

func (s *Service) GrantedArtifactContent(ctx context.Context, scope domain.Scope, ref domain.ArtifactRef, grantID domain.ID) (domain.ArtifactContent, error) {
	if scope.ThreadID == "" || grantID == "" {
		return domain.ArtifactContent{}, domain.Invalid
	}
	v, err := view(ctx, s, func(r domain.Reader) (domain.ArtifactVersion, error) {
		return grantedArtifactVersion(r, scope, "", ref, grantID)
	})
	if err != nil {
		return domain.ArtifactContent{}, err
	}
	return s.blobs.ReadVersion(v)
}

func grantedArtifactVersion(r domain.Reader, scope domain.Scope, member domain.ID, ref domain.ArtifactRef, grantID domain.ID) (domain.ArtifactVersion, error) {
	g, err := r.ArtifactGrant(scope, grantID, ref)
	if err != nil {
		return domain.ArtifactVersion{}, err
	}
	if member != "" && g.RecipientMemberID != member {
		return domain.ArtifactVersion{}, domain.Forbidden
	}
	return r.ArtifactVersion(g.SourceChannel.Scope(), ref)
}

func (s *Service) ArtifactDiff(ctx context.Context, scope domain.Scope, ref domain.ArtifactRef, base domain.ID) (domain.ArtifactDiff, error) {
	return view(ctx, s, func(r domain.Reader) (domain.ArtifactDiff, error) {
		next, err := r.ArtifactVersion(scope, ref)
		if err != nil {
			return domain.ArtifactDiff{}, err
		}
		ref.VersionID = base
		previous, err := r.ArtifactVersion(scope, ref)
		if err != nil {
			return domain.ArtifactDiff{}, err
		}
		return s.blobs.DiffVersions(previous, next)
	})
}

func (s *Service) SaveSkill(ctx context.Context, in domain.SkillInput, m domain.Mutation) (domain.SkillSnapshot, error) {
	scope := domain.Scope{ProjectID: in.ProjectID, ChannelID: in.ChannelID}
	key := scopeID(scope)
	if key == "" {
		key = "workspace"
	}
	var record domain.SkillSnapshot
	if in.PromoteFrom != "" {
		if scope.ProjectID == "" || in.Content != "" {
			return record, domain.Invalid
		}
		from, err := s.Skill(ctx, scope, in.PromoteFrom)
		if err != nil {
			return record, err
		}
		if from.Source != domain.ProjectDraftSkill || from.ProjectID != scope.ProjectID || (in.Name != "" && in.Name != from.Name) {
			return record, domain.Forbidden
		}
		record = from
		record.ProjectID, record.ChannelID, record.Source, record.SourceURI = "", "", domain.UserSkill, "user/"+from.Name
	} else {
		source := domain.UserSkill
		if scope.ProjectID != "" {
			source = domain.ProjectDraftSkill
		}
		var err error
		record, err = s.skillFromContent(scope, source, in.Name, in.Content)
		if err != nil {
			return record, err
		}
	}
	return mutate(ctx, s, "save_skill", domain.LocalUser, key, m, func(tx domain.Transaction, events *[]domain.Event) (domain.SkillSnapshot, error) {
		return saveSkillRecord(tx, events, record)
	})
}

func (s *Service) toolCreateSkillDraft(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall, in domain.ToolCreateSkillDraftInput) (domain.SkillSnapshot, error) {
	var record domain.SkillSnapshot
	request := memberIdempotency(id, call, in.IdempotencyKey)
	if !validIdempotency(request) {
		return record, domain.Invalid
	}
	release := s.guardFiles("idempotency:" + request.Operation + "\x00" + string(request.ActorID) + "\x00" + string(request.ScopeID) + "\x00" + request.Key)
	defer release()
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) {
		a, err := boundMemberAccess(r, id, call.Name)
		if err != nil {
			return nil, err
		}
		if prior, err := r.Idempotency(request); err != nil || prior != nil {
			return prior, err
		}
		_, err = currentMemberAccess(r, a, call.Name, true)
		return nil, err
	})
	if err != nil {
		return record, err
	}
	if prior != nil {
		err = json.Unmarshal(prior.Result, &record)
		record.Content = ""
		return record, err
	}

	scope := domain.Scope{ProjectID: id.ProjectID, ChannelID: id.ChannelID}
	record, err = s.skillFromContent(scope, domain.ProjectDraftSkill, in.Name, in.Content)
	if err != nil {
		return record, err
	}
	return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, _ access) (domain.SkillSnapshot, error) {
		saved, err := saveSkillRecord(tx, events, record)
		saved.Content = ""
		return saved, err
	})
}

func (s *Service) skillFromContent(scope domain.Scope, source domain.SkillSource, name, content string) (domain.SkillSnapshot, error) {
	var record domain.SkillSnapshot
	if name == "" || filepath.Base(name) != name || name == "." || name == ".." || len(content) > 2<<20 || (scope.ChannelID != "" && scope.ProjectID == "") {
		return record, domain.Invalid
	}
	dir, err := os.MkdirTemp(s.cfg.DataDir, "skill-")
	if err != nil {
		return record, err
	}
	defer os.RemoveAll(dir)
	entry := filepath.Join(dir, name)
	if err := os.Mkdir(entry, 0700); err != nil {
		return record, err
	}
	if err := os.WriteFile(filepath.Join(entry, "SKILL.md"), []byte(content), 0600); err != nil {
		return record, err
	}
	catalog, err := skills.Open([]skills.Root{{ID: "request", Path: dir, Source: source, Scope: scope}}, skills.DefaultLimits())
	if err != nil {
		return record, err
	}
	defer catalog.Close()
	listing, err := catalog.ListScope(scope)
	if err != nil {
		return record, err
	}
	if len(listing.Entries) != 1 {
		return record, domain.Invalid
	}
	snapshot, err := catalog.SelectScope(scope, listing.Entries[0].ID)
	if err != nil {
		return record, err
	}
	record, err = s.saveArchive(snapshot)
	record.SourceURI = string(source) + "/" + string(scope.ProjectID) + "/" + string(scope.ChannelID) + "/" + name
	return record, err
}

func (s *Service) saveArchive(snapshot *skills.Snapshot) (domain.SkillSnapshot, error) {
	record := snapshot.Record()
	var buffer bytes.Buffer
	if err := snapshot.WriteArchive(&buffer); err != nil {
		return record, err
	}
	blob, err := s.blobs.Put(&buffer)
	if err != nil {
		return record, err
	}
	if blob.Hash != record.ContentSHA256 {
		return record, domain.Internal
	}
	return record, nil
}

func saveSkillRecord(tx domain.Transaction, events *[]domain.Event, r domain.SkillSnapshot) (domain.SkillSnapshot, error) {
	scope := domain.Scope{ProjectID: r.ProjectID, ChannelID: r.ChannelID}
	r.ID = domain.ID(hash(string(r.Source) + "\x00" + r.SourceURI + "\x00" + r.ContentSHA256))
	latestID, latestAt, err := tx.SkillSourceLatest(scope, r.Source, r.SourceURI)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return r, err
	}
	at := now()
	if !latestAt.IsZero() && !at.After(latestAt) {
		at = latestAt.Add(time.Nanosecond)
	}
	existing, err := tx.Skill(scope, r.ID)
	if err == nil {
		if latestID != existing.ID {
			if err := tx.TouchSkill(scope, existing.ID, at); err != nil {
				return existing, err
			}
			emit(events, domain.EventSkill, scope, existing.ID)
			return tx.Skill(scope, existing.ID)
		}
		return existing, nil
	}
	if !errors.Is(err, domain.NotFound) {
		return r, err
	}
	r.CreatedAt = at
	r.ObservedAt = at
	if err := tx.InsertSkill(r); err != nil {
		return r, err
	}
	emit(events, domain.EventSkill, scope, r.ID)
	return tx.Skill(scope, r.ID)
}

func (s *Service) scanProjectSkills(ctx context.Context) error {
	parent := filepath.Join(s.cfg.DataDir, "project-skills")
	info, err := os.Lstat(parent)
	if skillRootMissing(info, err) {
		return s.reconcileMissingSkillRoots(ctx, []skills.Root{{ID: "project-draft", Source: domain.ProjectDraftSkill}})
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return domain.Invalid
	}
	var scanErr error
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := s.Projects(ctx, q)
		if err != nil {
			return errors.Join(scanErr, err)
		}
		for _, project := range page.Items {
			scope := domain.Scope{ProjectID: project.ID}
			root := skills.Root{ID: "project-draft", Path: filepath.Join(parent, string(project.ID)),
				Source: domain.ProjectDraftSkill, Scope: scope}
			info, err := os.Lstat(root.Path)
			if err == nil && info.IsDir() {
				scanErr = errors.Join(scanErr, s.scanSkillRoots(ctx, scope, []skills.Root{root}))
			} else if skillRootMissing(info, err) {
				scanErr = errors.Join(scanErr, s.reconcileMissingSkillRoots(ctx, []skills.Root{root}))
			} else if err != nil {
				scanErr = errors.Join(scanErr, err)
			}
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

func (s *Service) reconcileMissingSkillRoots(ctx context.Context, roots []skills.Root) error {
	if len(roots) == 0 {
		return nil
	}
	return s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		return reconcileSkillRoots(tx, roots, nil, nil)
	})
}

func reconcileSkillRoots(tx domain.Transaction, roots []skills.Root, observed, uncertain []string) error {
	for _, root := range roots {
		if err := tx.ReconcileSkillSources(root.Scope.ProjectID, root.Source, root.ID, observed, uncertain); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) scanSkills(ctx context.Context) error {
	candidates := []skills.Root{
		{ID: "builtin", Path: filepath.Join(s.cfg.DataDir, "builtin-skills"), Source: domain.BuiltinSkill},
		{ID: "user", Path: filepath.Join(s.cfg.DataDir, "skills"), Source: domain.UserSkill},
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			skills.Root{ID: "codex", Path: filepath.Join(home, ".codex", "skills"), Source: domain.NativeSkill},
			skills.Root{ID: "pi", Path: filepath.Join(home, ".pi", "agent", "skills"), Source: domain.NativeSkill})
	}
	var roots, missing []skills.Root
	for _, candidate := range candidates {
		info, err := os.Lstat(candidate.Path)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			info, err = os.Stat(candidate.Path)
		}
		if skillRootMissing(info, err) {
			missing = append(missing, candidate)
			continue
		}
		if err == nil && info.IsDir() {
			roots = append(roots, candidate)
		}
	}
	return errors.Join(s.scanSkillRoots(ctx, domain.Scope{}, roots), s.reconcileMissingSkillRoots(ctx, missing))
}

func (s *Service) scanSkillRoots(ctx context.Context, scope domain.Scope, roots []skills.Root) error {
	if len(roots) == 0 {
		return nil
	}
	catalog, err := skills.Open(roots, skills.DefaultLimits())
	if err != nil {
		return err
	}
	defer catalog.Close()
	listing, err := catalog.ListScope(scope)
	if err != nil {
		return err
	}
	var observed, uncertain []string
	for _, problem := range listing.Problems {
		if !errors.Is(problem.Err, os.ErrNotExist) {
			uncertain = append(uncertain, scannedSkillURI(scope, problem.RootID, problem.Name))
		}
	}
	var records []domain.SkillSnapshot
	for _, entry := range listing.Entries {
		uri := scannedSkillURI(scope, entry.ID.RootID, entry.ID.Name)
		snapshot, err := catalog.SelectScope(scope, entry.ID)
		if err != nil {
			uncertain = append(uncertain, uri)
			continue
		}
		record, err := s.saveArchive(snapshot)
		if err != nil {
			return err
		}
		record.SourceURI = uri
		records = append(records, record)
		observed = append(observed, uri)
	}
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		for _, record := range records {
			if _, err := saveSkillRecord(tx, events, record); err != nil {
				return err
			}
		}
		return reconcileSkillRoots(tx, roots, observed, uncertain)
	})
}

func scannedSkillURI(scope domain.Scope, root, name string) string {
	uri := root + "/" + name + "/SKILL.md"
	if scope.ProjectID != "" {
		return string(scope.ProjectID) + "/" + uri
	}
	return uri
}

func (s *Service) loadArchive(record domain.SkillSnapshot, resource string) (domain.ToolLoadSkillResult, error) {
	out := domain.ToolLoadSkillResult{Skill: record, Resource: resource, Content: record.Content}
	if resource == "" {
		return out, nil
	}
	raw, err := s.blobs.Open(record.ContentSHA256)
	if err != nil {
		return out, err
	}
	defer raw.Close()
	archive, err := skills.ReadArchive(raw, record, skills.DefaultLimits())
	if err != nil {
		return out, err
	}
	data, err := archive.ReadResource(resource)
	out.Content = string(data)
	return out, err
}
