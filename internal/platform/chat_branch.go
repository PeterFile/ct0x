package platform

import (
	"context"
	"regexp"
	"strings"

	"agentworkspace/internal/domain"
)

type branchPoint struct {
	projectID  domain.ID
	title      string
	generation int64
	through    int64
}

func (s *Service) branchPoint(r domain.Reader, src domain.BranchSource) (branchPoint, error) {
	var point branchPoint
	if src.MessageID == "" {
		return point, domain.Invalid
	}
	if src.DirectChatID != "" {
		if src.ProjectID != "" || src.ChannelID != "" || src.SubareaID != "" {
			return point, domain.Invalid
		}
		c, err := s.directChat(r, src.DirectChatID)
		if err != nil {
			return point, err
		}
		msg, err := r.DirectMessage(c.ID, src.MessageID)
		if err != nil {
			return point, err
		}
		return branchPoint{projectID: c.ProjectID, title: c.Title, generation: c.Session.Generation, through: msg.Sequence}, nil
	}
	if src.ProjectID == "" || src.ChannelID == "" {
		return point, domain.Invalid
	}
	scope := domain.Scope{ProjectID: src.ProjectID, ChannelID: src.ChannelID}
	channel, err := r.Channel(scope)
	if err != nil {
		return point, err
	}
	if channel.ArchivedAt != nil {
		return point, archivedScope
	}
	title := channel.Name
	if src.SubareaID != "" {
		task, err := r.Task(scope, src.SubareaID)
		if err != nil {
			return point, err
		}
		title = task.Title
	}
	msg, err := r.Message(scope, src.MessageID)
	if err != nil {
		return point, err
	}
	if msg.Background || msg.SubareaID != src.SubareaID {
		return point, domain.NotFound
	}
	return branchPoint{projectID: src.ProjectID, title: title, generation: 1, through: msg.Sequence}, nil
}

func (s *Service) CreateBranch(ctx context.Context, in domain.BranchInput, m domain.Mutation) (domain.DirectChat, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.BotID == "" || !validDirectTitle(in.Title) || in.Model != nil && in.Model.ProviderID == "" {
		return domain.DirectChat{}, domain.Invalid
	}
	var chat domain.DirectChat
	var point branchPoint
	return guardedMutation(ctx, s, "create_chat_branch", domain.LocalUser, "workspace", m, func(tx domain.Transaction) error {
		var err error
		point, err = s.branchPoint(tx, in.Source)
		if err != nil {
			return err
		}
		workspace, err := tx.Workspace()
		if err != nil {
			return err
		}
		input := domain.DirectChatInput{BotID: in.BotID, ProjectID: point.projectID, Title: in.Title}
		if input.Title == "" {
			title := []rune(strings.Join(strings.Fields(point.title), " "))
			input.Title = string(title[:min(len(title), 117)]) + "的分支"
		}
		branch := &domain.ChatBranch{Source: in.Source, SourceTitle: point.title, Model: in.Model}
		admission, err := s.directAdmission(ctx, tx, domain.DirectChat{DirectChatInput: input, Branch: branch,
			WorkspaceID: workspace.ID, NodeID: s.defaultNode}, "", false)
		if err != nil {
			return err
		}
		chat = newDirectChat(input, admission.directTarget)
		chat.Branch, chat.ParentGeneration = branch, point.generation
		_, err = directBudget(tx, chat.ProjectID, admission.route, chat.CreatedAt)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.DirectChat, error) {
		if err := tx.InsertDirectChat(chat); err != nil {
			return domain.DirectChat{}, err
		}
		if err := copyBranchMessages(tx, chat, point.through); err != nil {
			return domain.DirectChat{}, err
		}
		if err := tx.InsertChatBranch(chat); err != nil {
			return domain.DirectChat{}, err
		}
		emit(events, domain.EventDirectChat, domain.Scope{}, chat.ID)
		return tx.DirectChat(chat.ID)
	})
}

var branchInternalLink = regexp.MustCompile(`(?i)(?:https?://[^/\s]+)?/api/v1/[^\s)\]>"']+|file://[^\s)\]>"']+`)
var branchLocalLink = regexp.MustCompile(`(?i)!?\[[^\]\r\n]*\]\([ \t]*<?(?:/|file://|https?://[^/\s]+/api/v1/)`)

func branchLinkLabels(content string) string {
	var out strings.Builder
	from := 0
	for _, match := range branchLocalLink.FindAllStringIndex(content, -1) {
		start := match[0]
		if start < from {
			continue
		}
		if content[start] == '!' {
			start++
		}
		label, end, ok := parseMarkdownLink(content, start)
		if !ok {
			continue
		}
		target := content[start+len(label)+3 : end-1]
		if start > 0 && isASCIIWordByte(content[start-1]) && !branchInternalLink.MatchString(target) {
			continue
		}
		out.WriteString(content[from:match[0]])
		out.WriteString(label)
		if strings.Contains(target, "/attachments/") {
			out.WriteString("（附件未带入）")
		}
		from = end
	}
	if from == 0 {
		return content
	}
	out.WriteString(content[from:])
	return out.String()
}

func branchText(item domain.BranchMessage) string {
	displayOwnerAnnouncement(&item.Message)
	content := branchInternalLink.ReplaceAllStringFunc(branchLinkLabels(item.Content), func(target string) string {
		if strings.Contains(target, "/attachments/") {
			return "附件未带入"
		}
		return "原链接未带入"
	})
	for _, name := range item.AttachmentNames {
		if !strings.Contains(content, name) {
			content += "\n" + name + "（附件未带入）"
		}
	}
	return content
}

func copyBranchMessages(tx domain.Transaction, c domain.DirectChat, through int64) error {
	ids := make(map[domain.ID]domain.ID)
	var after int64
	for after < through {
		items, err := tx.BranchMessages(c.Branch.Source, after, through)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return domain.NotFound
		}
		for _, item := range items {
			msg := domain.Message{ID: newID(), DirectChatID: c.ID, SenderID: item.SenderID, SourceKind: item.SourceKind,
				InheritedAuthor: item.InheritedAuthor, Content: branchText(item),
				ReplyToMessageID: ids[item.ReplyToMessageID], CreatedAt: item.CreatedAt}
			switch msg.SourceKind {
			case domain.SourceUser, domain.SourcePolicy:
				msg.SourceKind, msg.InheritedAuthor = domain.SourceUser, "你"
			case domain.SourcePlatform:
				if msg.InheritedAuthor == "" {
					msg.InheritedAuthor = "平台"
				}
			case domain.SourceMember:
				if msg.InheritedAuthor == "" {
					msg.InheritedAuthor = "成员"
				}
			case "unknown":
				msg.SourceKind, msg.InheritedAuthor = domain.SourcePlatform, "来源未知"
			default:
				return domain.Invalid
			}
			if _, err := tx.InsertDirectMessage(msg); err != nil {
				return err
			}
			after, ids[item.ID] = item.Sequence, msg.ID
		}
	}
	c.Branch.MessageCount = len(ids)
	c.Branch.AnchorMessageID = ids[c.Branch.Source.MessageID]
	if c.Branch.AnchorMessageID == "" {
		return domain.NotFound
	}
	return nil
}
