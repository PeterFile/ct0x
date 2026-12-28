package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type activeInspection struct {
	cancel context.CancelFunc
}

type inspectionJob struct {
	access    inspectionAccess
	result    domain.Inspection
	turn      domain.Turn
	quote     directQuote
	sources   []domain.SuggestionEvidence
	scheduled bool
}

const inspectionTimeout = 75 * time.Second
const inspectionCommitTimeout = 8 * time.Second

var inspectionBusy = domain.Problem{Code: domain.Conflict, Message: "巡检正在进行，请等本次结束再试"}
var inspectionFull = domain.Problem{Code: domain.Conflict, Message: "同时进行的巡检已达上限，请稍后再试"}

func (s *Service) reserveInspection(tx domain.Transaction, a inspectionAccess, id domain.ID) (inspectionJob, error) {
	running, full, err := tx.InspectionCapacity(a.grant.ID)
	if err != nil {
		return inspectionJob{}, err
	}
	if running {
		return inspectionJob{}, inspectionBusy
	}
	if full {
		return inspectionJob{}, inspectionFull
	}
	t := domain.Turn{ID: id, Scope: a.grant.Scope, MemberID: a.member.ID, CreatedAt: now(), State: domain.RunNotStarted}
	quote, err := s.inspectionBudget(tx, a, t)
	if err != nil {
		return inspectionJob{}, err
	}
	in := domain.Inspection{ID: id, InspectionTarget: a.grant.InspectionTarget, GrantID: a.grant.ID, StartedAt: t.CreatedAt, State: domain.InspectionRunning, ReservedUSD: float64(quote.amount) / 1e6}
	if err := tx.InsertInspection(in); err != nil {
		return inspectionJob{}, err
	}
	if err := tx.ReserveBudget(t, quote.rate, quote.amount); err != nil {
		return inspectionJob{}, err
	}
	return inspectionJob{access: a, result: in, turn: t, quote: quote}, nil
}

func (s *Service) InspectProject(ctx context.Context, grant domain.ID, m domain.Mutation) (domain.Inspection, error) {
	ctx, cancel := context.WithTimeout(ctx, inspectionTimeout)
	defer cancel()
	record := localMutation("inspect_project", grant, m)
	var job inspectionJob
	id, err := commitWith(ctx, s.updateRecords, record, nil, func(tx domain.Transaction, _ *[]domain.Event) (domain.ID, error) {
		a, err := s.grantedInspection(tx, grant)
		if err != nil {
			return "", err
		}
		job, err = s.reserveInspection(tx, a, newID())
		return job.result.ID, err
	})
	if err != nil {
		return domain.Inspection{}, err
	}
	if job.result.ID != "" {
		proposals, runErr := s.runRegisteredInspection(ctx, cancel, &job)
		finishCtx, done := context.WithTimeout(context.WithoutCancel(ctx), inspectionCommitTimeout)
		defer done()
		ctx = finishCtx
		if err := s.persistInspection(ctx, &job, proposals, runErr); err != nil {
			s.lifecycle.Lock()
			if !s.closed && s.runtime != nil {
				s.wg.Go(func() { _ = s.persistInspection(s.runtime, &job, proposals, runErr) })
			}
			s.lifecycle.Unlock()
			return domain.Inspection{}, err
		}
	}
	return view(ctx, s, func(r domain.Reader) (domain.Inspection, error) { return r.Inspection(id) })
}

func (s *Service) runRegisteredInspection(ctx context.Context, cancel context.CancelFunc, job *inspectionJob) ([]domain.InspectionProposal, error) {
	active := &activeInspection{cancel: cancel}
	s.inspectionCancels.Store(job.result.GrantID, active)
	defer s.inspectionCancels.CompareAndDelete(job.result.GrantID, active)
	proposals, runErr := s.runInspection(ctx, job)
	if runErr == nil {
		runErr = ctx.Err()
	}
	return proposals, runErr
}

func (s *Service) currentInspection(r domain.Reader, job *inspectionJob) (inspectionAccess, error) {
	a, err := s.grantedInspection(r, job.result.GrantID)
	if err != nil {
		return a, err
	}
	if a.grant.InspectionTarget != job.result.InspectionTarget || a.member.Role != job.access.member.Role || a.member.AssignedAccount != job.access.member.AssignedAccount || !slices.Equal(a.exclusions, job.access.exclusions) {
		return a, invalidInspectionGrant
	}
	channels := map[domain.ID]bool{a.grant.ChannelID: true}
	for _, e := range job.sources {
		if e.Kind == "code" && len(a.exclusions) > 0 {
			if err := workspacefs.CheckInspectionPath(a.root.LocalPath, a.root.Identity, e.Path, a.exclusions); err != nil {
				return a, invalidInspectionGrant
			}
		}
		if e.ChannelID != "" && !channels[e.ChannelID] {
			if err := requireActiveScope(r, domain.Scope{ProjectID: a.project.ID, ChannelID: e.ChannelID}); err != nil {
				return a, err
			}
			channels[e.ChannelID] = true
		}
	}
	return a, nil
}

