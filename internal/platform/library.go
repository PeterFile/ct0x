package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/skills"
)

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
		if scope.ProjectID != "" {
			if err := requireActiveScope(tx, scope); err != nil {
				return domain.SkillSnapshot{}, err
			}
		}
		if in.CurrentID != nil {
			if in.ProjectID != "" || in.PromoteFrom != "" {
				return domain.SkillSnapshot{}, domain.Invalid
			}
			head, err := tx.SkillSourceLatest(scope, record.Source, record.SourceURI)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return domain.SkillSnapshot{}, err
			}
			if head.ID != *in.CurrentID {
				return domain.SkillSnapshot{}, changedSkill
			}
			if head.ID == "" {
				conflict, err := tx.SkillImportConflict("", record.Name, record.SourceURI)
				if err != nil {
					return domain.SkillSnapshot{}, err
				}
				if conflict {
					return domain.SkillSnapshot{}, domain.Conflict
				}
			}
		}
		saved, err := saveSkillRecord(tx, events, record)
		if saved.Access != nil && saved.Access.Removed {
			return domain.SkillSnapshot{}, changedSkill
		}
		return saved, err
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
		_, err = currentMemberAccess(r, a)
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

func skillSnapshotID(r domain.SkillSnapshot) domain.ID {
	return domain.ID(hash(string(r.Source) + "\x00" + r.SourceURI + "\x00" + r.ContentSHA256))
}

func saveSkillRecord(tx domain.Transaction, events *[]domain.Event, r domain.SkillSnapshot) (domain.SkillSnapshot, error) {
	scope := domain.Scope{ProjectID: r.ProjectID, ChannelID: r.ChannelID}
	r.ID = skillSnapshotID(r)
	latest, err := tx.SkillSourceLatest(scope, r.Source, r.SourceURI)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return r, err
	}
	at := now()
	if !latest.ObservedAt.IsZero() && !at.After(latest.ObservedAt) {
		at = latest.ObservedAt.Add(time.Nanosecond)
	}
	existing, err := tx.Skill(scope, r.ID)
	if err == nil {
		if latest.ID != existing.ID {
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
