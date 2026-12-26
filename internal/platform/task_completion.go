package platform

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func requireCompletedTaskAttempt(r domain.Reader, task domain.TaskDetails, a domain.Attempt, turn domain.Turn) error {
	if task.PauseState != "" || task.ProjectID != turn.ProjectID || task.ChannelID != turn.ChannelID || a.ProjectID != turn.ProjectID || a.ChannelID != turn.ChannelID ||
		task.ID != a.TaskID || task.Revision != a.TaskRevision ||
		a.TurnID != turn.ID || turn.TaskID != task.ID || task.AssigneeMemberID != turn.MemberID ||
		a.State != domain.RunSucceeded || turn.State != domain.RunSucceeded || turn.Receipt == nil ||
		turn.Receipt.State != domain.RunSucceeded || turn.Receipt.FinishedAt == nil || turn.AcceptedAt == nil ||
		turn.CancelRequestedAt != nil || a.CancelRequestedAt != nil ||
		task.Mandate == nil || task.Mandate.AssigneeMemberID != turn.MemberID {
		return domain.PreconditionFailed
	}
	switch task.Status {
	case domain.TaskOpen:
		if task.ActiveAttemptID != a.ID || task.Assignment == nil || task.Assignment.Status != domain.AssignmentActive ||
			task.Assignment.ID != a.AssignmentID || task.Assignment.TaskID != task.ID ||
			task.Assignment.MemberID != turn.MemberID || task.Assignment.MandateID != task.Mandate.ID {
			return domain.PreconditionFailed
		}
	case domain.TaskCompleted:
		if task.CompletedAttemptID != a.ID || task.CompletedAt == nil || task.Assignment != nil {
			return domain.PreconditionFailed
		}
	default:
		return domain.PreconditionFailed
	}
	member, err := r.Member(turn.Scope, turn.MemberID)
	if err != nil {
		return err
	}
	retired := task.Status == domain.TaskCompleted && member.Status == domain.MemberLeft &&
		member.TaskID == task.ID && member.JoinKind == domain.CreatedJoin && member.Lifecycle == domain.Temporary
	if member.Status != domain.MemberActive && !retired {
		return domain.PreconditionFailed
	}
	if err := requireActiveScope(r, turn.Scope); err != nil {
		if errors.Is(err, archivedScope) {
			return domain.Problem{Code: domain.PreconditionFailed, Message: archivedScope.Message}
		}
		return err
	}
	if _, err := taskAuthority(r, turn.Scope, task); err != nil {
		return err
	}
	wake, err := r.Wakeup(turn.WakeupID)
	if err != nil {
		return err
	}
	if wake.Scope != turn.Scope || wake.State != domain.WakeupSettled || wake.TaskID != task.ID || wake.AssignmentID != a.AssignmentID ||
		wake.MemberID != turn.MemberID || wake.AttemptID != a.ID || wake.DeliveryID != turn.DeliveryID ||
		(a.ActorID != turn.MemberID && (a.ActorID != domain.LocalUser || wake.Reason != "start_attempt")) {
		return domain.PreconditionFailed
	}
	if len(task.RepositoryIDs) > 0 {
		if turn.Receipt.BoundaryEnforcement != domain.BoundaryEnforced || turn.Receipt.AcceptedAt == nil || turn.Receipt.NativeWorker != nil || turn.Receipt.WorktreeVolumeLease != nil {
			return domain.PreconditionFailed
		}
		if err := requireRepositorySeals(r, task.Task, a); err != nil {
			return err
		}
	}
	if turn.Receipt.NativeWorker != nil {
		worker, err := matchedNativeWorker(r, turn, turn.Receipt)
		if errors.Is(err, domain.PreconditionFailed) {
			return domain.PreconditionFailed
		}
		if err != nil {
			return err
		}
		if a.Worktree != nil && !workerOwnsVerificationSource(worker, a.Worktree.Path) {
			return domain.PreconditionFailed
		}
	} else if _, err := r.NativeWorkerRecord(turn.Scope, turn.ID); err == nil {
		return domain.PreconditionFailed
	} else if !errors.Is(err, domain.NotFound) {
		return err
	}
	pending, err := r.TaskWorkPending(a)
	if err != nil {
		return err
	}
	if pending {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "本次任务仍有待处理的工作或待核对的写入"}
	}
	if task.Status == domain.TaskOpen {
		result, err := r.OwnerOutcome(a)
		if err != nil {
			return err
		}
		if result == domain.TaskPartial {
			return incompleteDelivery
		}
		if result != "" && result != domain.TaskCompleted {
			return domain.PreconditionFailed
		}
	}
	return nil
}

