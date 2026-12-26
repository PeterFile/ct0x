package coordination

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	maxLiveTurns            = 16
	maxClosedLiveTurns      = 32
	maxLiveTools            = 12
	maxToolReceipts         = 512
	maxPhaseReceipts        = 512
	activityTimeFormat      = "2006-01-02T15:04:05.000000000Z"
	maxLiveTextBytes        = 3072
	maxLiveFrameBytes       = 4096
	liveHistorySize         = 64
	maxThinkingSummaryRunes = 120
	maxThinkingRawBytes     = 2048
	maxToolDetailRunes      = 200
	maxToolErrorRunes       = 300
)

var _ domain.LiveActivityBus = (*Events)(nil)

type liveSubscription struct {
	scope domain.Scope
	ready chan struct{}
}

type liveRevision struct {
	sequence uint64
	textEnd  int
}

type liveTurn struct {
	delegated         bool
	subareaID         domain.ID
	scope             domain.Scope
	memberID          domain.ID
	attemptID         domain.ID
	state             domain.RunState
	phase             domain.LivePhase
	phases            []domain.ObservedPhase
	phasesCropped     bool
	thinkingRaw       string
	thinkingDone      bool
	sequence          uint64
	textReset         uint64
	revisions         [liveHistorySize]liveRevision
	text              string
	replySent         bool
	firstText         string
	firstTextSequence uint64
	cropped           bool
	steerable         bool
	tools             []domain.LiveToolActivity
	toolIndex         map[string]int
	toolsCropped      bool
	textSequence      uint64
}

type closedLiveTurn struct {
	frame             domain.LiveActivityFrame
	order             uint64
	firstTextSequence uint64
}

func (b *Events) PublishLiveActivity(scope domain.Scope, turnID, memberID domain.ID, update domain.ProviderActivity) {
	if scope.ProjectID == "" || scope.ChannelID == "" || turnID == "" || memberID == "" {
		return
	}
	b.liveMu.Lock()
	defer b.liveMu.Unlock()
	if _, closed := b.closedLiveTurns[turnID]; closed {
		return
	}
	run := b.liveTurns[turnID]
	if run == nil {
		if len(b.liveTurns) >= maxLiveTurns {
			return
		}
		run = &liveTurn{delegated: update.Delegated, scope: scope, subareaID: update.SubareaID, memberID: memberID}
	}
	if run.scope != scope || run.memberID != memberID || !run.apply(update) {
		return
	}
	b.liveTurns[turnID] = run
	b.notifyActivity(scope)
}

func (b *Events) MarkLiveReplySent(turnID domain.ID) {
	b.liveMu.Lock()
	defer b.liveMu.Unlock()
	if run := b.liveTurns[turnID]; run != nil {
		run.replySent = true
		run.firstText, run.firstTextSequence = "", 0
		if run.apply(domain.ProviderActivity{ReplaceText: true}) {
			b.notifyActivity(run.scope)
		}
	}
}

