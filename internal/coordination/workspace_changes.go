package coordination

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

var _ domain.WorkspaceChangesBus = (*Events)(nil)

type wsChangeSubscription struct {
	projectID domain.ID
	ready     chan struct{}
}

type fileSignature struct {
	action    domain.LiveChangeAction
	oldPath   string
	additions int
	deletions int
	binary    bool
	partial   bool
	preview   string
}

type liveFileEntry struct {
	file            domain.WorkspaceFileChange
	baseline        bool
	baselineSig     fileSignature
	touchedThisTurn bool
	lastAdd         int
	lastDel         int
	lastSig         fileSignature
}

type workspaceFileID struct {
	tree, repository domain.ID
	path             string
}

func workspaceID(file domain.WorkspaceFileChange) workspaceFileID {
	return workspaceFileID{file.TreeID, file.RepositoryID, file.Path}
}

type projectLiveChanges struct {
	projectID  domain.ID
	isGit      bool
	branch     string
	live       bool
	turnID     domain.ID
	memberID   domain.ID
	memberName string
	sequence   uint64
	partial    bool
	order      []workspaceFileID
	entries    map[workspaceFileID]*liveFileEntry
}

func (s *projectLiveChanges) fileRun(file domain.WorkspaceFileChange, previous *liveFileEntry) domain.ID {
	if file.RunID != "" || s.isGit && file.TreeID == "" && file.RepositoryID == "" {
		return file.RunID
	}
	if previous != nil && !previous.touchedThisTurn {
		return previous.file.RunID
	}
	return s.turnID
}

func settledChangeAction(action domain.LiveChangeAction) domain.LiveChangeAction {
	switch action {
	case domain.LiveChangeCreating, domain.LiveChangeCreated:
		return domain.LiveChangeCreated
	case domain.LiveChangeDeleting, domain.LiveChangeDeleted:
		return domain.LiveChangeDeleted
	case domain.LiveChangeReverted:
		return domain.LiveChangeReverted
	default:
		return domain.LiveChangeEdited
	}
}

func activeChangeAction(action domain.LiveChangeAction) domain.LiveChangeAction {
	switch settledChangeAction(action) {
	case domain.LiveChangeCreated:
		return domain.LiveChangeCreating
	case domain.LiveChangeDeleted:
		return domain.LiveChangeDeleting
	default:
		return domain.LiveChangeEditing
	}
}

func clonePreview(p *domain.DiffPreview) *domain.DiffPreview {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Lines = slices.Clone(p.Lines)
	return &cp
}

func cloneFileChange(f domain.WorkspaceFileChange) domain.WorkspaceFileChange {
	f.Preview = clonePreview(f.Preview)
	return f
}

func fileSignatureOf(f domain.WorkspaceFileChange) fileSignature {
	var preview string
	if f.Preview != nil {
		raw, _ := json.Marshal(f.Preview)
		preview = string(raw)
	}
	return fileSignature{
		action:    settledChangeAction(f.Action),
		oldPath:   f.OldPath,
		additions: f.Additions,
		deletions: f.Deletions,
		binary:    f.Binary,
		partial:   f.Partial,
		preview:   preview,
	}
}

func workspaceFileEqual(a, b domain.WorkspaceFileChange) bool {
	if a.Source != b.Source || a.Key != b.Key || a.Path != b.Path || a.OldPath != b.OldPath || a.Action != b.Action ||
		a.Additions != b.Additions || a.Deletions != b.Deletions || a.Binary != b.Binary ||
		a.Partial != b.Partial || a.RunID != b.RunID || a.TreeID != b.TreeID ||
		a.RepositoryID != b.RepositoryID || a.RepositoryName != b.RepositoryName {
		return false
	}
	if (a.Preview == nil) != (b.Preview == nil) {
		return false
	}
	if a.Preview == nil {
		return true
	}
	if a.Preview.StartLine != b.Preview.StartLine || a.Preview.Truncated != b.Preview.Truncated ||
		len(a.Preview.Lines) != len(b.Preview.Lines) {
		return false
	}
	return slices.Equal(a.Preview.Lines, b.Preview.Lines)
}

func matchesHintPath(relPath, hint string) bool {
	rel := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPath)), "./")
	hint = strings.TrimSpace(hint)
	if rel == "" || hint == "" {
		return false
	}
	check := func(candidate string) bool {
		c := strings.Trim(candidate, "\"'`(),;:")
		c = strings.TrimPrefix(filepath.ToSlash(c), "./")
		return c == rel || strings.HasSuffix(c, "/"+rel)
	}
	if check(hint) {
		return true
	}
	for token := range strings.FieldsSeq(hint) {
		if check(token) {
			return true
		}
	}
	return false
}

