package coordination

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"

	"agentworkspace/internal/domain"
)

const (
	replayCapacity = 256
	liveCapacity   = 32
	maxSubscribers = 128
)

type subscription struct {
	scope domain.Scope
	queue chan domain.Event
	done  chan struct{}
}

type Events struct {
	mu          sync.Mutex
	epoch       string
	sequence    uint64
	replay      [replayCapacity]domain.Event
	subscribers map[*subscription]struct{}

	liveMu            sync.Mutex
	liveTurns         map[domain.ID]*liveTurn
	closedLiveTurns   map[domain.ID]closedLiveTurn
	liveOrder         uint64
	liveSubscriptions map[*liveSubscription]struct{}

	wsChangesMu  sync.Mutex
	wsChanges    map[domain.ID]*projectLiveChanges
	wsChangeSubs map[*wsChangeSubscription]struct{}
}

func NewEvents() *Events {
	var epoch [16]byte
	rand.Read(epoch[:])
	return &Events{
		epoch:             hex.EncodeToString(epoch[:]),
		subscribers:       make(map[*subscription]struct{}),
		liveTurns:         make(map[domain.ID]*liveTurn),
		closedLiveTurns:   make(map[domain.ID]closedLiveTurn),
		liveSubscriptions: make(map[*liveSubscription]struct{}),
		wsChanges:         make(map[domain.ID]*projectLiveChanges),
		wsChangeSubs:      make(map[*wsChangeSubscription]struct{}),
	}
}

func (b *Events) cursor(sequence uint64) string {
	return b.epoch + "." + strconv.FormatUint(sequence, 10)
}

func visible(scope, event domain.Scope) bool {
	return (scope.ProjectID == "" || scope.ProjectID == event.ProjectID) &&
		(scope.ChannelID == "" || scope.ChannelID == event.ChannelID)
}

func (b *Events) Publish(event domain.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sequence++
	event.ID = b.cursor(b.sequence)
	b.replay[(b.sequence-1)%replayCapacity] = event
	for sub := range b.subscribers {
		if !visible(sub.scope, event.Scope) {
			continue
		}
		select {
		case sub.queue <- event:
		default:
			b.remove(sub)
		}
	}
}

func (b *Events) remove(sub *subscription) {
	delete(b.subscribers, sub)
	close(sub.queue)
	close(sub.done)
}

func (b *Events) Subscribe(ctx context.Context, scope domain.Scope, after string) (<-chan domain.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if scope.ChannelID != "" && scope.ProjectID == "" {
		return nil, domain.Invalid
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.subscribers) == maxSubscribers {
		return nil, domain.Unavailable
	}
	sub := &subscription{scope: scope, queue: make(chan domain.Event, replayCapacity+liveCapacity), done: make(chan struct{})}
	if after != "" {
		epoch, raw, _ := strings.Cut(after, ".")
		sequence, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || epoch != b.epoch || sequence > b.sequence || b.sequence-sequence > replayCapacity {
			sub.queue <- domain.Event{ID: b.cursor(b.sequence), Type: domain.EventReset, Scope: scope}
		} else {
			for i := sequence; i < b.sequence; i++ {
				event := b.replay[i%replayCapacity]
				if visible(scope, event.Scope) {
					sub.queue <- event
				}
			}
		}
	}
	b.subscribers[sub] = struct{}{}
	go func() {
		select {
		case <-ctx.Done():
			b.mu.Lock()
			if _, ok := b.subscribers[sub]; ok {
				b.remove(sub)
			}
			b.mu.Unlock()
		case <-sub.done:
		}
	}()
	return sub.queue, nil
}