func (r *liveTurn) apply(update domain.ProviderActivity) bool {
	if r.replySent {
		update.Text, update.ReplaceText, update.Steerable = "", true, false
	}
	changed := false
	if update.AttemptID != "" && update.AttemptID != r.attemptID {
		if r.attemptID != "" {
			return false
		}
		r.attemptID = update.AttemptID
		changed = true
	}
	if update.Phase == domain.LiveThinking {
		update.Text, update.ReplaceText = "", false
	}
	var at string
	if update.Tool != nil || update.Phase != "" && update.Phase != r.phase {
		at = time.Now().UTC().Format(activityTimeFormat)
	}
	if update.Tool != nil {
		if r.updateTool(*update.Tool, at) {
			changed = true
		} else {
			update.Phase = ""
		}
	}
	if update.Text != "" || update.ReplaceText {
		text, cropped := liveTextTail(update.Text, maxLiveTextBytes)
		if !utf8.ValidString(text) {
			text, _ = liveTextTail(strings.ToValidUTF8(text, "�"), maxLiveTextBytes)
			cropped = true
		}
		if update.ReplaceText {
			if text != r.text || cropped != r.cropped {
				r.text, r.cropped, r.textReset = strings.Clone(text), cropped, r.sequence+1
				r.textSequence = r.textReset
				changed = true
			}
		} else if text != "" {
			if r.text == "" {
				r.textSequence = r.sequence + 1
			}
			text, trimmed := liveTextTail(r.text+text, maxLiveTextBytes)
			if cropped || trimmed {
				text = strings.Clone(text)
			}
			r.text, r.cropped = text, r.cropped || cropped || trimmed
			changed = true
		}
	}
	switch update.Phase {
	case domain.LiveThinking, domain.LiveResponding, domain.LiveWorking, domain.LiveAwaitingReceipt, domain.LiveCheckingReceipt:
		if r.phase != update.Phase {
			changed = true
			r.changePhase(update.Phase, at)
		}
		if update.Phase == domain.LiveThinking && update.PhaseSummary != "" {
			r.appendThinkingSummary(update.PhaseSummary)
		}
	}
	switch update.State {
	case domain.RunStarting, domain.RunRunning, domain.RunCancelRequested:
		if r.state == "" || r.state == domain.RunStarting || update.State == domain.RunCancelRequested {
			changed = changed || r.state != update.State
			r.state = update.State
		}
	}
	steerable := update.Steerable && r.state == domain.RunRunning
	if r.steerable != steerable {
		r.steerable = steerable
		changed = true
	}
	if changed {
		r.sequence++
		if r.firstTextSequence == 0 && update.Text != "" && r.phase == domain.LiveResponding {
			first, _ := utf8.DecodeRuneInString(update.Text)
			r.firstText, r.firstTextSequence = string(first), r.sequence
		}
		r.revisions[r.sequence%liveHistorySize] = liveRevision{r.sequence, len(r.text)}
	}
	return changed
}

func (r *liveTurn) changePhase(phase domain.LivePhase, at string) {
	r.phase = phase
	r.thinkingRaw = ""
	r.thinkingDone = false
	if r.phasesCropped {
		return
	}
	if n := len(r.phases); n > 0 {
		r.phases[n-1].FinishedAt = at
	}
	if len(r.phases) == maxPhaseReceipts {
		r.phasesCropped = true
		return
	}
	r.phases = append(r.phases, domain.ObservedPhase{Phase: phase, Sequence: r.sequence + 1, StartedAt: at})
}

func (r *liveTurn) appendThinkingSummary(chunk string) {
	if chunk == "" || r.thinkingDone || r.phasesCropped || len(r.phases) == 0 {
		return
	}
	last := &r.phases[len(r.phases)-1]
	if last.Phase != domain.LiveThinking {
		return
	}
	if !utf8.ValidString(chunk) {
		chunk = strings.ToValidUTF8(chunk, "")
	}
	if r.thinkingRaw == "" {
		chunk = strings.TrimLeft(chunk, " \t\r\n")
		if chunk == "" {
			return
		}
	}
	if len(r.thinkingRaw)+len(chunk) > maxThinkingRawBytes {
		remaining := maxThinkingRawBytes - len(r.thinkingRaw)
		if remaining > 0 {
			chunk = truncateUTF8Bytes(chunk, remaining)
		} else {
			chunk = ""
		}
	}
	r.thinkingRaw += chunk
	summary, remainder, done := extractThinkingSummary(r.thinkingRaw, maxThinkingSummaryRunes)
	if summary != "" {
		last.Summary = strings.Clone(summary)
	}
	if done || len(r.thinkingRaw) >= maxThinkingRawBytes {
		r.thinkingDone = true
		r.thinkingRaw = ""
		return
	}
	r.thinkingRaw = remainder
}

