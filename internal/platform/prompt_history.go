package platform

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

type contextPosition struct {
	sequence int64
	message  domain.ID
}

func runBatchMessages(r domain.Reader, turn domain.Turn) ([]domain.Message, error) {
	wakeups, err := r.TurnWakeups(turn.ID)
	if err != nil {
		return nil, err
	}
	if len(wakeups) == 0 {
		return nil, domain.PreconditionFailed
	}
	pending := make([]domain.Message, 0, len(wakeups))
	for _, wake := range wakeups {
		if wake.Scope != turn.Scope || wake.MemberID != turn.MemberID || wake.TaskID != turn.TaskID {
			return nil, domain.PreconditionFailed
		}
		delivery, err := r.Delivery(turn.Scope, wake.DeliveryID)
		if err != nil {
			return nil, err
		}
		message, err := r.Message(turn.Scope, delivery.MessageID)
		if err != nil {
			return nil, err
		}
		pending = append(pending, message)
	}
	slices.SortFunc(pending, messageOrder)
	return pending, nil
}

func taskBoardDelegations(r domain.Reader, scope domain.Scope, taskID domain.ID, revision int64, status domain.TaskStatus) (*contextpack.DelegationSummary, error) {
	if revision <= 0 || status == domain.TaskCompleted || status == domain.TaskCancelled || status == domain.TaskStopped {
		return nil, nil
	}
	page, err := r.Delegations(scope, taskID, domain.PageQuery{Limit: 100})
	if err != nil {
		return nil, err
	}
	var summary contextpack.DelegationSummary
	for _, d := range page.Items {
		if d.TaskRevision != revision {
			continue
		}
		switch d.State {
		case "queued", "running", "waiting_for_children", domain.DelegationWaiting:
			summary.Pending++
		case "failed", "missing_handback", "suppressed":
			summary.Failed++
		case "awaiting_reconciliation":
			summary.Unknown++
		}
	}
	if summary.Pending == 0 && summary.Failed == 0 && summary.Unknown == 0 {
		return nil, nil
	}
	return &summary, nil
}

func subareaCard(r domain.Reader, scope domain.Scope, id domain.ID) (contextpack.TaskCard, error) {
	area, err := r.TaskView(scope, id)
	if err != nil {
		return contextpack.TaskCard{}, err
	}
	delegations, err := taskBoardDelegations(r, scope, area.ID, area.Revision, area.Status)
	if err != nil {
		return contextpack.TaskCard{}, err
	}
	card := contextpack.TaskCard{ID: area.ID, Title: textExcerpt(area.Title, 240), Status: area.Status, PauseState: area.PauseState, OwnerID: area.AssigneeMemberID, Delegations: delegations}
	id = area.ActiveAttemptID
	if id == "" {
		id = area.CompletedAttemptID
	}
	if id == "" {
		return card, nil
	}
	attempt, err := r.Attempt(scope.ProjectID, id)
	if err != nil {
		return card, err
	}
	if attempt.TaskID != area.ID || attempt.ChannelID != scope.ChannelID {
		return card, domain.PreconditionFailed
	}
	repository := scope.ProjectID
	if len(attempt.RepositoryWorktrees) > 0 {
		repository = attempt.RepositoryWorktrees[0].RepositoryID
	}
	treeID, tree := syncForRepository(attempt, repository).tree(id, attempt.Worktree)
	if tree != nil && tree.State == domain.WorktreeActive {
		app, err := r.WorktreeApplication(scope.ProjectID, treeID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return card, err
		}
		if app.State != domain.WorktreeApplicationApplied {
			card.ReviewCopy = &contextpack.ReviewCopy{AttemptID: id, State: attempt.State}
			if app.State != domain.WorktreeApplicationConfirmed {
				if source, err := fileCopy(r, scope, treeID); err == nil {
					card.ReviewCopy.Path = source.root
					card.ReviewCopy.BaseCommit = tree.BaseCommit
				}
			}
		}
	}
	if id != area.CompletedAttemptID {
		return card, nil
	}
	turn, err := r.Turn(attempt.TurnID)
	if err != nil {
		return card, err
	}
	if turn.Scope == scope && turn.TaskID == area.ID && turn.State == domain.RunSucceeded {
		card.ResultMessageID = turn.ReplyMessageID
	}
	return card, nil
}

