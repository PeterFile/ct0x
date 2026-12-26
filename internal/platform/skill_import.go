package platform

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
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
			return err
		}
		return nil
	})
	if err != nil {
		return preview, err
	}
	preview, err = skills.Preview(ctx, in.SkillImportSource, s.cfg.DataDir, s.cfg.SkillHTTP)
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

func importStatus(r domain.Reader, record domain.SkillSnapshot) (domain.SkillPreviewItem, error) {
	var err error
	record.Conflict, err = r.SkillImportConflict(record.ProjectID, record.Name, record.SourceURI)
	if err != nil {
		return domain.SkillPreviewItem{}, err
	}
	current, err := r.SkillSourceLatest(domain.Scope{ProjectID: record.ProjectID}, record.Source, record.SourceURI)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return domain.SkillPreviewItem{}, err
	}
	return domain.SkillPreviewItem{Skill: record, CurrentID: current.ID, CurrentCommit: current.Commit}, nil
}

func (s *Service) PreviewSkills(ctx context.Context, in domain.SkillPreviewInput) (domain.SkillImportPreview, error) {
	batch, err := s.readImport(ctx, in)
	if err != nil {
		return domain.SkillImportPreview{}, err
	}
	preview := domain.SkillImportPreview{SkillImportSource: displaySource(batch.Source), Commit: batch.Commit}
	err = s.read(ctx, func(r domain.Reader) error {
		for _, item := range batch.Items {
			status, err := importStatus(r, importedRecord(in.ProjectID, item, batch.Commit))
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
	release := s.guardFiles("import_skills:" + string(request.ScopeID) + ":" + request.Key)
	defer release()
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) { return r.Idempotency(request) })
	if err != nil {
		return result, err
	}
	if prior != nil {
		err = json.Unmarshal(prior.Result, &result)
		return result, err
	}
	batch, err := s.readImport(ctx, in.SkillPreviewInput)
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
			record := importedRecord(in.ProjectID, item, batch.Commit)
			status, err := importStatus(tx, record)
			if err != nil {
				return result, err
			}
			if status.CurrentID != in.Items[i].CurrentID || status.CurrentCommit != in.Items[i].CurrentCommit {
				return result, changedImport
			}
			if status.Skill.Conflict {
				return result, domain.Problem{Code: domain.Conflict, Message: "这个范围内已有同名技能，请核对来源后重新预览"}
			}
			if err := tx.SaveSkillImportSource(in.ProjectID, record.SourceURI, item.Source); err != nil {
				return result, err
			}
			saved, err := selectImportedSkill(tx, events, record, status.CurrentID, status.CurrentCommit)
			if err != nil {
				return result, err
			}
			result.Items = append(result.Items, saved)
		}
		return result, nil
	})
}

func selectImportedSkill(tx domain.Transaction, events *[]domain.Event, record domain.SkillSnapshot, currentID domain.ID, currentCommit string) (domain.SkillSnapshot, error) {
	saved, err := saveSkillRecord(tx, events, record)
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
	return mutate(ctx, s, "rollback_skill:"+string(id), domain.LocalUser, skillScopeID(in.ProjectID), m, func(tx domain.Transaction, events *[]domain.Event) (domain.SkillSnapshot, error) {
		scope := domain.Scope{ProjectID: in.ProjectID}
		if scope.ProjectID != "" {
			if err := requireActiveScope(tx, scope); err != nil {
				return domain.SkillSnapshot{}, err
			}
		}
		record, _, err := tx.ImportedSkill(in.ProjectID, id)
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
		return selectImportedSkill(tx, events, record, current.ID, current.Commit)
	})
}