func (b *Events) StartWorkspaceChanges(projectID, turnID, memberID domain.ID, memberName string, isGit bool, branch string, baseline []domain.WorkspaceFileChange) {
	if projectID == "" || turnID == "" {
		return
	}
	b.wsChangesMu.Lock()
	defer b.wsChangesMu.Unlock()
	var seq uint64
	var priorOrder []workspaceFileID
	if existing := b.wsChanges[projectID]; existing != nil {
		seq = existing.sequence
		if isGit && existing.isGit && existing.branch == branch {
			priorOrder = existing.order
		}
	}
	next := &projectLiveChanges{
		projectID:  projectID,
		isGit:      isGit,
		branch:     branch,
		live:       true,
		turnID:     turnID,
		memberID:   memberID,
		memberName: memberName,
		sequence:   seq + 1,
		entries:    make(map[workspaceFileID]*liveFileEntry),
	}
	if isGit && len(baseline) > 0 {
		byID := make(map[workspaceFileID]domain.WorkspaceFileChange, len(baseline))
		for _, item := range baseline {
			if item.Path == "" {
				continue
			}
			byID[workspaceID(item)] = item
		}
		addBaseline := func(item domain.WorkspaceFileChange) {
			id := workspaceID(item)
			if _, exists := next.entries[id]; exists {
				return
			}
			f := cloneFileChange(item)
			f.Action = settledChangeAction(f.Action)
			sig := fileSignatureOf(f)
			next.order = append(next.order, id)
			next.entries[id] = &liveFileEntry{
				file:        f,
				baseline:    true,
				baselineSig: sig,
				lastAdd:     f.Additions,
				lastDel:     f.Deletions,
				lastSig:     sig,
			}
		}
		for _, p := range priorOrder {
			if item, ok := byID[p]; ok {
				addBaseline(item)
			}
		}
		for _, item := range baseline {
			if item.Path != "" {
				addBaseline(item)
			}
		}
	}
	b.wsChanges[projectID] = next
	b.notifyWorkspaceChanges(projectID)
}

func (b *Events) UpdateWorkspaceChanges(projectID, turnID domain.ID, current []domain.WorkspaceFileChange, activeHintPath string, partial bool) {
	if projectID == "" || turnID == "" {
		return
	}
	b.wsChangesMu.Lock()
	defer b.wsChangesMu.Unlock()
	state := b.wsChanges[projectID]
	if state == nil || !state.live || state.turnID != turnID {
		return
	}
	changed := false
	if state.partial != partial {
		state.partial = partial
		changed = true
	}
	currByID := make(map[workspaceFileID]bool, len(current))
	for _, raw := range current {
		if raw.Path == "" {
			continue
		}
		id := workspaceID(raw)
		currByID[id] = true
		f := cloneFileChange(raw)
		settled := settledChangeAction(f.Action)
		newSig := fileSignatureOf(f)
		hinted := matchesHintPath(f.Path, activeHintPath)
		if entry, exists := state.entries[id]; exists {
			prev := entry.file
			tickChanged := newSig != entry.lastSig || entry.file.Action == domain.LiveChangeReverted
			if !entry.baseline || newSig != entry.baselineSig || hinted {
				entry.touchedThisTurn = true
			}
			if hinted || tickChanged {
				f.Action = activeChangeAction(settled)
			} else {
				f.Action = settled
			}
			f.RunID = state.fileRun(f, entry)
			if f.Additions > 0 || f.Deletions > 0 {
				entry.lastAdd, entry.lastDel = f.Additions, f.Deletions
			}
			entry.lastSig = newSig
			entry.file = f
			if !workspaceFileEqual(prev, f) {
				changed = true
			}
		} else {
			f.Action = activeChangeAction(settled)
			f.RunID = state.fileRun(f, nil)
			state.order = append(state.order, id)
			state.entries[id] = &liveFileEntry{
				file:            f,
				touchedThisTurn: true,
				lastAdd:         f.Additions,
				lastDel:         f.Deletions,
				lastSig:         newSig,
			}
			changed = true
		}
	}
	nextOrder := state.order[:0]
	for _, p := range state.order {
		if currByID[p] {
			nextOrder = append(nextOrder, p)
			continue
		}
		entry := state.entries[p]
		if entry == nil {
			continue
		}
		if entry.touchedThisTurn {
			prev := entry.file
			entry.file.Action = domain.LiveChangeReverted
			entry.file.Additions = entry.lastAdd
			entry.file.Deletions = entry.lastDel
			entry.file.Preview = nil
			entry.file.RunID = state.fileRun(entry.file, entry)
			nextOrder = append(nextOrder, p)
			if !workspaceFileEqual(prev, entry.file) {
				changed = true
			}
		} else {
			delete(state.entries, p)
			changed = true
		}
	}
	state.order = nextOrder
	if changed {
		state.sequence++
		b.notifyWorkspaceChanges(projectID)
	}
}