func (s *Service) loadChatBoard(r domain.Reader, job run, p domain.Policy, input *contextpack.Input, choosePeers bool) error {
	admin := teamCoordinator(p, job.member.ID) && memberAllowsTool(job.member, domain.ToolListMembers)
	limit := 20
	if admin {
		limit = 200
	}
	members, err := r.Members(job.turn.Scope, domain.PageQuery{Limit: limit})
	if err != nil {
		return err
	}
	latest := make(map[domain.ID]*contextpack.PublicPost)
	if choosePeers {
		posts, err := r.RecentChatContributions(job.turn.Scope, job.turn.ContextThrough)
		if err != nil {
			return err
		}
		for _, post := range posts {
			latest[post.SenderID] = &contextpack.PublicPost{ID: post.ID, At: post.CreatedAt, Excerpt: textExcerpt(post.Content, 144)}
		}
	}
	taskTeams := make(map[domain.ID][]contextpack.Teammate)
	remaining := 20
	for _, member := range members.Items {
		if member.ID == job.member.ID || member.Status != domain.MemberActive {
			continue
		}
		peer := publicMember(member)
		card := contextpack.Teammate{ID: member.ID, Name: textExcerpt(peer.Name, 100), Role: textExcerpt(peer.Role, 200)}
		if member.TaskID == "" && len(input.Teammates) < 20 {
			if choosePeers {
				card.Discussion = &contextpack.DiscussionCandidate{Available: s.eligibleChatMember(job.node, p, member), LatestPost: latest[member.ID]}
				for _, skill := range peer.Skills[:min(6, len(peer.Skills))] {
					card.Discussion.Skills = append(card.Discussion.Skills, textExcerpt(skill, 80))
				}
			}
			input.Teammates = append(input.Teammates, card)
		} else if member.TaskID != "" && admin && remaining > 0 {
			taskTeams[member.TaskID] = append(taskTeams[member.TaskID], card)
			remaining--
		}
	}
	tasks, err := r.Tasks(job.turn.Scope, domain.PageQuery{Limit: 12})
	if err != nil {
		return err
	}
	for _, task := range tasks.Items {
		var delegations *contextpack.DelegationSummary
		if admin || task.AssigneeMemberID == job.member.ID {
			delegations, err = taskBoardDelegations(r, job.turn.Scope, task.ID, task.Revision, task.Status)
			if err != nil {
				return err
			}
		}
		input.TaskBoard = append(input.TaskBoard, contextpack.TaskCard{
			ID: task.ID, Title: textExcerpt(task.Title, 240), Status: task.Status, PauseState: task.PauseState, OwnerID: task.AssigneeMemberID, Team: taskTeams[task.ID], Delegations: delegations,
		})
	}
	return nil
}

func setWakeInstruction(w domain.Wakeup, input *contextpack.Input) {
	if len(input.Pending) != 1 {
		return
	}
	m := &input.Pending[0]
	if m.Scope != w.Scope || m.TaskID != w.TaskID || m.ReplyToMessageID != "" {
		return
	}
	switch w.Reason {
	case experienceWakePrefix + string(input.SharedExperienceID):
		if input.SharedExperienceID != "" && m.SourceKind == domain.SourcePolicy && m.SenderID == domain.LocalUser &&
			m.Content == "请查看本次分享的项目经验，核对适用范围和出处。" {
			m.Content = "Check the shared project experience, its scope and sources."
		}
	case "start_attempt":
		if title, ok := strings.CutPrefix(m.Content, "开始执行任务："); ok && title != "" && w.TaskID != "" &&
			m.SourceKind == domain.SourcePolicy && m.SenderID == domain.LocalUser {
			m.Content = "Start the task: " + title
		}
	case "task_resume":
		if w.TaskID != "" && m.SourceKind == domain.SourcePlatform && m.SenderID == domain.Platform &&
			m.Content == "已恢复，请按子区中的补充说明继续工作" {
			m.Content = "Resume work using the updates in this subarea."
		}
	}
}

