package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

type Config struct {
	Browser        BrowserHost
	DataDir        string
	SkillHTTP      http.RoundTripper
	MaxActive      int
	MCPURL         string
	MessageRouter  MessageRouter
	SummaryGateway SummaryGateway
	ExecutionNodes []ExecutionNode

	InspectionModel domain.InspectionModel
	ChannelNamer    domain.ChannelNamer
}

type Service struct {
	cfg           Config
	db            domain.Store
	provider      domain.Provider
	defaultNode   domain.ExecutionNodeID
	nodes         map[domain.ExecutionNodeID]*executionNode
	events        *coordination.Events
	blobs         *artifactfs.Store
	dataIdentity  os.FileInfo
	documentScans sync.Map
	promotionKey  [32]byte

	fileGuards         sync.Mutex
	heldFiles          map[string]*fileGuard
	commit             sync.Mutex
	workspaceAdmission sync.RWMutex
	worktreeClaims     map[chan struct{}][]domain.TurnExecutionRoot
	executionAdmission sync.Mutex
	activeCompactions  int
	reprobeMu          sync.Mutex
	probeMu            sync.Mutex
	providers          []domain.ProviderStatus
	accountDefaults    atomic.Pointer[accountAdmission]
	providerRuns       sync.Map
	directStreams      sync.Map
	relayStops         sync.Map
	directQuestions    sync.Map
	setupCancels       sync.Map
	inspectionCancels  sync.Map
	liveChangeSamplers sync.Map
	quotaChecks        sync.Map
	nativeQuestions    sync.Map
	routeWake          chan struct{}
	terminalMu         sync.Mutex
	remoteTerminals    atomic.Bool
	terminalStarts     map[terminalWindow]terminalPermit
	terminals          map[domain.ID]*terminalRuntime
	finishedTerminals  []domain.ID
	lifecycle          sync.Mutex
	runtime            context.Context
	cancel             context.CancelFunc
	closed             bool
	wg                 sync.WaitGroup
	wake               chan struct{}
	steerWake          chan struct{}
	publicationWake    chan struct{}
	scheduleWake       chan struct{}
	namingWake         chan struct{}
}