func (s *Service) bindInspection(ctx context.Context, job *inspectionJob, event domain.ProviderEvent) error {
	return s.read(ctx, func(r domain.Reader) error {
		a, err := s.currentInspection(r, job)
		if err != nil {
			return err
		}
		route, err := s.inspectionRoute(r, a, job.turn.ID)
		if err != nil {
			return err
		}
		if event.Selection.ID != "" && (event.Selection.ID != route.ProviderID || event.Selection.Bound() && event.Selection != s.providerStatus(route.ProviderID).Selection()) {
			return domain.Problem{Code: domain.PreconditionFailed, Message: "巡检模型的执行身份已变化，未发送项目资料"}
		}
		report, err := ExecutionBudget(r, job.turn)
		if err != nil {
			return err
		}
		if report.Revision != job.quote.revision {
			return domain.Problem{Code: domain.Conflict, Message: "预算已更新，请核对设置后重新巡检"}
		}
		for _, limit := range report.Limits {
			if limit.RemainingUSD < 0 {
				return domain.Problem{Code: domain.Conflict, Message: "剩余预算不足，已中止巡检"}
			}
		}
		if job.quote.rate.Subscription {
			q, err := s.quotaSnapshot(r, route.ProviderID, "", 0)
			if err != nil {
				return err
			}
			if !subscriptionAvailable(q, now()) {
				return domain.Problem{Code: domain.Conflict, Message: "订阅额度不可用，已中止巡检"}
			}
		}
		return nil
	})
}

var inspectionSensitive = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://[^\s]+|-----BEGIN [A-Z ]*PRIVATE KEY-----.*|[a-z0-9_+/=-]{40,})`)

func inspectionText(text string, limit int) string {
	text = domain.RedactInlineSecrets(text)
	text = inspectionSensitive.ReplaceAllString(text, "[已脱敏]")
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

func inspectionKey(target domain.InspectionTarget, e domain.SuggestionEvidence) domain.ID {
	source := string(e.TaskID)
	switch e.Kind {
	case "failure":
		source = string(e.MessageID)
	case "code":
		source = e.Path + "\x00" + strings.ToLower(e.Text)
	}
	return domain.ID(hash(strings.Join([]string{string(target.ProjectID), e.Kind, source}, "\x00")))
}

func (s *Service) collectInspection(ctx context.Context, job *inspectionJob) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var sources []domain.SuggestionEvidence
	err := s.read(ctx, func(r domain.Reader) error {
		if _, err := s.currentInspection(r, job); err != nil {
			return err
		}
		var err error
		sources, job.result.Partial, err = r.InspectionSources(job.result.ProjectID, nil)
		return err
	})
	if err != nil {
		return err
	}
	if root := job.access.root; root.LocalPath != "" {
		scan, err := workspacefs.InspectCode(ctx, root.LocalPath, root.Identity, job.access.exclusions, 32, func() error {
			return s.read(ctx, func(r domain.Reader) error {
				_, err := s.grantedInspection(r, job.result.GrantID)
				return err
			})
		})
		job.result.Partial = job.result.Partial || scan.Partial
		job.result.FilesRead = scan.Files
		if err != nil {
			return err
		}
		for _, v := range scan.Todos {
			if inspectionText(v.Path, 512) != v.Path {
				job.result.Partial = true
				continue
			}
			sources = append(sources, domain.SuggestionEvidence{Kind: "code", Path: v.Path, Line: v.Line, Text: v.Text})
		}
	}
	seen := map[domain.ID]bool{}
	for _, e := range sources {
		e.Text = inspectionText(e.Text, 240)
		key := inspectionKey(job.result.InspectionTarget, e)
		if e.Text == "" || seen[key] {
			continue
		}
		seen[key] = true
		job.sources = append(job.sources, e)
	}
	job.result.SourceCount = len(job.sources)
	return nil
}