func (r *liveTurn) updateTool(update domain.ProviderToolActivity, at string) bool {
	if update.Key == "" || len(update.Key) > 256 {
		return false
	}
	switch update.State {
	case domain.LiveToolPending, domain.LiveToolRunning, domain.LiveToolSucceeded, domain.LiveToolFailed:
	default:
		return false
	}
	kind := update.Kind
	switch kind {
	case domain.LiveRead, domain.LiveWrite, domain.LiveEdit, domain.LiveCommand, domain.LiveConnector, domain.LiveTool:
	default:
		kind = ""
	}
	details := domain.LiveToolDetails{
		Name:    liveLabel(update.Name, 40),
		Summary: liveLabel(update.Summary, 96),
		Detail:  liveDetail(update.Detail, maxToolDetailRunes),
		Error:   liveErrorText(update.Error, maxToolErrorRunes),
	}
	if i, found := r.toolIndex[update.Key]; found {
		row := &r.tools[i]
		if row.State == domain.LiveToolSucceeded || row.State == domain.LiveToolFailed ||
			row.State == domain.LiveToolRunning && update.State == domain.LiveToolPending {
			return false
		}
		before := *row
		recordToolState(row, update.State, at)
		if kind != "" && (row.Kind == domain.LiveTool || row.Kind == domain.LiveCommand && kind == domain.LiveRead) {
			row.Kind = kind
		}
		if details.Name != "" && kind == row.Kind {
			row.Name = details.Name
		}
		if details.Summary != "" && kind == row.Kind {
			row.Summary = details.Summary
		}
		if details.Detail != "" && (kind == "" || kind == row.Kind) {
			if row.Detail == "" || !strings.HasPrefix(row.Detail, details.Detail+" · ") {
				row.Detail = details.Detail
			}
		}
		if details.Error != "" && row.State == domain.LiveToolFailed {
			row.Error = details.Error
		}
		if row.Operation == "" && update.Operation != "" {
			row.Source, row.Operation = domain.LivePlatform, update.Operation
		}
		return *row != before
	}
	if len(r.tools) >= maxToolReceipts {
		r.toolsCropped = true
		return false
	}
	if kind == "" {
		kind = domain.LiveTool
	}
	if update.State != domain.LiveToolFailed {
		details.Error = ""
	}
	source := domain.LiveNative
	if update.Operation != "" {
		source = domain.LivePlatform
	}
	if r.toolIndex == nil {
		r.toolIndex = make(map[string]int)
	}
	r.toolIndex[strings.Clone(update.Key)] = len(r.tools)
	row := domain.LiveToolActivity{
		Source: source, Operation: update.Operation, Sequence: r.sequence + 1,
		Index: len(r.tools) + 1, Kind: kind, LiveToolDetails: details,
	}
	recordToolState(&row, update.State, at)
	r.tools = append(r.tools, row)
	return true
}

func recordToolState(row *domain.LiveToolActivity, state domain.LiveToolState, at string) {
	if row.State == state {
		return
	}
	row.State = state
	switch state {
	case domain.LiveToolPending:
		row.PendingAt = at
	case domain.LiveToolRunning:
		row.StartedAt = at
	case domain.LiveToolSucceeded, domain.LiveToolFailed:
		row.FinishedAt = at
	}
}

type ObservedActivity struct {
	Tools         []domain.LiveToolActivity
	ToolsCropped  bool
	Phases        []domain.ObservedPhase
	PhasesCropped bool
}

func (b *Events) LiveActivity(scope domain.Scope, turn, member, attempt domain.ID) ObservedActivity {
	b.liveMu.Lock()
	defer b.liveMu.Unlock()
	r := b.liveTurns[turn]
	if r == nil || r.scope != scope || r.memberID != member || r.attemptID != attempt {
		return ObservedActivity{}
	}
	return ObservedActivity{
		Tools: slices.Clone(r.tools), ToolsCropped: r.toolsCropped,
		Phases: slices.Clone(r.phases), PhasesCropped: r.phasesCropped,
	}
}

func (b *Events) ActivityReceipt(scope domain.Scope, turn, member, attempt domain.ID, finishedAt *time.Time) ObservedActivity {
	observed := b.LiveActivity(scope, turn, member, attempt)
	for i, tool := range observed.Tools {
		observed.Tools[i].Uncertain = tool.State == domain.LiveToolPending || tool.State == domain.LiveToolRunning
	}
	if n := len(observed.Phases); n > 0 && !observed.PhasesCropped && finishedAt != nil {
		last := &observed.Phases[n-1]
		if at := finishedAt.UTC().Format(activityTimeFormat); at >= last.StartedAt {
			last.FinishedAt = at
		}
	}
	return observed
}

