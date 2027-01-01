package platform

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/skills"
)

var changedImport = domain.Problem{Code: domain.PreconditionFailed, Message: "技能来源或当前版本已变更，请重新预览后再确认"}

func displaySource(source domain.SkillImportSource) domain.SkillImportSource {
	if filepath.IsAbs(source.Location) {
		source.Location = filepath.Base(source.Location)
	}
	return source
}

func importedRecord(project domain.ID, item skills.ImportedSkill, commit string) domain.SkillSnapshot {
	record := item.Snapshot.Record()
	record.Source = domain.UserSkill
	if project != "" {
		record.ProjectID, record.Source = project, domain.ProjectDraftSkill
	}
	source := item.Source
	if source.Kind == domain.LocalSkillImport {
		source.Location, source.Subdir = filepath.Join(source.Location, source.Subdir), ""
	}
	identity := strings.Join([]string{string(project), source.Location, source.Ref, source.Subdir, record.Name}, "\x00")
	record.SourceURI = "import/" + string(source.Kind) + "/" + hash(identity)
	record.ID = skillSnapshotID(record)
	record.Commit = commit
	return record
}

func (s *Service) readImport(ctx context.Context, in domain.SkillPreviewInput) (skills.ImportPreview, error) {
	var preview skills.ImportPreview
	var prior domain.SkillSnapshot
	var watch domain.LocalSkillWatch
	if in.SnapshotID != "" && in.SkillImportSource != (domain.SkillImportSource{}) {
		return preview, domain.Invalid
	}
	err := s.read(ctx, func(r domain.Reader) error {
		if in.ProjectID != "" {
			if err := requireActiveScope(r, domain.Scope{ProjectID: in.ProjectID}); err != nil {
				return err
			}
		}
		if in.SnapshotID != "" {
			var err error
			prior, in.SkillImportSource, err = r.ImportedSkill(in.ProjectID, in.SnapshotID)
			if err == nil && in.Kind == domain.LocalSkillImport {
				watch, err = r.LocalSkillWatch(prior.SourceURI)
			}
			return err
		}
		return nil
	})
	if err != nil {
		return preview, err
	}
	if prior.ID != "" && in.Kind == domain.LocalSkillImport {
		preview, err = skills.CheckLocal(ctx, in.SkillImportSource, s.cfg.DataDir, watch.DirectoryID)
	} else {
		preview, err = skills.Preview(ctx, in.SkillImportSource, s.cfg.DataDir, s.cfg.SkillHTTP)
	}
	switch {
	case errors.Is(err, skills.ErrChanged):
		return preview, changedImport
	case errors.Is(err, skills.ErrLimit), errors.Is(err, skills.ErrInvalid):
		return preview, domain.Problem{Code: domain.Invalid, Message: err.Error()}
	case err != nil:
		return preview, err
	}
	if prior.ID != "" && (len(preview.Items) != 1 || importedRecord(in.ProjectID, preview.Items[0], preview.Commit).SourceURI != prior.SourceURI) {
		return skills.ImportPreview{}, changedImport
	}
	return preview, nil
}

func importStatus(r domain.Reader, in domain.SkillPreviewInput, item skills.ImportedSkill, commit string) (status domain.SkillPreviewItem, watch domain.LocalSkillWatch, err error) {
	record := importedRecord(in.ProjectID, item, commit)
	status.Skill = record
	status.Skill.Conflict, err = r.SkillImportConflict(record.ProjectID, record.Name, record.SourceURI)
	if err != nil {
		return status, watch, err
	}
	current, err := r.SkillSourceLatest(domain.Scope{ProjectID: record.ProjectID}, record.Source, record.SourceURI)
	if errors.Is(err, domain.NotFound) {
		return status, watch, nil
	}
	status.CurrentID, status.CurrentCommit = current.ID, current.Commit
	if err != nil || item.Source.Kind != domain.LocalSkillImport {
		return status, watch, err
	}
	watch, err = r.LocalSkillWatch(record.SourceURI)
	if err != nil || watch.DirectoryID == "" || watch.DirectoryID == item.DirectoryID {
		return status, watch, err
	}
	if in.SnapshotID != "" || item.DirectoryID == "" {
		return status, watch, changedImport
	}
	status.DirectoryRevision = hash(strings.Join([]string{
		record.SourceURI, string(current.ID), watch.DirectoryID, strconv.FormatInt(watch.Generation, 10),
		item.DirectoryID, string(record.ID),
	}, "\x00"))
	return status, watch, nil
}