type inspectionSource struct {
	Source int    `json:"source"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
}

func (job *inspectionJob) prompt() (string, error) {
	input := struct {
		Role    string             `json:"bot_role"`
		Project string             `json:"project"`
		Sources []inspectionSource `json:"sources"`
	}{Role: inspectionText(job.access.member.Role, 320), Project: inspectionText(job.access.project.Name, 80)}
	for i, e := range job.sources {
		text := e.Text
		if e.Kind == "code" {
			text = fmt.Sprintf("%s:%d %s", e.Path, e.Line, text)
		}
		input.Sources = append(input.Sources, inspectionSource{Source: i + 1, Kind: e.Kind, Text: text})
	}
	body, err := json.Marshal(input)
	return string(body), err
}

func (s *Service) runInspection(ctx context.Context, job *inspectionJob) ([]domain.InspectionProposal, error) {
	if err := s.collectInspection(ctx, job); err != nil || len(job.sources) == 0 {
		return nil, err
	}
	prompt, err := job.prompt()
	if err != nil {
		return nil, err
	}
	if err := s.bindInspection(ctx, job, domain.ProviderEvent{}); err != nil {
		return nil, err
	}
	var bound atomic.Bool
	req := domain.InspectionModelRequest{ProviderID: job.result.ProviderID, Model: job.result.Model, Prompt: prompt, Bind: func(event domain.ProviderEvent) error {
		err := s.bindInspection(ctx, job, event)
		bound.Store(err == nil)
		return err
	}}
	reply, err := s.cfg.InspectionModel.InspectProject(ctx, req)
	if reply.Dispatched || reply.Accounting != nil {
		state := domain.RunFailed
		if err == nil && reply.Dispatched && bound.Load() && reply.Model == req.Model {
			state = domain.RunSucceeded
		}
		accounting := reply.Accounting
		if accounting != nil {
			job.result.Usage = accounting.Usage
			if reply.Model != req.Model && (accounting.Cost == nil || accounting.Cost.Basis != domain.CostProviderReported) {
				unverified := *accounting
				unverified.Complete = false
				accounting = &unverified
			}
		}
		job.turn.State = state
		job.turn.Receipt = &domain.ExecutionReceipt{State: state, Accounting: accounting}
	}
	if err != nil {
		return nil, err
	}
	if !bound.Load() || !reply.Dispatched || reply.Model != req.Model || len(reply.Proposals) > 8 {
		return nil, domain.Problem{Code: domain.PreconditionFailed, Message: "无法核实巡检模型或返回结果，已放弃本次建议"}
	}
	for _, p := range reply.Proposals {
		if p.Source < 1 || p.Source > len(job.sources) || utf8.RuneCountInString(p.Title) > 80 || utf8.RuneCountInString(p.Reason) > 240 ||
			inspectionText(p.Title, 80) == "" || inspectionText(p.Reason, 240) == "" {
			return nil, domain.Problem{Code: domain.Invalid, Message: "模型返回的建议或依据无效，已放弃本次建议"}
		}
	}
	return reply.Proposals, nil
}

func (s *Service) persistInspection(ctx context.Context, job *inspectionJob, proposals []domain.InspectionProposal, runErr error) error {
	defer s.wakeSchedules()
	const firstDelay = 250 * time.Millisecond
	for delay := firstDelay; ; delay = min(delay*2, 15*time.Second) {
		base := ctx
		if job.scheduled && delay == firstDelay {
			base = context.WithoutCancel(ctx)
		}
		finishCtx, done := context.WithTimeout(base, inspectionCommitTimeout)
		err := s.finishInspection(finishCtx, job, proposals, runErr)
		done()
		if err == nil {
			return nil
		}
		if delay == firstDelay {
			slog.Warn("巡检暂未结算，将重试保存结果，不会重复调用模型")
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
	}
}

func (s *Service) finishInspection(ctx context.Context, job *inspectionJob, proposals []domain.InspectionProposal, runErr error) error {
	return s.updateRecords(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		at := now()
		in := job.result
		var run domain.ScheduleRun
		if job.scheduled {
			var err error
			run, err = tx.ScheduleRun(in.ID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return err
			}
			if run.FinishedAt != nil {
				return nil
			}
		} else {
			previous, err := tx.Inspection(in.ID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return err
			}
			if err == nil && previous.State != domain.InspectionRunning {
				return nil
			}
		}
		finish := func() error {
			if err := tx.FinishInspection(in, job.turn); err != nil || run.ID == "" {
				return err
			}
			return settleScheduledInspection(tx, run, in)
		}
		in.FinishedAt = &at
		in.State = domain.InspectionSucceeded
		if runErr == nil {
			_, runErr = s.currentInspection(tx, job)
		}
		if runErr != nil {
			in.State = domain.InspectionFailed
			in.Error = inspectionReason(runErr)
			return finish()
		}
		seen := map[int]bool{}
		for _, p := range proposals {
			if seen[p.Source] {
				continue
			}
			seen[p.Source] = true
			e := job.sources[p.Source-1]
			id := inspectionKey(in.InspectionTarget, e)
			item, err := tx.Suggestion(id)
			if errors.Is(err, domain.NotFound) {
				item = domain.Suggestion{
					ID: id, CreatedAt: at, Status: domain.SuggestionPending, History: []domain.SuggestionReview{},
					OriginalGrantID: in.GrantID, FirstInspectionID: in.ID, RootKey: job.access.grant.RootKey,
					InspectionTarget: in.InspectionTarget, Title: inspectionText(p.Title, 80), Reason: inspectionText(p.Reason, 240),
				}
				in.Added++
			} else if err != nil {
				return err
			}
			in.Found++
			item.LastSeenAt = at
			item.SeenCount++
			if item.Status != domain.SuggestionAccepted && item.BotID == in.BotID && item.RootKey == job.access.grant.RootKey {
				if item.Evidence != e || item.GrantID != in.GrantID {
					item.Version++
				}
				item.InspectionTarget = in.InspectionTarget
				item.GrantID = in.GrantID
				item.InspectionID = in.ID
				item.Evidence = e
			}
			if err := tx.SaveSuggestion(item); err != nil {
				return err
			}
			if err := tx.RecordSuggestionDiscovery(id, in.ID, at); err != nil {
				return err
			}
		}
		return finish()
	})
}