func (r *liveTurn) snapshotTools(closed bool) []domain.LiveToolActivity {
	var rows []domain.LiveToolActivity
	for i := len(r.tools) - 1; i >= 0 && len(rows) < maxLiveTools; i-- {
		tool := r.tools[i]
		if tool.State != domain.LiveToolSucceeded {
			tool.Uncertain = closed && tool.State != domain.LiveToolFailed
			tool.Detail, tool.Error = "", ""
			rows = append(rows, tool)
		}
	}
	if !closed {
		for i := len(r.tools) - 1; i >= 0 && len(rows) < maxLiveTools; i-- {
			if r.tools[i].State == domain.LiveToolSucceeded {
				tool := r.tools[i]
				tool.Detail, tool.Error = "", ""
				rows = append(rows, tool)
			}
		}
	}
	slices.SortFunc(rows, func(a, b domain.LiveToolActivity) int { return a.Index - b.Index })
	return rows
}

func liveLabel(label string, maxBytes int) string {
	if label == "" || len(label) > maxBytes || strings.ContainsFunc(label, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune(" -._/()", r)
	}) {
		return ""
	}
	return strings.Clone(label)
}

func liveDetail(text string, maxRunes int) string {
	if text == "" {
		return ""
	}
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "")
	}
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		switch r {
		case '\r', '\n', '\t':
			b.WriteByte(' ')
		default:
			if unicode.IsControl(r) {
				continue
			}
			b.WriteRune(r)
		}
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	if cleaned == "" {
		return ""
	}
	capped, _ := truncateRunes(cleaned, maxRunes)
	return strings.Clone(strings.TrimSpace(capped))
}

func liveErrorText(text string, maxRunes int) string {
	if text == "" {
		return ""
	}
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "")
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		switch {
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return ""
	}
	capped, _ := truncateRunes(cleaned, maxRunes)
	return strings.Clone(strings.TrimSpace(capped))
}

func extractThinkingSummary(raw string, maxRunes int) (string, string, bool) {
	rest := raw
	for len(rest) > 0 {
		idx := strings.IndexAny(rest, "\r\n")
		if idx < 0 {
			cleaned := cleanThinkingLine(rest)
			if cleaned == "" {
				return "", rest, false
			}
			capped, truncated := truncateRunes(cleaned, maxRunes)
			capped = strings.TrimSpace(capped)
			return capped, rest, truncated || utf8.RuneCountInString(cleaned) >= maxRunes
		}
		line := rest[:idx]
		next := idx + 1
		if rest[idx] == '\r' && next < len(rest) && rest[next] == '\n' {
			next++
		}
		cleaned := cleanThinkingLine(line)
		if cleaned != "" {
			capped, _ := truncateRunes(cleaned, maxRunes)
			return strings.TrimSpace(capped), "", true
		}
		rest = rest[next:]
	}
	return "", "", false
}