func New(cfg Config, db domain.Store, provider domain.Provider) (*Service, error) {
	if cfg.DataDir == "" || db == nil || provider == nil {
		return nil, domain.Invalid
	}
	if cfg.MaxActive <= 0 {
		cfg.MaxActive = 1
	}
	if cfg.Browser != nil {
		if err := db.View(context.Background(), func(r domain.Reader) error {
			workspace, err := r.Workspace()
			if err != nil {
				return err
			}
			if workspace.TeamHostID != "" {
				cfg.Browser = nil
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	defaultNode, nodes, err := loadExecutionNodes(context.Background(), db, provider, cfg.ExecutionNodes)
	if err != nil {
		return nil, err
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
	dataIdentity, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	blobs, err := artifactfs.New(root, 40<<20)
	if err != nil {
		return nil, err
	}
	var promotionKey [32]byte
	rand.Read(promotionKey[:])
	return &Service{cfg: cfg, db: db, provider: provider, defaultNode: defaultNode, nodes: nodes, events: coordination.NewEvents(), blobs: blobs, wake: make(chan struct{}, 1), routeWake: make(chan struct{}, 1),
		worktreeClaims: make(map[chan struct{}][]domain.TurnExecutionRoot),
		heldFiles:      make(map[string]*fileGuard), terminals: make(map[domain.ID]*terminalRuntime),
		publicationWake: make(chan struct{}, 1),
		scheduleWake:    make(chan struct{}, 1),
		namingWake:      make(chan struct{}, 1),
		dataIdentity:    dataIdentity, steerWake: make(chan struct{}, 1), promotionKey: promotionKey}, nil
}

func (s *Service) Events() domain.EventBus { return s.events }

func (s *Service) DriverSpecs() ([]domain.DriverSpec, bool) {
	catalog, ok := s.provider.(domain.DriverCatalog)
	if !ok {
		return nil, false
	}
	return catalog.Specs(), true
}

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
	err = s.read(ctx, func(r domain.Reader) error {
		var err error
		out, err = read(r)
		return err
	})
	return out, err
}

func (s *Service) updateRecords(ctx context.Context, fn func(domain.Transaction, *[]domain.Event) error) error {
	return s.db.Update(ctx, func(tx domain.Transaction) error {
		return fn(executionTransaction{Transaction: tx, executionRoots: executionRoots{service: s}}, nil)
	})
}

func (s *Service) update(ctx context.Context, fn func(domain.Transaction, *[]domain.Event) error) error {
	s.commit.Lock()
	defer s.commit.Unlock()
	var events []domain.Event
	var defaults *accountAdmission
	if err := s.db.Update(ctx, func(tx domain.Transaction) error {
		if err := fn(executionTransaction{Transaction: tx, executionRoots: executionRoots{service: s}}, &events); err != nil {
			return err
		}
		if s.accountDefaults.Load() == nil || slices.ContainsFunc(events, func(e domain.Event) bool { return e.Type == domain.EventProvider }) {
			accounts, err := tx.ProviderAccounts()
			if err != nil {
				return err
			}
			defaults = &accountAdmission{primary: map[string]bool{}, ready: map[domain.ID]string{}, available: map[string]bool{}}
			for _, account := range accounts {
				if account.Paused || s.accountSpec(account.ProviderID) == nil {
					continue
				}
				defaults.ready[account.ID] = account.ProviderID
				defaults.available[account.ProviderID] = true
				if account.Default {
					defaults.primary[account.ProviderID] = true
				}
			}
		}
		return reconcileStaleDecisions(tx, &events)
	}); err != nil {
		return err
	}
	if defaults != nil {
		s.accountDefaults.Store(defaults)
	}
	for _, event := range events {
		s.events.Publish(event)
		if event.Type == domain.EventTask {
			select {
			case s.publicationWake <- struct{}{}:
			default:
			}
		}
	}
	s.wakeScheduler()
	return nil
}

func (s *Service) wakeScheduler() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func emit(events *[]domain.Event, kind domain.EventType, scope domain.Scope, id domain.ID) {
	*events = append(*events, domain.Event{Type: kind, Scope: scope, EntityID: id, At: now()})
}

type command[T any] func(domain.Transaction, *[]domain.Event) (T, error)

func localMutation(op string, id domain.ID, m domain.Mutation) domain.IdempotencyRecord {
	return domain.IdempotencyRecord{Operation: op, ScopeID: id, ActorID: domain.LocalUser, Key: m.Key, PayloadSHA256: m.PayloadSHA256}
}

func mutate[T any](ctx context.Context, s *Service, op string, actor, scope domain.ID, m domain.Mutation, change command[T]) (out T, err error) {
	return guardedMutation(ctx, s, op, actor, scope, m, nil, change)
}

func guardedMutation[T any](ctx context.Context, s *Service, op string, actor, scope domain.ID, m domain.Mutation, guard func(domain.Transaction) error, change command[T]) (T, error) {
	record := domain.IdempotencyRecord{Operation: op, ActorID: actor, ScopeID: scope, Key: m.Key, PayloadSHA256: m.PayloadSHA256}
	return commitMutation(ctx, s, record, guard, change)
}

func validIdempotency(record domain.IdempotencyRecord) bool {
	return record.Key != "" && len(record.PayloadSHA256) == 64
}

func commitMutation[T any](ctx context.Context, s *Service, record domain.IdempotencyRecord, guard func(domain.Transaction) error, change command[T]) (T, error) {
	return commitWith(ctx, s.update, record, guard, change)
}

type mutationUpdate func(context.Context, func(domain.Transaction, *[]domain.Event) error) error

func commitWith[T any](ctx context.Context, update mutationUpdate, record domain.IdempotencyRecord, guard func(domain.Transaction) error, change command[T]) (out T, err error) {
	if !validIdempotency(record) {
		return out, domain.Invalid
	}
	record.CreatedAt = now()
	err = update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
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
		if device := remote.DeviceID(ctx); device != "" {
			if err := tx.InsertAudit(domain.AuditEvent{
				ID: newID(), ActorID: record.ActorID, Type: "remote_mutation", EntityType: "remote_device",
				EntityID: domain.ID(device), CreatedAt: record.CreatedAt,
				Payload: auditPayload(map[string]any{
					"operation": record.Operation, "scope_id": record.ScopeID,
					"key_sha256": hash(record.Key), "payload_sha256": record.PayloadSHA256,
				}),
			}); err != nil {
				return err
			}
		}
		return tx.CompleteIdempotency(record)
	})
	return out, err
}

func scopeID(scope domain.Scope) domain.ID {
	if scope.ChannelID != "" {
		return scope.ChannelID
	}
	return scope.ProjectID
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
	if s.cfg.Browser != nil {
		s.cfg.Browser.Revoke(true)
	}
	s.wg.Wait()
	return s.blobs.Close()
}

func policy(r domain.Reader, scope domain.Scope) (domain.Policy, error) {
	p, err := r.Policy(scope)
	if !errors.Is(err, domain.NotFound) {
		return p, err
	}
	channel, err := r.Channel(scope)
	if err != nil {
		return p, err
	}
	p.Scope = scope
	p.CoordinatorMemberID = channel.DefaultChatMemberID
	if channel.BotGroup {
		p.MaxMembers = domain.MaxBotGroupMembers
		p.DiscussionBudget = domain.MaxBotGroupMembers
	}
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