func (s *Service) PreviewSkills(ctx context.Context, in domain.SkillPreviewInput) (domain.SkillImportPreview, error) {
	batch, err := s.readImport(ctx, in)
	if err != nil {
		return domain.SkillImportPreview{}, err
	}
	preview := domain.SkillImportPreview{SkillImportSource: displaySource(batch.Source), Commit: batch.Commit}
	err = s.read(ctx, func(r domain.Reader) error {
		for _, item := range batch.Items {
			status, _, err := importStatus(r, in, item, batch.Commit)
			if err != nil {
				return err
			}
			preview.Items = append(preview.Items, status)
		}
		return nil
	})
	return preview, err
}

func skillScopeID(project domain.ID) domain.ID {
	if project == "" {
		return "workspace"
	}
	return project
}

func (s *Service) ImportSkills(ctx context.Context, in domain.SkillImportInput, m domain.Mutation) (domain.Page[domain.SkillSnapshot], error) {
	var result domain.Page[domain.SkillSnapshot]
	request := domain.IdempotencyRecord{Operation: "import_skills", ActorID: domain.LocalUser, ScopeID: skillScopeID(in.ProjectID), Key: m.Key, PayloadSHA256: m.PayloadSHA256}
	if !validIdempotency(request) || len(in.Items) == 0 || len(in.Items) > skills.DefaultLimits().MaxSkills {
		return result, domain.Invalid
	}
	if in.WatchLocal != nil {
		if in.Kind != domain.LocalSkillImport || in.SnapshotID != "" {
			return result, invalidWatchImport
		}
		for _, choice := range in.Items {
			if choice.CurrentID != "" {
				return result, invalidWatchImport
			}
		}
	}
	release := s.guardFiles("import_skills:" + string(request.ScopeID) + ":" + request.Key)
	defer release()
	replay, err := view(ctx, s, func(r domain.Reader) (bool, error) {
		prior, err := r.Idempotency(request)
		if err != nil || prior == nil {
			return false, err
		}
		if err := json.Unmarshal(prior.Result, &result); err != nil {
			return false, err
		}
		for i := range result.Items {
			if err := refreshWatchReceipt(r, &result.Items[i]); err != nil {
				return false, err
			}
		}
		return true, nil
	})
	if err != nil || replay {
		return result, err
	}
	replacing := false
	for _, choice := range in.Items {
		if choice.DirectoryRevision != nil {
			if *choice.DirectoryRevision == "" || in.SnapshotID != "" || in.Kind != domain.LocalSkillImport || choice.CurrentID == "" {
				return result, changedImport
			}
			replacing = true
		}
	}
	batch, err := s.readImport(ctx, in.SkillPreviewInput)
	if replacing && errors.Is(err, domain.Invalid) {
		return result, changedImport
	}
	if err != nil {
		return result, err
	}
	if in.Commit != batch.Commit {
		return result, changedImport
	}
	byName := map[string]skills.ImportedSkill{}
	for _, item := range batch.Items {
		byName[item.Snapshot.Entry().ID.Name] = item
	}
	selected := make([]skills.ImportedSkill, len(in.Items))
	for i, choice := range in.Items {
		item, ok := byName[choice.Name]
		if !ok || choice.ContentSHA256 != item.Snapshot.Version() || choice.SnapshotID != importedRecord(in.ProjectID, item, batch.Commit).ID {
			return result, changedImport
		}
		delete(byName, choice.Name)
		selected[i] = item
	}
	for _, item := range selected {
		if _, err := s.saveArchive(item.Snapshot); err != nil {
			return result, err
		}
	}
	return commitMutation(ctx, s, request, nil, func(tx domain.Transaction, events *[]domain.Event) (domain.Page[domain.SkillSnapshot], error) {
		if in.ProjectID != "" {
			if err := requireActiveScope(tx, domain.Scope{ProjectID: in.ProjectID}); err != nil {
				return result, err
			}
		}
		for i, item := range selected {
			status, watch, err := importStatus(tx, in.SkillPreviewInput, item, batch.Commit)
			if err != nil {
				return result, err
			}
			choice := in.Items[i]
			revision := ""
			if choice.DirectoryRevision != nil {
				revision = *choice.DirectoryRevision
			}
			if status.CurrentID != choice.CurrentID || status.CurrentCommit != choice.CurrentCommit || status.DirectoryRevision != revision {
				return result, changedImport
			}
			record := status.Skill
			if record.Conflict {
				return result, domain.Problem{Code: domain.Conflict, Message: "这个范围内已有同名技能，请核对来源后重新预览"}
			}
			if err := tx.SaveSkillImportSource(in.ProjectID, record.SourceURI, item.Source); err != nil {
				return result, err
			}
			saved, err := selectImportedSkill(tx, events, record, status.CurrentID, status.CurrentCommit)
			if err != nil {
				return result, err
			}
			if item.Source.Kind == domain.LocalSkillImport {
				enable := in.WatchLocal != nil && *in.WatchLocal
				if item.DirectoryID == "" && enable {
					return result, unavailableWatch
				}
				if watch.ObservedSHA256 != nil || enable {
					watch.ObservedSHA256 = &record.ContentSHA256
				}
				watch.DirectoryID = item.DirectoryID
				saved, err = saveLocalWatch(tx, events, saved, watch, saved.ID == status.CurrentID)
				if err != nil {
					return result, err
				}
			}
			result.Items = append(result.Items, saved)
		}
		return result, nil
	})
}

