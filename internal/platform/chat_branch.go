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
	var admission directAdmission
	result, err := guardedMutation(ctx, s, "create_chat_branch", domain.LocalUser, "workspace", m, func(tx domain.Transaction) error {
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
		if in.Worktree != nil {
			branch.Worktree = &domain.BranchWorktree{BranchWorktreeInput: *in.Worktree}
		}
		admission, err = s.directAdmission(ctx, tx, domain.DirectChat{DirectChatInput: input, Branch: branch,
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
		if base := chat.Branch.Worktree; base != nil {
			head, err := branchHead(ctx, admission.repository)
			if err != nil {
				return domain.DirectChat{}, err
			}
			if head != base.BaseCommit {
				return domain.DirectChat{}, branchBaseChanged
			}
			base.RepositoryName = admission.repository.Name
		}
		if err := tx.InsertChatBranch(chat); err != nil {
			return domain.DirectChat{}, err
		}
		emit(events, domain.EventDirectChat, domain.Scope{}, chat.ID)
		return tx.DirectChat(chat.ID)
	})
	if err == nil && in.Worktree != nil && result.ID != chat.ID {
		err = s.read(ctx, func(r domain.Reader) error {
			current, err := s.directChat(r, result.ID)
			if err != nil {
				return err
			}
			if current.Branch == nil || current.Branch.Worktree == nil || current.Branch.Worktree.BranchWorktreeInput != *in.Worktree ||
				current.Branch.Source != in.Source || current.ProjectID != point.projectID || current.BotID != in.BotID {
				return domain.PreconditionFailed
			}
			_, err = s.directAdmission(ctx, r, current, "", false)
			return err
		})
		if err != nil {
			return domain.DirectChat{}, err
		}
	}
	return result, err
}

var branchInternalLink = regexp.MustCompile(`(?i)(?:https?://[^/\s\x60]+)?/api/v1/[^\s)\]>"'\x60]+|file://[^\s)\]>"'\x60]+`)
var branchLocalLink = regexp.MustCompile(`(?i)^\([ \t]*<?(?:/|file://|https?://[^/\s]+/api/v1/)`)
var branchFence = regexp.MustCompile(`(?m)^ {0,3}(\x60{3,}|~{3,}).*$`)
var branchTicks = regexp.MustCompile(`\x60+|\n[ \t\r]*\n`)

func branchCodeEnds(content string) map[int]int {
	ends := make(map[int]int)
	inline := func(start, end int) {
		runs := branchTicks.FindAllStringIndex(content[start:end], -1)
		next := make(map[int]int)
		for i := len(runs) - 1; i >= 0; i-- {
			left, right := start+runs[i][0], start+runs[i][1]
			if content[left] == '\n' {
				clear(next)
				continue
			}
			if close := next[right-left]; close != 0 {
				ends[left] = close
			}
			next[right-left] = right
		}
	}
	start, fence := 0, ""
	for _, match := range branchFence.FindAllStringSubmatchIndex(content, -1) {
		mark, info := content[match[2]:match[3]], content[match[3]:match[1]]
		if fence == "" {
			if mark[0] == '`' && strings.Contains(info, "`") {
				continue
			}
			inline(start, match[0])
			start, fence = match[0], mark
			ends[start] = len(content)
		} else if strings.HasPrefix(mark, fence) && strings.TrimSpace(info) == "" {
			ends[start] = match[1]
			start, fence = match[1], ""
		}
	}
	if fence == "" {
		inline(start, len(content))
	}
	return ends
}

func branchLinkLabels(content string) string {
	if !strings.Contains(content, "](") {
		return content
	}
	code := branchCodeEnds(content)
	remove := make(map[int]int)
	var labels []int
	lastClose := strings.LastIndexByte(content, ')')
	for i := 0; i < lastClose; i++ {
		if end := code[i]; end != 0 {
			i = end - 1
			continue
		}
		switch content[i] {
		case '\\':
			i++
			continue
		case '[':
			labels = append(labels, i)
			continue
		case ']':
			if len(labels) == 0 {
				continue
			}
		default:
			continue
		}
		start := labels[len(labels)-1]
		labels = labels[:len(labels)-1]
		if !branchLocalLink.MatchString(content[i+1:]) {
			continue
		}
		label, end, ok := parseMarkdownLink(content, start)
		if !ok || start+len(label)+1 != i {
			continue
		}
		labelStart := start + 1
		if start > 0 && content[start-1] == '!' {
			start--
		}
		remove[start], remove[i] = labelStart, end
		i = end - 1
	}
	if len(remove) == 0 {
		return content
	}
	var out strings.Builder
	out.Grow(len(content))
	for i := 0; i < len(content); {
		if end := remove[i]; end != 0 {
			if content[i] == ']' && strings.Contains(content[i:end], "/attachments/") {
				out.WriteString("（附件未带入）")
			}
			i = end
			continue
		}
		out.WriteByte(content[i])
		i++
	}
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
