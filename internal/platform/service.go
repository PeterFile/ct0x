package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

type Config struct {
	DataDir   string
	MaxActive int
	MCPURL    string
}

type Service struct {
	cfg      Config
	db       domain.Store
	provider domain.Provider
	events   *coordination.Events
	blobs    *artifactfs.Store

	fileGuards   sync.Mutex
	heldFiles    map[string]*fileGuard
	commit       sync.Mutex
	probeMu      sync.Mutex
	providers    []domain.ProviderStatus
	launchBootID string
	lifecycle    sync.Mutex
	runtime      context.Context
	cancel       context.CancelFunc
	closed       bool
	wg           sync.WaitGroup
	wake         chan struct{}
}

func New(cfg Config, db domain.Store, provider domain.Provider) (*Service, error) {
	if cfg.DataDir == "" || db == nil || provider == nil {
		return nil, domain.Invalid
	}
	if cfg.MaxActive <= 0 {
		cfg.MaxActive = 1
	}
	absolute, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	cfg.DataDir = absolute
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return nil, err
	}
	physical, err := filepath.EvalSymlinks(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	cfg.DataDir = physical
	root, err := os.OpenRoot(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	blobs, err := artifactfs.New(root, 40<<20)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg, db: db, provider: provider, events: coordination.NewEvents(), blobs: blobs, wake: make(chan struct{}, 1), heldFiles: make(map[string]*fileGuard)}, nil
}

func (s *Service) Events() domain.EventBus { return s.events }

func newID() domain.ID {
	var b [16]byte
	rand.Read(b[:])
	return domain.ID(hex.EncodeToString(b[:]))
}

func now() time.Time { return time.Now().UTC() }

func hash(str string) string {
	h := sha256.Sum256([]byte(str))
	return hex.EncodeToString(h[:])
}

func view[T any](ctx context.Context, s *Service, read func(domain.Reader) (T, error)) (out T, err error) {
	err = s.db.View(ctx, func(r domain.Reader) error {
		var err error
		out, err = read(r)
		return err
	})
	return out, err
}

func (s *Service) update(ctx context.Context, fn func(domain.Transaction, *[]domain.Event) error) error {
	s.commit.Lock()
	defer s.commit.Unlock()
	var events []domain.Event
	if err := s.db.Update(ctx, func(tx domain.Transaction) error { return fn(tx, &events) }); err != nil {
		return err
	}
	for _, event := range events {
		s.events.Publish(event)
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func emit(events *[]domain.Event, kind domain.EventType, scope domain.Scope, id domain.ID) {
	*events = append(*events, domain.Event{Type: kind, Scope: scope, EntityID: id, At: now()})
}

type command[T any] func(domain.Transaction, *[]domain.Event) (T, error)

func mutate[T any](ctx context.Context, s *Service, op string, actor, scope domain.ID, m domain.Mutation, change command[T]) (out T, err error) {
	return guardedMutation(ctx, s, op, actor, scope, m, nil, change)
}

func guardedMutation[T any](ctx context.Context, s *Service, op string, actor, scope domain.ID, m domain.Mutation, guard func(domain.Transaction) error, change command[T]) (out T, err error) {
	if m.Key == "" || len(m.PayloadSHA256) != 64 {
		return out, domain.Invalid
	}
	record := domain.IdempotencyRecord{Operation: op, ActorID: actor, ScopeID: scope, Key: m.Key, PayloadSHA256: m.PayloadSHA256, CreatedAt: now()}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if guard != nil {
			if err := guard(tx); err != nil {
				return err
			}
		}
		prior, err := tx.ReserveIdempotency(record)
		if err != nil {
			return err
		}
		if prior != nil {
			return json.Unmarshal(prior.Result, &out)
		}
		out, err = change(tx, events)
		if err != nil {
			return err
		}
		record.Result, err = json.Marshal(out)
		if err != nil {
			return err
		}
		return tx.CompleteIdempotency(record)
	})
	return out, err
}

func scopeID(scope domain.Scope) domain.ID {
	if scope.ThreadID != "" {
		return scope.ThreadID
	}
	if scope.ChannelID != "" {
		return scope.ChannelID
	}
	return scope.ProjectID
}

func (s *Service) Providers(context.Context) ([]domain.ProviderStatus, error) {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	return append([]domain.ProviderStatus{}, s.providers...), nil
}

func (s *Service) ReprobeProviders(ctx context.Context) ([]domain.ProviderStatus, error) {
	statuses, err := s.provider.Probe(ctx)
	if err != nil {
		return nil, err
	}
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	for i := range statuses {
		for _, old := range s.providers {
			if old.ID == statuses[i].ID && old.Path == statuses[i].Path && old.Version == statuses[i].Version && old.Transport == statuses[i].Transport {
				statuses[i].Connectivity = old.Connectivity
				statuses[i].Capabilities.MCP = statuses[i].Capabilities.MCP || old.Capabilities.MCP
				statuses[i].Capabilities.Compact = statuses[i].Capabilities.Compact || old.Capabilities.Compact
				statuses[i].Capabilities.Usage = statuses[i].Capabilities.Usage || old.Capabilities.Usage
			}
		}
	}
	s.providers = statuses
	s.events.Publish(domain.Event{Type: domain.EventProvider, At: now()})
	return append([]domain.ProviderStatus{}, statuses...), nil
}

func (s *Service) Close() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
	return s.blobs.Close()
}

func policy(r domain.Reader, scope domain.Scope) (domain.Policy, error) {
	p, err := r.Policy(scope)
	if !errors.Is(err, domain.NotFound) {
		return p, err
	}
	if _, err := r.Channel(scope); err != nil {
		return p, err
	}
	project, err := r.Project(scope.ProjectID)
	p.Scope = scope
	p.Tier = project.PolicyTier
	defaultPolicyLimits(&p.PolicyInput)
	return p, err
}

var _ domain.Service = (*Service)(nil)

type fileGuard struct {
	mu    sync.Mutex
	users int
}

func (s *Service) guardFiles(key string) func() {
	s.fileGuards.Lock()
	guard := s.heldFiles[key]
	if guard == nil {
		guard = &fileGuard{}
		s.heldFiles[key] = guard
	}
	guard.users++
	s.fileGuards.Unlock()
	guard.mu.Lock()
	return func() {
		guard.mu.Unlock()
		s.fileGuards.Lock()
		guard.users--
		if guard.users == 0 {
			delete(s.heldFiles, key)
		}
		s.fileGuards.Unlock()
	}
}

func (s *Service) observeProvider(id string, update func(*domain.ProviderStatus)) {
	s.probeMu.Lock()
	changed := false
	for i := range s.providers {
		if s.providers[i].ID == id {
			before := s.providers[i]
			update(&s.providers[i])
			changed = before != s.providers[i]
			break
		}
	}
	s.probeMu.Unlock()
	if changed {
		s.events.Publish(domain.Event{Type: domain.EventProvider, At: now()})
	}
}
