package platform

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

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
		if in.Name == "" || filepath.Base(in.Name) != in.Name || in.Name == "." || in.Name == ".." || len(in.Content) > 2<<20 || (in.ChannelID != "" && in.ProjectID == "") {
			return record, domain.Invalid
		}
		dir, err := os.MkdirTemp(s.cfg.DataDir, "skill-")
		if err != nil {
			return record, err
		}
		defer os.RemoveAll(dir)
		entry := filepath.Join(dir, in.Name)
		if err := os.Mkdir(entry, 0700); err != nil {
			return record, err
		}
		if err := os.WriteFile(filepath.Join(entry, "SKILL.md"), []byte(in.Content), 0600); err != nil {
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
		if err != nil {
			return record, err
		}
		record.SourceURI = string(source) + "/" + string(scope.ProjectID) + "/" + string(scope.ChannelID) + "/" + in.Name
	}
	return mutate(ctx, s, "save_skill", domain.LocalUser, key, m, func(tx domain.Transaction, events *[]domain.Event) (domain.SkillSnapshot, error) {
		return saveSkillRecord(tx, events, record)
	})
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
	existing, err := tx.Skill(scope, r.ID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, domain.NotFound) {
		return r, err
	}
	r.CreatedAt = now()
	emit(events, domain.EventSkill, scope, r.ID)
	return r, tx.InsertSkill(r)
}

func (s *Service) scanSkills(ctx context.Context, scope domain.Scope) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	candidates := []skills.Root{
		{ID: "builtin", Path: filepath.Join(s.cfg.DataDir, "builtin-skills"), Source: domain.BuiltinSkill, Priority: 10},
		{ID: "user", Path: filepath.Join(s.cfg.DataDir, "skills"), Source: domain.UserSkill, Priority: 30},
		{ID: "codex", Path: filepath.Join(home, ".codex", "skills"), Source: domain.NativeSkill, Priority: 20},
		{ID: "pi", Path: filepath.Join(home, ".pi", "agent", "skills"), Source: domain.NativeSkill, Priority: 20},
	}
	if scope.ProjectID != "" {
		candidates = append(candidates, skills.Root{ID: "project-draft", Path: filepath.Join(s.cfg.DataDir, "project-skills", string(scope.ProjectID)),
			Source: domain.ProjectDraftSkill, Scope: domain.Scope{ProjectID: scope.ProjectID}, Priority: 40})
	}
	roots := candidates[:0]
	for _, candidate := range candidates {
		if fi, err := os.Stat(candidate.Path); err == nil && fi.IsDir() {
			roots = append(roots, candidate)
		}
	}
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
	var records []domain.SkillSnapshot
	for _, entry := range listing.Entries {
		snapshot, err := catalog.SelectScope(scope, entry.ID)
		if errors.Is(err, skills.ErrChanged) {
			continue
		}
		if err != nil {
			continue
		}
		record, err := s.saveArchive(snapshot)
		if err != nil {
			return err
		}
		record.Conflict = entry.Conflict
		record.SourceURI = entry.ID.RootID + "/" + entry.ID.Name + "/SKILL.md"
		if record.ProjectID != "" {
			record.SourceURI = string(record.ProjectID) + "/" + record.SourceURI
		}
		records = append(records, record)
	}
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		for _, record := range records {
			if _, err := saveSkillRecord(tx, events, record); err != nil {
				return err
			}
		}
		return nil
	})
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
