package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/skills"
)

var (
	invalidWatchImport = domain.Problem{Code: domain.Invalid, Message: "只能在首次导入本地技能时选择监听，请分开导入已有技能和新技能"}
	unavailableWatch   = domain.Problem{Code: domain.PreconditionFailed, Message: "无法核验原技能目录，已保留当前快照，请检查来源"}
	changedWatch       = domain.Problem{Code: domain.PreconditionFailed, Message: "技能版本或监听设置已变更，请刷新后重试"}
)

type localSkillTarget struct {
	record domain.SkillSnapshot
	source domain.SkillImportSource
	watch  domain.LocalSkillWatch
}

func currentLocalSkill(r domain.Reader, project, id domain.ID) (localSkillTarget, error) {
	var target localSkillTarget
	scope := domain.Scope{ProjectID: project}
	if project != "" {
		if err := requireActiveScope(r, scope); err != nil {
			return target, err
		}
	}
	record, source, err := r.ImportedSkill(project, id)
	if err != nil {
		return target, err
	}
	if source.Kind != domain.LocalSkillImport {
		return target, domain.Problem{Code: domain.Invalid, Message: "只能监听本地导入的技能"}
	}
	current, err := r.SkillSourceLatest(scope, record.Source, record.SourceURI)
	if err != nil {
		return target, err
	}
	if current.ID != id || record.Access != nil && record.Access.Removed {
		return target, changedWatch
	}
	watch, err := r.LocalSkillWatch(record.SourceURI)
	if err != nil {
		return target, err
	}
	if watch.SnapshotID != "" && watch.SnapshotID != id {
		return target, changedWatch
	}
	return localSkillTarget{record, source, watch}, nil
}

func saveLocalWatch(tx domain.Transaction, events *[]domain.Event, record domain.SkillSnapshot, watch domain.LocalSkillWatch, notify bool) (domain.SkillSnapshot, error) {
	watch.Generation++
	watch.SnapshotID = record.ID
	if err := tx.SaveLocalSkillWatch(record.SourceURI, watch); err != nil {
		return domain.SkillSnapshot{}, err
	}
	state := watch.State(record.ContentSHA256)
	if notify && state != record.LocalWatch {
		emit(events, domain.EventSkill, domain.Scope{ProjectID: record.ProjectID}, record.ID)
	}
	record.LocalWatch = state
	return record, nil
}

func (s *Service) inspectLocalSkill(ctx context.Context, source domain.SkillImportSource, project domain.ID, uri, directory string) (string, string, error) {
	preview, err := skills.CheckLocal(ctx, source, s.cfg.DataDir, directory)
	if err != nil || len(preview.Items) != 1 {
		return "", "", unavailableWatch
	}
	item := preview.Items[0]
	if item.DirectoryID == "" || importedRecord(project, item, "").SourceURI != uri {
		return "", "", unavailableWatch
	}
	return item.DirectoryID, item.Snapshot.Version(), nil
}

func (s *Service) SetSkillLocalWatch(ctx context.Context, id domain.ID, in domain.SkillWatchInput, m domain.Mutation) (domain.SkillSnapshot, error) {
	var result domain.SkillSnapshot
	request := domain.IdempotencyRecord{Operation: "skill_local_watch:" + string(id), ActorID: domain.LocalUser, ScopeID: skillScopeID(in.ProjectID), Key: m.Key, PayloadSHA256: m.PayloadSHA256}
	if !validIdempotency(request) || in.Enabled == nil {
		return result, domain.Invalid
	}
	release := s.guardFiles(request.Operation + ":" + request.Key)
	defer release()
	var target localSkillTarget
	var replay bool
	err := s.read(ctx, func(r domain.Reader) error {
		var err error
		target, err = currentLocalSkill(r, in.ProjectID, id)
		if err != nil {
			return err
		}
		prior, err := r.Idempotency(request)
		if err != nil {
			return err
		}
		enabled := target.watch.ObservedSHA256 != nil
		if prior == nil {
			if enabled == *in.Enabled {
				return changedWatch
			}
			return nil
		}
		var generation int64
		if err := json.Unmarshal(prior.Result, &generation); err != nil {
			return err
		}
		if generation != target.watch.Generation || enabled != *in.Enabled {
			return changedWatch
		}
		replay = true
		return nil
	})
	if err != nil || replay {
		return target.record, err
	}
	watch := target.watch
	watch.ObservedSHA256 = nil
	if *in.Enabled {
		directory, digest, err := s.inspectLocalSkill(ctx, target.source, in.ProjectID, target.record.SourceURI, watch.DirectoryID)
		if err != nil {
			return result, err
		}
		watch.DirectoryID = directory
		watch.ObservedSHA256 = &digest
	}
	_, err = commitMutation(ctx, s, request, nil, func(tx domain.Transaction, events *[]domain.Event) (int64, error) {
		current, err := currentLocalSkill(tx, in.ProjectID, id)
		if err != nil {
			return 0, err
		}
		if current.watch.Generation != watch.Generation || current.source != target.source {
			return 0, changedWatch
		}
		result, err = saveLocalWatch(tx, events, current.record, watch, true)
		return watch.Generation + 1, err
	})
	return result, err
}

func (s *Service) refreshLocalSkillWatches(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var after string
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		const pageSize = 8
		page, err := view(ctx, s, func(r domain.Reader) ([]domain.WatchedSkill, error) { return r.WatchedSkills(after, pageSize) })
		if err != nil && ctx.Err() == nil {
			slog.Warn("无法读取本地技能监听设置")
		}
		for _, item := range page {
			if ctx.Err() != nil {
				return
			}
			after = item.SourceURI
			_, observed, _ := s.inspectLocalSkill(ctx, item.Source, item.ProjectID, item.SourceURI, item.DirectoryID)
			if ctx.Err() != nil {
				return
			}
			if observed == *item.ObservedSHA256 {
				continue
			}
			if err := s.recordLocalObservation(ctx, item, observed); err != nil && ctx.Err() == nil {
				slog.Warn("无法保存本地技能检查结果")
			}
		}
		if len(page) < pageSize {
			after = ""
		}
		timer.Reset(skillRefreshInterval)
	}
}

func (s *Service) recordLocalObservation(ctx context.Context, item domain.WatchedSkill, observed string) error {
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		current, err := currentLocalSkill(tx, item.ProjectID, item.SnapshotID)
		if errors.Is(err, domain.NotFound) || errors.Is(err, domain.PreconditionFailed) || errors.Is(err, archivedScope) {
			return nil
		}
		if err != nil {
			return err
		}
		watch := current.watch
		if watch.Generation != item.Generation || watch.ObservedSHA256 == nil || *watch.ObservedSHA256 != *item.ObservedSHA256 ||
			current.source != item.Source || current.record.SourceURI != item.SourceURI {
			return nil
		}
		watch.ObservedSHA256 = &observed
		if err := tx.SaveLocalSkillWatch(item.SourceURI, watch); err != nil {
			return err
		}
		if watch.State(current.record.ContentSHA256) != current.record.LocalWatch {
			emit(events, domain.EventSkill, domain.Scope{ProjectID: item.ProjectID}, item.SnapshotID)
		}
		return nil
	})
}