func cleanThinkingLine(line string) string {
	var b strings.Builder
	b.Grow(len(line))
	for _, r := range line {
		if r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	s := strings.TrimSpace(b.String())
	for s != "" {
		before := s
		s = strings.TrimLeft(s, "#>")
		s = strings.TrimSpace(s)
		if rest, ok := strings.CutPrefix(s, "- "); ok {
			s = strings.TrimSpace(rest)
		} else if rest, ok := strings.CutPrefix(s, "* "); ok {
			s = strings.TrimSpace(rest)
		}
		if s == before {
			break
		}
	}
	s = strings.ReplaceAll(s, "**", "")
	s = strings.Join(strings.Fields(s), " ")
	if s == "-" || s == "*" {
		return ""
	}
	return s
}

func truncateRunes(s string, maxRunes int) (string, bool) {
	if maxRunes <= 0 {
		return "", s != ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i], true
		}
		count++
	}
	return s, false
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func (b *Events) FinishLiveActivity(turnID domain.ID, state domain.RunState, reason string) {
	reason = liveReason(reason)
	b.liveMu.Lock()
	defer b.liveMu.Unlock()
	run := b.liveTurns[turnID]
	if run == nil {
		closed, found := b.closedLiveTurns[turnID]
		if !found || closed.frame.State != domain.RunUnknown ||
			(state != domain.RunFailedReconciled && state != domain.RunAbortedAfterCrash) {
			return
		}
		closed.frame.Sequence++
		closed.frame.State, closed.frame.Reason = state, reason
		b.closedLiveTurns[turnID] = closed
		b.notifyActivity(closed.frame.Scope)
		return
	}
	delete(b.liveTurns, turnID)
	if len(b.closedLiveTurns) == maxClosedLiveTurns {
		var oldest, oldestTransient domain.ID
		for id, ended := range b.closedLiveTurns {
			if oldest == "" || ended.order < b.closedLiveTurns[oldest].order {
				oldest = id
			}
			if !retainedActivityState(ended.frame.State) && len(ended.frame.Tools) == 0 && (oldestTransient == "" || ended.order < b.closedLiveTurns[oldestTransient].order) {
				oldestTransient = id
			}
		}
		if oldestTransient != "" {
			oldest = oldestTransient
		}
		dropped := b.closedLiveTurns[oldest].frame.Scope
		delete(b.closedLiveTurns, oldest)
		b.notifyActivity(dropped)
	}
	b.liveOrder++
	b.closedLiveTurns[turnID] = closedLiveTurn{order: b.liveOrder, firstTextSequence: run.firstTextSequence, frame: domain.LiveActivityFrame{
		Delegated: run.delegated, Scope: run.scope, SubareaID: run.subareaID, TurnID: turnID, MemberID: run.memberID, AttemptID: run.attemptID,
		Sequence: run.sequence + 1, Tools: run.snapshotTools(true), State: state, Reason: reason, Closed: true, Text: run.firstText,
	}}
	b.notifyActivity(run.scope)
}

func liveReason(reason string) string {
	const maxReasonBytes = 384
	if len(reason) > maxReasonBytes || !utf8.ValidString(reason) || strings.ContainsFunc(reason, unicode.IsControl) {
		return ""
	}
	return strings.Clone(reason)
}

func retainedActivityState(state domain.RunState) bool {
	switch state {
	case domain.RunFailed, domain.RunNotStarted, domain.RunTruncated, domain.RunUnknown:
		return true
	default:
		return false
	}
}

func (b *Events) notifyActivity(scope domain.Scope) {
	for sub := range b.liveSubscriptions {
		if visible(sub.scope, scope) {
			select {
			case sub.ready <- struct{}{}:
			default:
			}
		}
	}
}

func (b *Events) SubscribeLiveActivity(ctx context.Context, scope domain.Scope) (<-chan struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if scope.ProjectID == "" || scope.ChannelID == "" {
		return nil, domain.Invalid
	}
	b.liveMu.Lock()
	defer b.liveMu.Unlock()
	if len(b.liveSubscriptions) >= maxSubscribers {
		return nil, domain.Unavailable
	}
	sub := &liveSubscription{scope: scope, ready: make(chan struct{}, 1)}
	sub.ready <- struct{}{}
	b.liveSubscriptions[sub] = struct{}{}
	go func() {
		<-ctx.Done()
		b.liveMu.Lock()
		defer b.liveMu.Unlock()
		delete(b.liveSubscriptions, sub)
		close(sub.ready)
	}()
	return sub.ready, nil
}

