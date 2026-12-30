package platform

import (
	"context"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) BotMemory(ctx context.Context, id domain.ID) (domain.BotMemory, error) {
	return s.botMemory(ctx, id, nil, domain.Mutation{})
}

func (s *Service) ApplyMemoryAction(ctx context.Context, id domain.ID, in domain.MemoryAction, m domain.Mutation) (domain.BotMemory, error) {
	if m.Key == "" || len(m.PayloadSHA256) != 64 {
		return domain.BotMemory{}, domain.Invalid
	}
	if in.BaseRevision == "" {
		return domain.BotMemory{}, domain.Problem{Code: domain.PreconditionRequired, Message: "请先读取当前记忆版本"}
	}
	if in.Private != nil && (in.Action != "save" && in.Action != "resolve" || *in.Private && in.ChannelID != "") ||
		(in.Action == "organize") != (in.Selections != nil) ||
		(in.Action == "approve" || in.Action == "reject") != (in.CandidateID != "") ||
		in.ConfirmGlobal && (in.Action != "approve" || in.ProjectID != "") {
		return domain.BotMemory{}, domain.Invalid
	}
	switch in.Action {
	case "save", "resolve", "approve":
		if in.Action == "approve" && in.ID != "" {
			return domain.BotMemory{}, domain.Invalid
		}
		if in.Action == "resolve" && in.ID == "" || in.ChannelID != "" && in.ProjectID == "" {
			return domain.BotMemory{}, domain.Invalid
		}
		if err := domain.ValidateBotDocument(in.Content); err != nil {
			return domain.BotMemory{}, err
		}
		if strings.TrimSpace(in.Content) == "" || hasMemoryMarker(strings.Trim(in.Content, "\r\n")) {
			return domain.BotMemory{}, domain.Problem{Code: domain.Invalid, Message: "记忆内容不能为空或含有记忆标记"}
		}
	case "remove", "undo", "reject", "organize":
		if (in.Action == "remove") != (in.ID != "") || in.Content != "" || in.ProjectID != "" || in.ChannelID != "" || in.ExpiresAt != nil {
			return domain.BotMemory{}, domain.Invalid
		}
		if in.Action == "organize" && (len(in.Selections) == 0 || len(in.Selections) > domain.MaxBotDocumentBytes/len("x\n\n")) {
			return domain.BotMemory{}, domain.Invalid
		}
	default:
		return domain.BotMemory{}, domain.Invalid
	}
	return s.botMemory(ctx, id, &in, m)
}

func (s *Service) botMemory(ctx context.Context, id domain.ID, action *domain.MemoryAction, m domain.Mutation) (domain.BotMemory, error) {
	var result domain.BotMemory
	_, err := s.withBotDocument(ctx, id, domain.MemoryDocument, func(d botDocument, current domain.BotDocument) (domain.BotDocument, error) {
		var err error
		if action != nil {
			current, err = d.save(ctx, current, domain.BotDocumentInput{BaseRevision: action.BaseRevision}, action, m)
			if err != nil {
				return current, err
			}
		}
		result, err = view(ctx, s, func(r domain.Reader) (domain.BotMemory, error) {
			memory, err := memoryForDocument(r, current, now())
			if err != nil {
				return memory, err
			}
			memory.Organization, err = memoryOrganization(r, memory)
			return memory, err
		})
		return current, err
	})
	return result, err
}

func checkMemoryScope(r domain.Reader, edit *domain.MemoryWrite) error {
	if edit == nil || edit.Entry == nil || edit.Entry.ProjectID == "" || edit.Entry.Issue != "" {
		return nil
	}
	return requireActiveScope(r, domain.Scope{ProjectID: edit.Entry.ProjectID, ChannelID: edit.Entry.ChannelID})
}

func memoryEntry(index domain.MemoryIndex, id domain.ID) (domain.MemoryEntry, error) {
	if id == "" {
		return domain.MemoryEntry{}, nil
	}
	for _, e := range index.Entries {
		if e.ID == id {
			return e, nil
		}
	}
	return domain.MemoryEntry{}, domain.Problem{Code: domain.Conflict, Message: "找不到这条记忆，请重新读取后核对"}
}