var incompleteDelivery = domain.Problem{Code: domain.PreconditionFailed, Message: "完整需求尚未交付"}

func completeTaskIfReady(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, taskID domain.ID) error {
	if taskID == "" {
		return nil
	}
	task, err := tx.Task(scope, taskID)
	if err != nil || task.Status != domain.TaskOpen || task.ActiveAttemptID == "" {
		return err
	}
	owner, err := tx.Attempt(task.ProjectID, task.ActiveAttemptID)
	if err != nil || owner.State != domain.RunSucceeded || owner.TurnID == "" {
		return err
	}
	turn, err := tx.Turn(owner.TurnID)
	if err != nil {
		return err
	}
	readiness := requireCompletedTaskAttempt(tx, task, owner, turn)
	if err := readiness; err != nil && err != incompleteDelivery {
		if errors.Is(err, domain.PreconditionFailed) || errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) {
			return nil
		}
		return err
	}
	if owner.Worktree != nil && len(task.RepositoryIDs) == 0 {
		seal, err := tx.WorktreeSeal(task.ProjectID, owner.ID)
		if err != nil || seal.Revision == "" {
			return err
		}
	}
	if readiness == incompleteDelivery {
		return resumeIncompleteDelivery(tx, events, task, turn)
	}
	at := now()
	assignment := *task.Assignment
	assignment.Status, assignment.EndedAt = domain.AssignmentCompleted, &at
	if err := tx.SaveAssignment(assignment); err != nil {
		return err
	}
	task.Status, task.CompletedAttemptID, task.CompletedAt = domain.TaskCompleted, owner.ID, &at
	task.ActiveAttemptID = ""
	if err := tx.SaveTask(task.Task); err != nil {
		return err
	}
	summary := "负责人已完成本轮执行，未提供结果摘要。"
	if turn.ReplyMessageID != "" {
		reply, err := tx.Message(scope, turn.ReplyMessageID)
		if err != nil {
			return err
		}
		if reply.SenderID == task.AssigneeMemberID && reply.SourceKind == domain.SourceMember && strings.TrimSpace(reply.Content) != "" {
			summary = ownerAnnouncement(task.Title, reply.Content)
		}
	}
	if _, err := recordAnnouncement(tx, events, scope, task.ID, task.AssigneeMemberID, domain.SourceMember, summary); err != nil {
		return err
	}
	if err := releaseTaskTeam(tx, events, scope, task.ID); err != nil {
		return err
	}
	emit(events, domain.EventTask, scope, task.ID)
	return nil
}

func displayOwnerAnnouncement(m *domain.Message) {
	if m.TaskID == "" || m.SubareaID != "" || m.SourceKind != domain.SourceMember || !strings.HasPrefix(m.Content, "负责人已完成本轮执行（") {
		return
	}
	prefix, body, ok := strings.Cut(m.Content, "）。")
	if !ok {
		return
	}
	const more = "（完整报告见子区）"
	if strings.HasPrefix(body, "…") && strings.HasSuffix(body, more) {
		body = strings.TrimPrefix(body, "…")
		if label, _, linked := strings.Cut(body, "]("); linked && !strings.Contains(label, "[") {
			body = "[" + body
		}
	}
	m.Content = prefix + "）。" + flattenMarkdownLinks(body, false)
}

func ownerAnnouncement(title, reply string) string {
	prefix := "负责人已完成本轮执行（" + textExcerpt(strings.Join(strings.Fields(title), " "), 42) + "）。"
	result := strings.Join(strings.Fields(flattenMarkdownLinks(reply, false)), " ")
	if len(prefix)+len(result) <= 240 {
		return prefix + result
	}
	const more = "（完整报告见子区）"
	budget := 240 - len(prefix) - len(more)
	if budget <= 0 {
		return prefix + more
	}
	tailStart := runeTailStart(result, budget)
	trimmedStart := skipSpaces(result, tailStart)
	if trimmedStart < len(result) && startsAfterSentenceBoundary(result, trimmedStart) {
		if cleanTail := result[skipLeadingNoise(result, trimmedStart):]; cleanTail != "" {
			return prefix + cleanTail + more
		}
	}
	if offset, ok := nextSentenceStart(result[tailStart:]); ok {
		candidate := result[skipLeadingNoise(result, tailStart+offset):]
		if candidate != "" && (len(candidate) >= budget/2 || isCompleteSentence(candidate)) {
			return prefix + candidate + more
		}
	}
	midPrefix := strings.TrimSuffix(prefix, "。") + "：…"
	midBudget := 240 - len(midPrefix) - len(more)
	if midBudget <= 0 {
		return prefix + more
	}
	midStart := runeTailStart(result, midBudget)
	cleanTail := cleanMidSentenceTail(result, midStart, midBudget)
	if cleanTail == "" {
		return prefix + more
	}
	return midPrefix + cleanTail + more
}