func selectImportedSkill(tx domain.Transaction, events *[]domain.Event, record domain.SkillSnapshot, currentID domain.ID, currentCommit string) (domain.SkillSnapshot, error) {
	saved, err := saveSkillRecord(tx, events, record)
	if saved.Access != nil && saved.Access.Removed {
		return domain.SkillSnapshot{}, changedSkill
	}
	if err != nil || record.Commit == "" || record.ID == currentID && record.Commit == currentCommit {
		return saved, err
	}
	if err := tx.SelectSkillCommit(record); err != nil {
		return domain.SkillSnapshot{}, err
	}
	if record.ID == currentID {
		emit(events, domain.EventSkill, domain.Scope{ProjectID: record.ProjectID}, record.ID)
	}
	saved.Commit = record.Commit
	return saved, nil
}

func (s *Service) SkillVersions(ctx context.Context, project, id domain.ID, q domain.PageQuery) (domain.SkillVersions, error) {
	return view(ctx, s, func(r domain.Reader) (domain.SkillVersions, error) {
		var out domain.SkillVersions
		record, source, err := r.ImportedSkill(project, id)
		if err != nil {
			return out, err
		}
		out.SkillImportSource = displaySource(source)
		current, err := r.SkillSourceLatest(domain.Scope{ProjectID: project}, record.Source, record.SourceURI)
		if err != nil {
			return out, err
		}
		out.CurrentID, out.CurrentCommit = current.ID, current.Commit
		out.Page, err = r.SkillVersions(project, record.SourceURI, q)
		return out, err
	})
}

func (s *Service) RollbackSkill(ctx context.Context, id domain.ID, in domain.SkillRollbackInput, m domain.Mutation) (domain.SkillSnapshot, error) {
	replay := true
	result, err := mutate(ctx, s, "rollback_skill:"+string(id), domain.LocalUser, skillScopeID(in.ProjectID), m, func(tx domain.Transaction, events *[]domain.Event) (domain.SkillSnapshot, error) {
		replay = false
		scope := domain.Scope{ProjectID: in.ProjectID}
		if scope.ProjectID != "" {
			if err := requireActiveScope(tx, scope); err != nil {
				return domain.SkillSnapshot{}, err
			}
		}
		record, source, err := tx.ImportedSkill(in.ProjectID, id)
		if err != nil {
			return record, err
		}
		current, err := tx.SkillSourceLatest(scope, record.Source, record.SourceURI)
		if err != nil {
			return record, err
		}
		if current.ID != in.CurrentID || current.Commit != in.CurrentCommit {
			return record, changedImport
		}
		if _, err := s.loadArchive(record, "SKILL.md"); err != nil {
			return record, domain.Problem{Code: domain.PreconditionFailed, Message: "技能快照不完整，已保留当前版本"}
		}
		saved, err := selectImportedSkill(tx, events, record, current.ID, current.Commit)
		if err != nil || source.Kind != domain.LocalSkillImport || saved.ID == current.ID {
			return saved, err
		}
		watch, err := tx.LocalSkillWatch(record.SourceURI)
		if err != nil || watch.Generation == 0 {
			return saved, err
		}
		return saveLocalWatch(tx, events, saved, watch, false)
	})
	if replay && err == nil {
		err = s.read(ctx, func(r domain.Reader) error { return refreshWatchReceipt(r, &result) })
	}
	return result, err
}

func refreshWatchReceipt(r domain.Reader, record *domain.SkillSnapshot) error {
	if !strings.HasPrefix(record.SourceURI, "import/local/") {
		return nil
	}
	watch, err := r.LocalSkillWatch(record.SourceURI)
	record.LocalWatch = ""
	if watch.SnapshotID == record.ID {
		record.LocalWatch = watch.State(record.ContentSHA256)
	}
	return err
}