func planMemoryWrite(r domain.Reader, current domain.BotDocument, in domain.MemoryAction, write *domain.DocumentWrite) error {
	index, err := readMemoryIndex(r, current)
	if err != nil {
		return err
	}
	if index.Broken || current.InvalidBackup != "" {
		return domain.Problem{Code: domain.Conflict, Message: "请先在 MEMORY.md 编辑页核对标记和文档版本"}
	}
	edit := &domain.MemoryWrite{PreviousID: in.ID}
	write.Memory = edit
	if in.Action == "organize" {
		edit.Organization = &domain.MemoryOrganization{At: now(), Selections: in.Selections}
		if err := checkMemoryOrganization(r, current, index, edit.Organization); err != nil {
			return err
		}
		write.Content, _ = organizedMemory(current, index, edit.Organization)
		return nil
	}
	if in.Action == "undo" {
		if index.UndoRevision == "" || index.UndoRevision != current.ParentRevision {
			return domain.Problem{Code: domain.Conflict, Message: "当前记忆没有可撤销的操作"}
		}
		previous, err := r.BotDocumentVersion(current.BotDocumentKey, index.UndoRevision)
		if err != nil {
			return err
		}
		prior, err := readMemoryIndex(r, previous)
		if err != nil {
			return err
		}
		write.Content, write.Missing, write.RestoreRevision = previous.Content, previous.Missing, previous.Revision
		if index.UndoOrganization != nil {
			edit.Organization = index.UndoOrganization
			return checkMemoryOrganization(r, previous, prior, edit.Organization)
		}
		entry, err := memoryEntry(prior, index.UndoID)
		if err != nil {
			return err
		}
		edit.Entry = &entry
		return checkMemoryScope(r, edit)
	}
	old, err := memoryEntry(index, in.ID)
	if err != nil {
		return err
	}
	if in.Action == "remove" {
		write.Content = current.Content[:old.Start] + current.Content[old.End:]
		return nil
	}
	if old.Revoked {
		return domain.Problem{Code: domain.Conflict, Message: "这条记忆已撤销，不能通过旧文件重新启用"}
	}
	if (in.Action == "resolve") != (old.Issue == "conflict") {
		return domain.Problem{Code: domain.Conflict, Message: "记忆状态已变化，请重新核对内容和范围"}
	}
	if in.Action == "approve" {
		c, err := pendingMemoryApproval(r, current.BotID, in.CandidateID)
		if err != nil {
			return err
		}
		edit.CandidateID = c.CandidateID
		if in.ProjectID == "" && !in.ConfirmGlobal {
			in.ProjectID, in.ChannelID = c.ProjectID, c.ChannelID
		}
	}
	if old.Private && in.Private == nil && in.ChannelID != "" {
		return domain.Problem{Code: domain.Invalid, Message: "保密记忆只能用于私聊"}
	}
	renderMemoryWrite(current, old, in, write)
	if !write.Memory.Entry.Private {
		var content string
		for _, entry := range index.Entries {
			if !entry.Private || entry.ID == old.ID {
				continue
			}
			if content == "" {
				content = memoryComparable(in.Content)
			}
			if memoryComparable(memoryText(current, entry)) == content {
				return domain.Problem{Code: domain.Conflict, Message: "这条记忆已设为保密，请在 Bot 文档中核对范围"}
			}
		}
	}
	if err := domain.ValidateBotDocument(write.Content); err != nil {
		return err
	}
	return checkMemoryScope(r, edit)
}

func renderMemoryWrite(doc domain.BotDocument, old domain.MemoryEntry, in domain.MemoryAction, write *domain.DocumentWrite) {
	eol := "\n"
	if strings.Contains(doc.Content, "\r\n") {
		eol = "\r\n"
	}
	before, after := doc.Content[:old.Start], doc.Content[old.End:]
	if old.ID == "" {
		before, after = doc.Content, ""
		if before != "" && !strings.HasSuffix(before, eol+eol) {
			if !strings.HasSuffix(before, "\n") {
				before += eol
			}
			before += eol
		}
	}
	content := strings.Trim(in.Content, "\r\n")
	if previous := memoryText(doc, old); strings.ReplaceAll(strings.Trim(previous, "\r\n"), "\r\n", "\n") == strings.ReplaceAll(content, "\r\n", "\n") {
		content = previous
	}
	entry := &domain.MemoryEntry{Start: len(before)}
	entry.Source, entry.Private = old.Source, old.Private
	if in.Private != nil {
		entry.Private = *in.Private
	}
	entry.ID, entry.ProjectID, entry.ChannelID, entry.ExpiresAt = old.ID, in.ProjectID, in.ChannelID, in.ExpiresAt
	pieces, _ := parseMemory(content)
	switch {
	case old.Marker != "" && old.Marker == old.ID:
		entry.Marker = old.Marker
		before, after = doc.Content[:old.BodyStart], doc.Content[old.BodyEnd:]
	case entry.Private || old.Marker != "" || in.Action == "resolve" || in.Action == "approve" || in.ProjectID != "" || in.ExpiresAt != nil ||
		len(pieces) != 1 || pieces[0].Start != 0 || pieces[0].End != len(content):
		entry.ID = newID()
		entry.Marker = entry.ID
		content = "<!--aw:m " + string(entry.ID) + "-->" + eol + content + eol + "<!--aw:/m " + string(entry.ID) + "-->"
	case entry.ID == "":
		entry.ID = newID()
	}
	write.Content, write.Memory.Entry = before+content+after, entry
}