func flattenMarkdownLinks(s string, unescape bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+1 < len(s) {
			next := s[i+1]
			if unescape && (next == '[' || next == ']' || next == '\\') {
				b.WriteByte(next)
				i += 2
				continue
			}
			if !unescape && (next == '[' || next == '!' || next == '\\') {
				b.WriteByte(s[i])
				b.WriteByte(next)
				i += 2
				continue
			}
		}
		if s[i] == '!' && i+1 < len(s) && s[i+1] == '[' {
			if rawLabel, end, ok := parseMarkdownLink(s, i+1); ok {
				if cleaned := strings.TrimSpace(flattenMarkdownLinks(rawLabel, true)); cleaned != "" {
					b.WriteString(cleaned)
				}
				i = end
				continue
			}
		}
		if s[i] == '[' {
			if rawLabel, end, ok := parseMarkdownLink(s, i); ok {
				if cleaned := strings.TrimSpace(flattenMarkdownLinks(rawLabel, true)); cleaned != "" {
					b.WriteString(cleaned)
				}
				i = end
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func parseMarkdownLink(s string, start int) (string, int, bool) {
	if start >= len(s) || s[start] != '[' {
		return "", 0, false
	}
	bracketDepth := 1
	closeBracket := -1
	for j := start + 1; j < len(s); {
		c := s[j]
		if c == '\\' && j+1 < len(s) {
			j += 2
			continue
		}
		if c == '\n' && ((j+1 < len(s) && s[j+1] == '\n') || (j+2 < len(s) && s[j+1] == '\r' && s[j+2] == '\n')) {
			return "", 0, false
		}
		if c == '[' {
			bracketDepth++
		} else if c == ']' {
			bracketDepth--
			if bracketDepth == 0 {
				closeBracket = j
				break
			}
		}
		j++
	}
	if closeBracket < 0 {
		return "", 0, false
	}
	openParen := closeBracket + 1
	if openParen >= len(s) || s[openParen] != '(' {
		return "", 0, false
	}
	parenDepth := 1
	inAngle := false
	var quote byte
	for k := openParen + 1; k < len(s); {
		c := s[k]
		if c == '\\' && k+1 < len(s) {
			k += 2
			continue
		}
		if c == '\n' || c == '\r' {
			return "", 0, false
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			k++
			continue
		}
		if inAngle {
			if c == '>' {
				inAngle = false
			}
			k++
			continue
		}
		switch c {
		case '<':
			if strings.TrimSpace(s[openParen+1:k]) == "" {
				inAngle = true
			}
		case '"', '\'':
			if k > openParen+1 && (s[k-1] == ' ' || s[k-1] == '\t') {
				quote = c
			}
		case '(':
			parenDepth++
		case ')':
			parenDepth--
			if parenDepth == 0 {
				return s[start+1 : closeBracket], k + 1, true
			}
		}
		k++
	}
	return "", 0, false
}

func runeTailStart(s string, budget int) int {
	if budget >= len(s) {
		return 0
	}
	start := len(s) - budget
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return start
}

func skipSpaces(s string, idx int) int {
	for idx < len(s) && s[idx] == ' ' {
		idx++
	}
	return idx
}

func skipLeadingNoise(s string, idx int) int {
	for idx < len(s) {
		r, size := utf8.DecodeRuneInString(s[idx:])
		if !isLeadingNoise(r) {
			break
		}
		idx += size
	}
	return idx
}

func skipClosingQuotesAndBrackets(s string, idx int) int {
	for idx < len(s) {
		r, size := utf8.DecodeRuneInString(s[idx:])
		if !isClosingQuoteOrBracket(r) {
			break
		}
		idx += size
	}
	return idx
}

func isLeadingNoise(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '。', '，', '；', '：', '、', '！', '？', '…',
		'.', ',', ';', ':', '!', '?',
		')', ']', '}', '）', '】', '》', '」', '』', '”', '’':
		return true
	default:
		return false
	}
}

func isClosingQuoteOrBracket(r rune) bool {
	switch r {
	case '”', '’', '」', '』', '）', ')', ']', '"', '\'':
		return true
	default:
		return false
	}
}

func startsAfterSentenceBoundary(s string, idx int) bool {
	if idx <= 0 {
		return true
	}
	hadSpace := false
	p := idx
	for p > 0 && s[p-1] == ' ' {
		hadSpace = true
		p--
	}
	for p > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:p])
		if !isClosingQuoteOrBracket(r) {
			break
		}
		p -= size
	}
	if p == 0 {
		return true
	}
	r, size := utf8.DecodeLastRuneInString(s[:p])
	switch r {
	case '。', '！', '？', '；':
		return true
	case '!', '?':
		return hadSpace
	case '.':
		if !hadSpace {
			return false
		}
		prev, _ := utf8.DecodeLastRuneInString(s[:p-size])
		return prev != '.'
	default:
		return false
	}
}