func (b *Events) FinishWorkspaceChanges(projectID, turnID domain.ID, isGit bool, branch string, final []domain.WorkspaceFileChange, partial bool) {
	if projectID == "" {
		return
	}
	b.wsChangesMu.Lock()
	defer b.wsChangesMu.Unlock()
	state := b.wsChanges[projectID]
	if state != nil && state.turnID != "" && turnID != "" && state.turnID != turnID {
		return
	}
	if state == nil {
		state = &projectLiveChanges{
			projectID: projectID,
			entries:   make(map[workspaceFileID]*liveFileEntry),
		}
		b.wsChanges[projectID] = state
	}
	state.isGit = isGit
	state.branch = branch
	state.live = false
	state.partial = partial
	if turnID != "" {
		state.turnID = turnID
	}
	finalByID := make(map[workspaceFileID]bool, len(final))
	for _, raw := range final {
		if raw.Path == "" {
			continue
		}
		id := workspaceID(raw)
		finalByID[id] = true
		f := cloneFileChange(raw)
		f.Action = settledChangeAction(f.Action)
		newSig := fileSignatureOf(f)
		if entry, exists := state.entries[id]; exists {
			f.RunID = state.fileRun(f, entry)
			if f.Additions > 0 || f.Deletions > 0 {
				entry.lastAdd, entry.lastDel = f.Additions, f.Deletions
			}
			entry.lastSig = newSig
			entry.file = f
		} else {
			f.RunID = state.fileRun(f, nil)
			state.order = append(state.order, id)
			state.entries[id] = &liveFileEntry{
				file:            f,
				touchedThisTurn: true,
				lastAdd:         f.Additions,
				lastDel:         f.Deletions,
				lastSig:         newSig,
			}
		}
	}
	nextOrder := state.order[:0]
	for _, p := range state.order {
		if finalByID[p] {
			nextOrder = append(nextOrder, p)
			continue
		}
		entry := state.entries[p]
		if entry == nil {
			continue
		}
		if entry.touchedThisTurn {
			entry.file.Action = domain.LiveChangeReverted
			entry.file.Additions = entry.lastAdd
			entry.file.Deletions = entry.lastDel
			entry.file.Preview = nil
			entry.file.RunID = state.fileRun(entry.file, entry)
			nextOrder = append(nextOrder, p)
		} else {
			delete(state.entries, p)
		}
	}
	state.order = nextOrder
	state.sequence++
	b.notifyWorkspaceChanges(projectID)
}

func (b *Events) ClearWorkspaceChanges(projectID domain.ID) {
	if projectID == "" {
		return
	}
	b.wsChangesMu.Lock()
	defer b.wsChangesMu.Unlock()
	delete(b.wsChanges, projectID)
	b.notifyWorkspaceChanges(projectID)
}

func (b *Events) WorkspaceChangesSnapshot(projectID domain.ID) (domain.WorkspaceChanges, bool) {
	if projectID == "" {
		return domain.WorkspaceChanges{}, false
	}
	b.wsChangesMu.Lock()
	defer b.wsChangesMu.Unlock()
	state := b.wsChanges[projectID]
	if state == nil {
		return domain.WorkspaceChanges{}, false
	}
	files := make([]domain.WorkspaceFileChange, 0, len(state.order))
	for _, p := range state.order {
		if entry := state.entries[p]; entry != nil {
			files = append(files, cloneFileChange(entry.file))
		}
	}
	return domain.WorkspaceChanges{
		ProjectID:  state.projectID,
		IsGit:      state.isGit,
		Branch:     state.branch,
		Live:       state.live,
		TurnID:     state.turnID,
		MemberID:   state.memberID,
		MemberName: state.memberName,
		Sequence:   state.sequence,
		Files:      files,
		Partial:    state.partial,
	}, true
}

func (b *Events) SubscribeWorkspaceChanges(ctx context.Context, projectID domain.ID) (<-chan struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if projectID == "" {
		return nil, domain.Invalid
	}
	b.wsChangesMu.Lock()
	defer b.wsChangesMu.Unlock()
	if len(b.wsChangeSubs) >= maxSubscribers {
		return nil, domain.Unavailable
	}
	sub := &wsChangeSubscription{projectID: projectID, ready: make(chan struct{}, 1)}
	b.wsChangeSubs[sub] = struct{}{}
	go func() {
		<-ctx.Done()
		b.wsChangesMu.Lock()
		defer b.wsChangesMu.Unlock()
		delete(b.wsChangeSubs, sub)
		close(sub.ready)
	}()
	return sub.ready, nil
}

func (b *Events) notifyWorkspaceChanges(projectID domain.ID) {
	for sub := range b.wsChangeSubs {
		if sub.projectID == projectID {
			select {
			case sub.ready <- struct{}{}:
			default:
			}
		}
	}
}