func (b *Events) LiveActivityFrames(scope domain.Scope, after map[domain.ID]uint64) []domain.LiveActivityFrame {
	if scope.ProjectID == "" || scope.ChannelID == "" {
		return nil
	}
	frames := b.liveActivityFrames(scope, after)
	firstObserved := func(tool domain.LiveToolActivity) string {
		return cmp.Or(tool.PendingAt, tool.StartedAt, tool.FinishedAt)
	}
	slices.SortFunc(frames, func(a, z domain.LiveActivityFrame) int {
		if len(a.Tools) > 0 && len(z.Tools) > 0 {
			if order := strings.Compare(firstObserved(a.Tools[0]), firstObserved(z.Tools[0])); order != 0 {
				return order
			}
		} else if len(a.Tools) != len(z.Tools) {
			return len(z.Tools) - len(a.Tools)
		}
		return strings.Compare(string(a.TurnID), string(z.TurnID))
	})
	for i := range frames {
		capLiveFrame(&frames[i])
	}
	return frames
}

func (b *Events) liveActivityFrames(scope domain.Scope, after map[domain.ID]uint64) []domain.LiveActivityFrame {
	b.liveMu.Lock()
	defer b.liveMu.Unlock()
	var frames []domain.LiveActivityFrame
	for id, r := range b.liveTurns {
		if !visible(scope, r.scope) || r.sequence == after[id] {
			continue
		}
		f := domain.LiveActivityFrame{
			Delegated: r.delegated, Scope: r.scope, SubareaID: r.subareaID, TurnID: id, MemberID: r.memberID, AttemptID: r.attemptID, State: r.state, Phase: r.phase,
			Sequence: r.sequence, TextSequence: r.textSequence, Tools: r.snapshotTools(false), Text: r.text, Replace: true, Cropped: r.cropped, Steerable: r.steerable,
		}
		if previous := after[id]; previous > 0 && previous >= r.textReset && !r.cropped {
			rev := r.revisions[previous%liveHistorySize]
			if rev.sequence == previous && rev.textEnd <= len(r.text) {
				f.BaseSequence, f.Text, f.Replace = previous, r.text[rev.textEnd:], false
			}
		}
		frames = append(frames, f)
	}
	for id, closed := range b.closedLiveTurns {
		f := closed.frame
		previous := after[id]
		if previous >= closed.firstTextSequence {
			f.Text = ""
		} else if f.Text != "" {
			f.Phase = domain.LiveResponding
		}
		replay := retainedActivityState(f.State) || f.Text != "" || f.State == domain.RunSucceeded && len(f.Tools) > 0
		if visible(scope, f.Scope) && previous != f.Sequence && (previous != 0 || replay) {
			f.Tools = slices.Clone(f.Tools)
			frames = append(frames, f)
		}
	}
	for id, seq := range after {
		if b.liveTurns[id] == nil {
			if _, found := b.closedLiveTurns[id]; !found {
				frames = append(frames, domain.LiveActivityFrame{Scope: scope, TurnID: id, Sequence: seq + 1, Closed: true})
			}
		}
	}
	return frames
}

func liveTextTail(text string, maxBytes int) (string, bool) {
	if len(text) <= maxBytes {
		return text, false
	}
	first := len(text) - maxBytes
	for first < len(text) && !utf8.RuneStart(text[first]) {
		first++
	}
	return text[first:], true
}

func capLiveFrame(frame *domain.LiveActivityFrame) {
	encodeLength := func() int {
		data, _ := json.Marshal(frame)
		return len(data)
	}
	if encodeLength() <= maxLiveFrameBytes {
		return
	}
	for i := range frame.Tools {
		frame.Tools[i].PendingAt = ""
		frame.Tools[i].StartedAt = ""
		frame.Tools[i].FinishedAt = ""
	}
	if encodeLength() <= maxLiveFrameBytes {
		return
	}
	frame.BaseSequence, frame.Replace, frame.Cropped = 0, true, true
	text := frame.Text
	frame.Text = ""
	for i := range frame.Tools {
		if encodeLength() <= maxLiveFrameBytes-32 {
			break
		}
		frame.Tools[i].Summary = ""
	}
	frame.Text = text
	tail := []rune(frame.Text)
	first, last := 0, len(tail)
	for first < last {
		mid := first + (last-first)/2
		frame.Text = string(tail[mid:])
		if encodeLength() <= maxLiveFrameBytes {
			last = mid
		} else {
			first = mid + 1
		}
	}
	frame.Text = string(tail[first:])
}