func startsAfterClauseBoundary(s string, idx int) bool {
	if startsAfterSentenceBoundary(s, idx) {
		return true
	}
	hadSpace := false
	p := idx
	for p > 0 && s[p-1] == ' ' {
		hadSpace = true
		p--
	}
	if p == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:p])
	switch r {
	case '，', '、', '：':
		return true
	case ',', ':':
		return hadSpace
	default:
		return false
	}
}

func nextSentenceStart(s string) (int, bool) {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		after := i + size
		switch r {
		case '。', '！', '？', '；':
			after = skipClosingQuotesAndBrackets(s, after)
			after = skipLeadingNoise(s, after)
			if after < len(s) {
				return after, true
			}
		case '.', '!', '?':
			if r == '.' && ((i > 0 && s[i-1] == '.') || (after < len(s) && s[after] == '.')) {
				i = after
				continue
			}
			after = skipClosingQuotesAndBrackets(s, after)
			if after < len(s) && s[after] == ' ' {
				after = skipLeadingNoise(s, after)
				if after < len(s) {
					return after, true
				}
			}
		}
		i += size
	}
	return 0, false
}

func nextClauseStart(s string) (int, bool) {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		after := i + size
		switch r {
		case '，', '、', '：':
			after = skipLeadingNoise(s, after)
			if after < len(s) {
				return after, true
			}
		case ',', ':':
			if after < len(s) && s[after] == ' ' {
				after = skipLeadingNoise(s, after)
				if after < len(s) {
					return after, true
				}
			}
		}
		i += size
	}
	return 0, false
}

func isCompleteSentence(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 12 {
		return false
	}
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if !isClosingQuoteOrBracket(r) {
			break
		}
		s = s[:len(s)-size]
	}
	if len(s) == 0 {
		return false
	}
	r, size := utf8.DecodeLastRuneInString(s)
	switch r {
	case '。', '！', '？', '!', '?':
		return true
	case '.':
		prev, _ := utf8.DecodeLastRuneInString(s[:len(s)-size])
		return prev != '.'
	default:
		return false
	}
}

func cleanMidSentenceTail(s string, start, budget int) string {
	pos := skipLeadingNoise(s, start)
	if pos >= len(s) {
		return ""
	}
	if startsAfterClauseBoundary(s, pos) {
		return s[pos:]
	}
	if offset, ok := nextClauseStart(s[pos:]); ok {
		snapped := skipLeadingNoise(s, pos+offset)
		if snapped < len(s) && len(s[snapped:]) >= budget/2 {
			return s[snapped:]
		}
	}
	if pos > 0 && isASCIIWordByte(s[pos-1]) && isASCIIWordByte(s[pos]) {
		wordEnd := pos
		for wordEnd < len(s) && isASCIIWordByte(s[wordEnd]) {
			wordEnd++
		}
		snapped := skipLeadingNoise(s, wordEnd)
		if snapped < len(s) && len(s[snapped:]) >= budget/2 {
			return s[snapped:]
		}
	}
	return s[pos:]
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
