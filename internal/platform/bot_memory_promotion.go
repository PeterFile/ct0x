package platform

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"agentworkspace/internal/domain"
)

const promotionNotice = "已确认一条来自 Bot 记忆的项目经验。"

var promotionChanged = domain.Problem{Code: domain.PreconditionFailed, Message: "记忆、收录内容或目标已变化，请重新核对并预览"}

func (s *Service) lockPromotionMemory(ctx context.Context, bot domain.ID) (botDocument, func(), error) {
	if _, err := s.Bot(ctx, bot); err != nil {
		return botDocument{}, nil, err
	}
	roots, err := s.openDocumentRoots(ctx)
	if err != nil {
		return botDocument{}, nil, err
	}
	defer roots.data.Close()
	return s.lockDocument(domain.BotDocumentKey{BotID: bot, Kind: domain.MemoryDocument}, roots, false)
}

func (d botDocument) promotionItem(r domain.Reader, draft domain.MemoryPromotionDraft) (domain.MemoryItem, error) {
	var empty domain.MemoryItem
	current, err := r.BotDocumentVersion(d.key, "")
	if err != nil {
		return empty, err
	}
	if current.Revision != draft.BaseRevision || current.Missing {
		return empty, promotionChanged
	}
	pending, err := r.PendingDocumentWrite(d.key)
	if err != nil {
		return empty, err
	}
	if pending != nil || current.Conflict {
		return empty, documentConflict
	}
	for before := int64(0); ; {
		backups, err := r.DocumentBackups(d.key, before, documentScanBatch)
		if err != nil {
			return empty, err
		}
		for _, backup := range backups {
			snap, err := d.disk.Read(backup.Operation)
			if errors.Is(err, domain.Invalid) || err == nil && snap.File.Identity != "" && snap.File != backup.File {
				return empty, documentConflict
			}
			if err != nil {
				return empty, documentError(err)
			}
			before = backup.Sequence
		}
		if len(backups) < documentScanBatch {
			break
		}
	}
	snap, err := d.disk.Read("")
	if err != nil {
		return empty, documentError(err)
	}
	if snap.File != current.File || snap.Content != current.Content {
		return empty, promotionChanged
	}
	memory, err := memoryForDocument(r, current, now())
	if err != nil {
		return empty, err
	}
	for _, item := range memory.Items {
		if item.ID != draft.ID {
			continue
		}
		if item.Private {
			return empty, domain.Problem{Code: domain.Forbidden, Message: "保密记忆不能提升为项目经验"}
		}
		if item.Issue != "" || item.Revoked {
			break
		}
		if item.ProjectID != "" && item.ProjectID != draft.ProjectID || item.ChannelID != "" && item.ChannelID != draft.ChannelID {
			return empty, domain.Problem{Code: domain.Forbidden, Message: "请选择记忆生效范围内的项目和频道"}
		}
		if err := requireApprovedMemorySource(r, d.key.BotID, item); err != nil {
			return empty, err
		}
		return item, nil
	}
	return empty, domain.Problem{Code: domain.Conflict, Message: "这条记忆当前不可用，请重新读取并核对内容和期限"}
}

