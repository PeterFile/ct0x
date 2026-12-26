package platform

import (
	"time"

	"agentworkspace/internal/domain"
)

func readMemoryIndex(r domain.Reader, doc domain.BotDocument) (domain.MemoryIndex, error) {
	index, err := r.MemoryIndex(doc.BotID, doc.Revision)
	if err != nil {
		return index, err
	}
	end := 0
	for _, e := range index.Entries {
		if e.ID == "" || e.SourceRevision == "" || e.Start < end || e.Start > e.BodyStart ||
			e.BodyStart >= e.BodyEnd || e.BodyEnd > e.End || e.End > len(doc.Content) ||
			e.ChannelID != "" && e.ProjectID == "" {
			return domain.MemoryIndex{}, domain.Unavailable
		}
		end = e.End
	}
	return index, nil
}

func memoryForDocument(r domain.Reader, doc domain.BotDocument, at time.Time) (domain.BotMemory, error) {
	if doc.Kind != domain.MemoryDocument || doc.BotID == "" || doc.Revision == "" {
		return domain.BotMemory{}, domain.Invalid
	}
	index, err := readMemoryIndex(r, doc)
	if err != nil {
		return domain.BotMemory{}, err
	}
	return indexedMemory(doc, index, at), nil
}

func indexedMemory(doc domain.BotDocument, index domain.MemoryIndex, at time.Time) domain.BotMemory {
	out := domain.BotMemory{
		BotID: doc.BotID, Revision: doc.Revision, Items: make([]domain.MemoryItem, 0, len(index.Entries)),
		Conflict: doc.Conflict || index.Broken || doc.InvalidBackup != "",
	}
	out.CanUndo = !out.Conflict && index.UndoRevision != ""
	for _, e := range index.Entries {
		item := e.MemoryItem
		item.Content = memoryText(doc, e)
		if out.Conflict || item.Revoked {
			item.Issue = "conflict"
		} else if item.Issue == "" && item.ExpiresAt != nil && !at.Before(*item.ExpiresAt) {
			item.Issue = "expired"
		}
		out.Items = append(out.Items, item)
	}
	return out
}

func matchMemoryEntries(doc, previous domain.BotDocument, prior domain.MemoryIndex, edit *domain.MemoryWrite) domain.MemoryIndex {
	entries, ok := parseMemory(doc.Content)
	if !ok {
		return domain.MemoryIndex{Broken: true}
	}
	index := domain.MemoryIndex{Entries: entries}
	var target *domain.MemoryEntry
	if edit != nil {
		index.UndoRevision, index.UndoID = previous.Revision, edit.PreviousID
		target = edit.Entry
	}
	plain := make(map[string][]domain.MemoryItem)
	managed := make(map[domain.ID]domain.MemoryEntry)
	for _, e := range prior.Entries {
		if edit != nil && e.ID == edit.PreviousID {
			continue
		}
		if e.Marker == "" {
			text := memoryText(previous, e)
			plain[text] = append(plain[text], e.MemoryItem)
		} else {
			managed[e.Marker] = e
		}
	}
	counts := make(map[domain.ID]int)
	for _, e := range entries {
		counts[e.Marker]++
	}
	uncertain := prior.Broken
	for i := range entries {
		e := &entries[i]
		body := memoryText(doc, *e)
		switch {
		case target != nil && e.Start == target.Start:
			e.MemoryItem = target.MemoryItem
		case e.Marker != "":
			old, known := managed[e.Marker]
			if counts[e.Marker] == 1 {
				delete(managed, e.Marker)
			}
			if known {
				e.MemoryItem = old.MemoryItem
				if counts[e.Marker] == 1 && body == memoryText(previous, old) {
					continue
				}
			}
			if counts[e.Marker] != 1 {
				e.ID = ""
			}
			e.Issue = "conflict"
			uncertain = true
		case len(plain[body]) > 0:
			e.MemoryItem, plain[body] = plain[body][0], plain[body][1:]
			continue
		}
		if e.ID == "" {
			e.ID = newID()
		}
		e.Origin, e.SourceRevision, e.UpdatedAt = string(doc.Origin), doc.Revision, doc.UpdatedAt
	}
	if uncertain || len(managed) > 0 || doc.Conflict {
		for i := range entries {
			e := &entries[i]
			if e.SourceRevision == doc.Revision && (target == nil || e.ID != target.ID) {
				e.Issue = "conflict"
			}
		}
	}
	return index
}