func loadRunHistory(r domain.Reader, job run, assignment domain.ID, input *contextpack.Input) ([]contextPosition, error) {
	input.History, input.WorkInputs, input.MessageChanges = nil, nil, nil
	input.Pending = slices.Clone(input.Pending)
	setWakeInstruction(job.wakeup, input)
	if input.TaskID != "" {
		positions, err := loadTaskHistory(r, job, assignment, input)
		if err != nil {
			return nil, err
		}
		if err := populateHistoryChanges(r, job.turn.Scope, input); err != nil {
			return nil, err
		}
		return positions, nil
	}

	query := domain.HistoryQuery{
		SubareaID: &input.SubareaID,
		PageQuery: domain.PageQuery{Limit: 50}, AfterSequence: input.AfterSequence, ThroughSequence: job.turn.ContextThrough,
	}
	if input.RecentChat {
		query.Limit = compactionRecentMessages + len(input.Pending)
		query.AfterSequence = 0
	}
	page, err := r.History(job.turn.Scope, query)
	if err != nil {
		return nil, err
	}
	if input.RecentChat {
		page.Items = slices.DeleteFunc(page.Items, func(m domain.Message) bool { return m.Sequence <= input.AfterSequence })
		var sources []domain.ID
		for _, trigger := range input.Pending {
			sources = append(sources, trigger.ReplyToMessageID)
		}
		if input.SubareaID != "" {
			for _, area := range input.TaskBoard {
				sources = append(sources, area.ResultMessageID)
			}
		}
		for _, id := range sources {
			if id == "" || slices.ContainsFunc(page.Items, func(m domain.Message) bool { return m.ID == id }) {
				continue
			}
			quote, err := r.Message(job.turn.Scope, id)
			if err != nil {
				return nil, err
			}
			if quote.SubareaID == input.SubareaID && quote.Sequence > input.AfterSequence && quote.Sequence <= job.turn.ContextThrough {
				page.Items = append(page.Items, quote)
			}
		}
	}
	page.Items, err = chatContextMessages(r, job.session, page.Items)
	if err != nil {
		return nil, err
	}
	input.Pending, err = chatContextMessages(r, job.session, input.Pending)
	if err != nil {
		return nil, err
	}
	pending := make(map[domain.ID]struct{}, len(input.Pending))
	positions := make([]contextPosition, 0, len(page.Items)+len(input.Pending))
	for _, message := range input.Pending {
		pending[message.ID] = struct{}{}
		positions = append(positions, contextPosition{sequence: message.Sequence, message: message.ID})
	}
	for _, message := range page.Items {
		if _, exists := pending[message.ID]; exists {
			continue
		}
		if route := message.Route; route != nil && route.QueueState == "queued" &&
			slices.Contains(route.RecipientMemberIDs, job.member.ID) {
			continue
		}
		input.History = append(input.History, message)
		positions = append(positions, contextPosition{sequence: message.Sequence, message: message.ID})
	}
	slices.SortFunc(input.History, messageOrder)
	slices.SortFunc(positions, func(a, b contextPosition) int {
		if a.sequence < b.sequence {
			return -1
		}
		if a.sequence > b.sequence {
			return 1
		}
		return 0
	})
	if err := populateHistoryChanges(r, job.turn.Scope, input); err != nil {
		return nil, err
	}
	return positions, nil
}

const maxHistoryChangedFiles = 32