func (d botDocument) promotionPreview(r domain.Reader, in domain.MemoryPromotionDraft) (domain.MemoryPromotionPreview, error) {
	var out domain.MemoryPromotionPreview
	if in.BaseRevision == "" {
		return out, domain.Problem{Code: domain.PreconditionRequired, Message: "请先读取当前记忆版本"}
	}
	for _, field := range []*string{&in.Component, &in.ApplicableVersion, &in.Problem, &in.Decision, &in.Conditions} {
		*field = strings.TrimSpace(*field)
		if domain.ValidateBotDocument(*field) != nil {
			return out, domain.Problem{Code: domain.Invalid, Message: "每项内容须为不超过 64 KiB 的 UTF-8 文本，不能含有空字符"}
		}
	}
	if in.ID == "" || in.ProjectID == "" || in.ChannelID == "" || in.Component == "" ||
		in.ApplicableVersion == "" || in.Problem == "" || experienceConclusion(in.Decision) == "" {
		return out, domain.Problem{Code: domain.Invalid, Message: "请选择记忆、项目和频道，填写组件、适用版本、问题和结论"}
	}
	item, err := d.promotionItem(r, in)
	if err != nil {
		return out, err
	}
	project, err := r.Project(in.ProjectID)
	if err != nil {
		return out, err
	}
	channel, err := r.Channel(in.Scope)
	if err != nil {
		return out, err
	}
	if project.ArchivedAt != nil || channel.ArchivedAt != nil {
		return out, archivedScope
	}
	out = domain.MemoryPromotionPreview{
		MemoryPromotionDraft: in, BotID: d.key.BotID, SourceRevision: item.SourceRevision,
		ProjectName: project.Name, ChannelName: channel.Name,
	}
	if source := item.Source; source != nil && source.MessageID != "" && source.ProjectID == in.ProjectID && source.ChannelID == in.ChannelID {
		message, err := experienceMessage(r, in.Scope, source.MessageID)
		if err != nil {
			return domain.MemoryPromotionPreview{}, err
		}
		out.OriginalMessageID = message.ID
	} else {
		out.Notice = promotionNotice
	}
	mac := hmac.New(sha256.New, d.service.promotionKey[:])
	if err := json.NewEncoder(mac).Encode(out); err != nil {
		return domain.MemoryPromotionPreview{}, err
	}
	out.PreviewID = hex.EncodeToString(mac.Sum(nil))
	return out, nil
}

func (s *Service) PreviewMemoryPromotion(ctx context.Context, bot domain.ID, in domain.MemoryPromotionDraft) (domain.MemoryPromotionPreview, error) {
	doc, release, err := s.lockPromotionMemory(ctx, bot)
	if err != nil {
		return domain.MemoryPromotionPreview{}, err
	}
	defer release()
	return view(ctx, s, func(r domain.Reader) (domain.MemoryPromotionPreview, error) {
		return doc.promotionPreview(r, in)
	})
}

func (s *Service) PromoteMemory(ctx context.Context, bot domain.ID, in domain.MemoryPromotionConfirmation, m domain.Mutation) (domain.ProjectExperience, error) {
	var empty domain.ProjectExperience
	if !in.Confirm || m.Key == "" || len(m.PayloadSHA256) != 64 {
		return empty, domain.Invalid
	}
	if in.PreviewID == "" {
		return empty, domain.Problem{Code: domain.PreconditionRequired, Message: "请先预览要收录的项目经验"}
	}
	doc, release, err := s.lockPromotionMemory(ctx, bot)
	if err != nil {
		return empty, err
	}
	defer release()
	body, err := json.Marshal(in)
	if err != nil {
		return empty, domain.Invalid
	}
	m.PayloadSHA256 = hash(m.PayloadSHA256 + string(body))
	return mutate(ctx, s, "promote_memory", domain.LocalUser, bot, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectExperience, error) {
		preview, err := doc.promotionPreview(tx, in.MemoryPromotionDraft)
		if err != nil {
			return empty, err
		}
		if !hmac.Equal([]byte(preview.PreviewID), []byte(in.PreviewID)) || preview != in.MemoryPromotionPreview {
			return empty, promotionChanged
		}
		source := domain.ExperienceMemorySource{
			BotID: bot, SourceMemoryID: preview.ID, SourceRevision: preview.SourceRevision, SystemReceipt: preview.OriginalMessageID == "",
		}
		original := preview.OriginalMessageID
		if source.SystemReceipt {
			message, err := recordMessage(tx, events, preview.Scope, domain.Platform, domain.SourcePlatform, preview.Notice)
			if err != nil {
				return empty, err
			}
			original = message.ID
		}
		out, err := saveExperience(tx, events, preview.Scope, domain.ExperienceInput{
			ChannelID: preview.ChannelID, Problem: preview.Problem, Decision: preview.Decision, Component: preview.Component,
			ApplicableVersion: preview.ApplicableVersion, Conditions: preview.Conditions, OriginalMessageID: original,
		})
		if err != nil {
			return empty, err
		}
		if err := tx.InsertExperienceMemorySource(out.ID, source); err != nil {
			return empty, err
		}
		out.MemorySource = &source
		return out, nil
	})
}