func indexBotMemory(tx domain.Transaction, doc domain.BotDocument, edit *domain.MemoryWrite) error {
	if edit != nil && doc.RestoreRevision != "" {
		restored, err := tx.MemoryIndex(doc.BotID, doc.RestoreRevision)
		if err != nil {
			return err
		}
		restored.UndoRevision, restored.UndoID, restored.UndoOrganization = "", "", nil
		return tx.InsertMemoryIndex(doc.BotID, doc.Revision, restored)
	}
	var previous domain.BotDocument
	var prior domain.MemoryIndex
	if doc.ParentRevision != "" {
		var err error
		previous, err = tx.BotDocumentVersion(doc.BotDocumentKey, doc.ParentRevision)
		if err != nil {
			return err
		}
		prior, err = readMemoryIndex(tx, previous)
		if err != nil {
			return err
		}
	}
	if edit != nil && edit.Organization != nil {
		_, index := organizedMemory(previous, prior, edit.Organization)
		return tx.InsertMemoryIndex(doc.BotID, doc.Revision, index)
	}
	index := matchMemoryEntries(doc, previous, prior, edit)
	var target *domain.MemoryEntry
	if edit != nil {
		target = edit.Entry
	}
	var protected []domain.MemoryItem
	if edit != nil && edit.Entry == nil {
		for _, e := range prior.Entries {
			if e.ID == edit.PreviousID {
				if e.Source != nil {
					index.UndoRevision, index.UndoID = "", ""
				}
				body := memoryText(previous, e)
				if err := tx.SaveMemoryGuard(doc.BotID, previous.Revision, hash(body), e); err != nil {
					return err
				}
				e.Content = body
				protected = append(protected, e.MemoryItem)
			}
		}
	}
	checkHistory := false
	for _, e := range index.Entries {
		if e.SourceRevision == doc.Revision && (e.Marker == "" || e.Issue != "") {
			checkHistory = true
		}
		if e.SourceRevision == doc.Revision && (e.Marker != "" || e.Issue != "") {
			e.Content = memoryText(doc, e)
			protected = append(protected, e.MemoryItem)
		}
	}
	if checkHistory {
		guards, err := tx.MemoryGuards(doc.BotID)
		if err != nil {
			return err
		}
		if err := markRevokedMemoryCopies(tx, doc, index.Entries, guards); err != nil {
			return err
		}
		checkMemoryCopies(doc, index.Entries, guards, target, true)
	}
	checkMemoryCopies(doc, index.Entries, protected, target, false)
	if err := tx.InsertMemoryIndex(doc.BotID, doc.Revision, index); err != nil {
		return err
	}
	for _, e := range index.Entries {
		if e.SourceRevision == doc.Revision && (e.Marker != "" || e.Issue != "") {
			if err := tx.SaveMemoryGuard(doc.BotID, doc.Revision, hash(memoryText(doc, e)), e); err != nil {
				return err
			}
		}
	}
	return nil
}

func insertCurrentDocument(tx domain.Transaction, doc domain.BotDocument, edit *domain.MemoryWrite) error {
	if err := tx.InsertDocumentVersion(doc); err != nil || doc.Kind != domain.MemoryDocument {
		return err
	}
	if doc.Conflict {
		edit = nil
	}
	return indexBotMemory(tx, doc, edit)
}