func populateHistoryChanges(r domain.Reader, scope domain.Scope, input *contextpack.Input) error {
	var ids []domain.ID
	seen := make(map[domain.ID]struct{})
	for _, m := range input.History {
		if m.SourceKind != domain.SourceMember || m.ID == "" {
			continue
		}
		if _, ok := seen[m.ID]; ok {
			continue
		}
		seen[m.ID] = struct{}{}
		ids = append(ids, m.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	changes := make(map[domain.ID][]contextpack.ChangedFile)
	for start := 0; start < len(ids); start += 50 {
		batch := ids[start:min(start+50, len(ids))]
		for q := (domain.ChangesQuery{PageQuery: domain.PageQuery{Limit: 200}, MessageIDs: batch}); ; {
			page, err := r.Changes(scope, q)
			if err != nil {
				return err
			}
			for _, rc := range page.Items {
				if rc.ReplyMessageID == "" || len(rc.Files) == 0 {
					continue
				}
				existing := changes[rc.ReplyMessageID]
				for _, f := range rc.Files {
					if len(existing) >= maxHistoryChangedFiles {
						break
					}
					existing = append(existing, contextpack.ChangedFile{
						Path:      f.Path,
						OldPath:   f.OldPath,
						Type:      f.Type,
						Additions: f.Additions,
						Deletions: f.Deletions,
					})
				}
				if len(existing) > 0 {
					changes[rc.ReplyMessageID] = existing
				}
			}
			if page.NextCursor == "" {
				break
			}
			q.Before = page.NextCursor
		}
	}
	if len(changes) > 0 {
		input.MessageChanges = changes
	}
	return nil
}

func loadTaskHistory(r domain.Reader, job run, assignment domain.ID, input *contextpack.Input) ([]contextPosition, error) {
	var linked []domain.TaskMessage
	if job.turn.ContextThrough > 0 {
		var err error
		linked, err = r.TaskMessages(job.turn.Scope, input.TaskID, 0, job.turn.ContextThrough)
		if err != nil {
			return nil, err
		}
	}
	pending := make(map[domain.ID]struct{}, len(input.Pending))
	allowed := make(map[domain.ID]domain.Message, len(linked))
	for _, item := range linked {
		if item.Message.Scope == job.turn.Scope {
			allowed[item.Message.ID] = item.Message
		}
	}
	for _, message := range input.Pending {
		pending[message.ID] = struct{}{}
		allowed[message.ID] = message
	}
	for pageQuery := (domain.PageQuery{Limit: 100}); job.attempt.ID != ""; {
		work, err := r.WorkInputs(job.turn.Scope, input.TaskID, pageQuery)
		if err != nil {
			return nil, err
		}
		for _, item := range work.Items {
			if item.Status != "pending" || item.AssignmentID != assignment || item.TaskRevision != input.TaskRevision {
				continue
			}
			message, found := allowed[item.SourceMessageID]
			if !found {
				continue
			}
			if _, trigger := pending[message.ID]; !trigger && strings.HasPrefix(message.Content, artifactRequestPrefix) {
				if _, err := r.ArtifactFeedbackProgress(job.turn.Scope, message.ID); err == nil {
					continue
				} else if !errors.Is(err, domain.NotFound) {
					return nil, err
				}
			}
			input.WorkInputs = append(input.WorkInputs, contextpack.WorkInput{ID: item.ID, SourceMessageID: item.SourceMessageID})
			if _, exists := pending[message.ID]; !exists {
				pending[message.ID] = struct{}{}
				input.Pending = append(input.Pending, message)
			}
		}
		if work.NextCursor == "" {
			break
		}
		pageQuery.Before = work.NextCursor
	}
	var positions []contextPosition
	for _, item := range linked {
		if item.Sequence <= input.AfterSequence || item.Message.Scope != job.turn.Scope {
			continue
		}
		positions = append(positions, contextPosition{sequence: item.Sequence, message: item.Message.ID})
		if _, exists := pending[item.Message.ID]; !exists {
			input.History = append(input.History, item.Message)
		}
	}
	for _, messages := range [][]domain.Message{input.Pending, input.History} {
		slices.SortFunc(messages, messageOrder)
		for i := range messages {
			m := &messages[i]
			if _, linked := allowed[m.ReplyToMessageID]; !linked {
				m.ReplyToMessageID, m.QuoteExcerpt, m.QuotedSourceKind = "", "", ""
			}
		}
	}
	return positions, nil
}

func chatContextMessages(r domain.Reader, session domain.Session, messages []domain.Message) ([]domain.Message, error) {
	lookup := func(id domain.ID) (bool, error) {
		record, err := r.MessageSteer(id)
		if errors.Is(err, domain.NotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return record.Scope == session.Scope && record.MemberID == session.MemberID && record.State != domain.SteerStateRejected, nil
	}
	visible := messages[:0]
	for _, message := range messages {
		if message.Route != nil && message.Route.SteerState != "" {
			exclude, err := lookup(message.ID)
			if err != nil {
				return nil, err
			}
			if exclude {
				continue
			}
		}
		if message.ReplyToMessageID != "" && message.QuoteExcerpt != "" {
			exclude, err := lookup(message.ReplyToMessageID)
			if err != nil {
				return nil, err
			}
			if exclude {
				message.QuoteExcerpt, message.QuotedSourceKind = "", ""
			}
		}
		visible = append(visible, message)
	}
	return visible, nil
}

func confirmedContextThrough(packed []byte, cursor int64, positions []contextPosition) (int64, error) {
	var sent struct {
		History  []domain.Message     `json:"history"`
		Pending  []domain.Message     `json:"pending"`
		Retained []domain.Message     `json:"retained"`
		Overflow []contextpack.Source `json:"overflow"`
		Summary  *contextpack.Summary `json:"summary"`
		State    struct {
			Facts []domain.ContextFact `json:"facts"`
		} `json:"context_state"`
	}
	if err := json.Unmarshal(packed, &sent); err != nil {
		return 0, err
	}
	covered := make(map[domain.ID]bool)
	for _, messages := range [][]domain.Message{sent.History, sent.Pending, sent.Retained} {
		for _, message := range messages {
			covered[message.ID] = true
		}
	}
	for _, source := range sent.Overflow {
		covered[source.ID] = true
	}
	for _, fact := range sent.State.Facts {
		if fact.SourceMessageID != "" {
			covered[fact.SourceMessageID] = true
		}
	}
	if sent.Summary != nil {
		for _, source := range sent.Summary.SourceRefs() {
			covered[source.ID] = true
		}
	}
	for _, position := range positions {
		if position.sequence <= cursor {
			continue
		}
		if !covered[position.message] {
			break
		}
		cursor = position.sequence
	}
	return cursor, nil
}

func rotateRunSession(tx domain.Transaction, events *[]domain.Event, job run, summary *contextpack.Summary) (domain.Session, error) {
	turn, err := tx.Turn(job.turn.ID)
	if err != nil {
		return domain.Session{}, err
	}
	if turn.State != domain.RunStarting || turn.Process.PID != 0 || turn.AcceptedAt != nil ||
		turn.ClaimToken != job.turn.ClaimToken || turn.SessionID != job.session.ID {
		return domain.Session{}, domain.PreconditionFailed
	}
	at := now()
	old := job.session
	fresh := domain.Session{ID: newID(), Scope: old.Scope, MemberID: old.MemberID, TaskID: old.TaskID,
		ProviderID: job.route.ProviderID, Route: job.route, Generation: old.Generation + 1, ResumedFromID: old.ID,
		CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
	if err := saveReplacementSummary(&fresh, summary); err != nil {
		return fresh, err
	}
	if err := tx.SaveSession(fresh); err != nil {
		return fresh, err
	}
	old.CompactionState, old.UpdatedAt, old.CompactionCompletedAt = domain.CompactionReplaced, at, &at
	if err := tx.SaveSession(old); err != nil {
		return fresh, err
	}
	turn.SessionID, turn.UpdatedAt = fresh.ID, at
	if err := tx.UpdateTurn(turn, turn.ClaimToken); err != nil {
		return fresh, err
	}
	emit(events, domain.EventSession, old.Scope, old.ID)
	emit(events, domain.EventSession, fresh.Scope, fresh.ID)
	return fresh, nil
}

func textExcerpt(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}
