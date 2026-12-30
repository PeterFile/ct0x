package platform

import (
	"context"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

type checkedBotDocuments struct {
	ref      botSessionRef
	versions []domain.BotDocument
}

type botSessionReference struct {
	contextpack.BotReference
	Private        bool `json:",omitempty"`
	SourceRevision string
	ItemID         domain.ID
	Scope          domain.Scope
	ExpiresAt      *time.Time
}

func (s *Service) checkBotDocuments(ctx context.Context, ref botSessionRef) checkedBotDocuments {
	var checked checkedBotDocuments
	if ref.BotID == "" || s.nodes[ref.NodeID] == nil {
		return checked
	}
	switch c := ref.Conversation.(type) {
	case channelConversation, subareaConversation:
	case directConversation:
		if c.OwnerID != domain.LocalUser {
			return checked
		}
	case branchConversation:
		if c.OwnerID != domain.LocalUser {
			return checked
		}
	default:
		return checked
	}
	bot, err := s.Bot(ctx, ref.BotID)
	if err != nil || bot.WorkspaceID != ref.WorkspaceID {
		return checked
	}
	roots, err := s.openDocumentRoots(ctx)
	if err != nil {
		return checked
	}
	defer roots.data.Close()
	checked.ref = ref
	for _, kind := range []domain.BotDocumentKind{domain.UserDocument, domain.SoulDocument, domain.MemoryDocument} {
		doc, err := s.accessDocument(ctx, ref.BotID, kind, roots, nil)
		if err == nil && !doc.Missing && !doc.Conflict && doc.InvalidBackup == "" && strings.TrimSpace(doc.Content) != "" {
			checked.versions = append(checked.versions, doc)
		}
	}
	return checked
}

func (checked checkedBotDocuments) references(r domain.Reader, ref botSessionRef, scope domain.Scope, at time.Time) []botSessionReference {
	if ref != checked.ref {
		return nil
	}
	private := false
	switch ref.Conversation.(type) {
	case directConversation, branchConversation:
		private = true
	}
	var refs []botSessionReference
	for _, verified := range checked.versions {
		doc, err := r.BotDocumentVersion(verified.BotDocumentKey, "")
		if err != nil || doc.Revision != verified.Revision || doc.File != verified.File || doc.Content != verified.Content || doc.Missing || doc.Conflict {
			continue
		}
		if pending, err := r.PendingDocumentWrite(doc.BotDocumentKey); err != nil || pending != nil {
			continue
		}
		if doc.Kind != domain.MemoryDocument {
			refs = append(refs, botSessionReference{
				BotReference: contextpack.BotReference{Kind: doc.Kind, Content: doc.Content}, SourceRevision: doc.Revision,
			})
			continue
		}
		memory, err := memoryForDocument(r, doc, at)
		if err != nil || memory.Conflict || memory.BotID != ref.BotID || memory.Revision != doc.Revision {
			continue
		}
		for _, item := range memory.Items {
			if item.Private && !private || item.Issue != "" || item.ID == "" || item.SourceRevision == "" ||
				item.ExpiresAt != nil && !at.Before(*item.ExpiresAt) ||
				item.ProjectID != "" && item.ProjectID != scope.ProjectID ||
				item.ChannelID != "" && (item.ProjectID == "" || item.ChannelID != scope.ChannelID) {
				continue
			}
			refs = append(refs, botSessionReference{
				BotReference:   contextpack.BotReference{Kind: doc.Kind, Content: item.Content},
				SourceRevision: item.SourceRevision, ItemID: item.ID, ExpiresAt: item.ExpiresAt, Private: item.Private,
				Scope: domain.Scope{ProjectID: item.ProjectID, ChannelID: item.ChannelID},
			})
		}
	}
	return refs
}
