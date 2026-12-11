package coordination

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	maxLiveTurns       = 16
	maxClosedLiveTurns = 32
	maxLiveTools       = 12
	maxLiveTextBytes   = 3072
	maxLiveFrameBytes  = 4096
	liveHistorySize    = 64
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

type liveTool struct {
	key string
	row domain.LiveToolActivity
}

type liveTurn struct {
	scope             domain.Scope
	memberID          domain.ID
	attemptID         domain.ID
	state             domain.RunState
	phase             domain.LivePhase
	sequence          uint64
	textReset         uint64
	revisions         [liveHistorySize]liveRevision
	text              string
	firstText         string
	firstTextSequence uint64
	cropped           bool
	steerable         bool
	tools             []liveTool
	toolIndex         int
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
		run = &liveTurn{scope: scope, memberID: memberID}
	}
	if run.scope != scope || run.memberID != memberID || !run.apply(update) {
		return
	}
	b.liveTurns[turnID] = run
	b.notifyActivity(scope)
}

func (r *liveTurn) apply(update domain.ProviderActivity) bool {
	changed := false
	if update.AttemptID != "" && update.AttemptID != r.attemptID {
		if r.attemptID != "" {
			return false
		}
		r.attemptID = update.AttemptID
		changed = true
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
				changed = true
			}
		} else if text != "" {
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
		changed = changed || r.phase != update.Phase
		r.phase = update.Phase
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
	if update.Tool != nil {
		changed = r.updateTool(*update.Tool) || changed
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

func (r *liveTurn) updateTool(update domain.ProviderToolActivity) bool {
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
	}
	for i := range r.tools {
		tool := &r.tools[i]
		if tool.key != update.Key {
			continue
		}
		if tool.row.State == domain.LiveToolSucceeded || tool.row.State == domain.LiveToolFailed {
			return false
		}
		if tool.row.State == domain.LiveToolRunning && update.State == domain.LiveToolPending {
			update.State = domain.LiveToolRunning
		}
		if kind == "" {
			kind = tool.row.Kind
		}
		if details.Name == "" {
			details.Name = tool.row.Name
		}
		if details.Summary == "" {
			details.Summary = tool.row.Summary
		}
		if tool.row.State == update.State && tool.row.Kind == kind && tool.row.LiveToolDetails == details {
			return false
		}
		tool.row.State, tool.row.Kind, tool.row.LiveToolDetails = update.State, kind, details
		return true
	}
	if kind == "" {
		kind = domain.LiveTool
	}
	if len(r.tools) == maxLiveTools {
		oldest := slices.IndexFunc(r.tools, func(tool liveTool) bool {
			return tool.row.State == domain.LiveToolSucceeded || tool.row.State == domain.LiveToolFailed
		})
		if oldest < 0 {
			oldest = 0
		}
		r.tools = slices.Delete(r.tools, oldest, oldest+1)
	}
	r.toolIndex++
	r.tools = append(r.tools, liveTool{key: strings.Clone(update.Key), row: domain.LiveToolActivity{
		Index: r.toolIndex, Kind: kind, State: update.State, LiveToolDetails: details,
	}})
	return true
}

func liveLabel(label string, maxBytes int) string {
	if label == "" || len(label) > maxBytes || strings.ContainsFunc(label, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune(" -._/()", r)
	}) {
		return ""
	}
	return strings.Clone(label)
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
			if !retainedActivityState(ended.frame.State) && (oldestTransient == "" || ended.order < b.closedLiveTurns[oldestTransient].order) {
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
		Scope: run.scope, TurnID: turnID, MemberID: run.memberID, AttemptID: run.attemptID,
		Sequence: run.sequence + 1, State: state, Reason: reason, Closed: true, Text: run.firstText,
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
	for i := range frames {
		capLiveFrame(&frames[i])
	}
	slices.SortFunc(frames, func(a, z domain.LiveActivityFrame) int {
		return strings.Compare(string(a.TurnID), string(z.TurnID))
	})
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
			Scope: r.scope, TurnID: id, MemberID: r.memberID, AttemptID: r.attemptID, State: r.state, Phase: r.phase,
			Sequence: r.sequence, Text: r.text, Replace: true, Cropped: r.cropped, Steerable: r.steerable,
		}
		if previous := after[id]; previous > 0 && previous >= r.textReset && !r.cropped {
			rev := r.revisions[previous%liveHistorySize]
			if rev.sequence == previous && rev.textEnd <= len(r.text) {
				f.BaseSequence, f.Text, f.Replace = previous, r.text[rev.textEnd:], false
			}
		}
		for _, tool := range r.tools {
			f.Tools = append(f.Tools, tool.row)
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
		if visible(scope, f.Scope) && previous != f.Sequence && (previous != 0 || retainedActivityState(f.State) || f.Text != "") {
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
	frame.BaseSequence, frame.Replace, frame.Cropped = 0, true, true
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
