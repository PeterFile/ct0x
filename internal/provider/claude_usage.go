package provider

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

type claudeCallStream struct {
	sessionID string
	active    *claudeMessage
	seen      map[string]bool
	calls     []domain.UsageCall
}

type claudeMessage struct {
	ID    string         `json:"id"`
	Model string         `json:"model"`
	Usage claudeRawUsage `json:"usage"`
}

func (u claudeRawUsage) complete() bool {
	return u.InputTokens != nil && u.OutputTokens != nil && u.CacheReadInputTokens != nil && u.CacheCreationInputTokens != nil
}

func (u claudeRawUsage) tokens() (t domain.UsageTokens) {
	if u.InputTokens != nil {
		t.Input = *u.InputTokens
	}
	if u.OutputTokens != nil {
		t.Output = *u.OutputTokens
	}
	if u.CacheReadInputTokens != nil {
		t.CacheRead = *u.CacheReadInputTokens
	}
	if u.CacheCreationInputTokens != nil {
		t.CacheWrite = *u.CacheCreationInputTokens
	}
	return t
}

func (m claudeModelUsage) tokens() domain.UsageTokens {
	t := domain.UsageTokens{Input: m.InputTokens, Output: m.OutputTokens, CacheRead: m.CacheReadInputTokens}
	if m.CacheCreationInputTokens != nil {
		t.CacheWrite = *m.CacheCreationInputTokens
	}
	return t
}

func claudeUsage(t domain.UsageTokens) *domain.Usage {
	return &domain.Usage{InputTokens: t.Input + t.CacheRead + t.CacheWrite, OutputTokens: t.Output, CacheReadTokens: t.CacheRead}
}

func (s *claudeCallStream) observe(frame *claudeFrame, req *domain.RunRequest) {
	if s.sessionID == "" {
		s.sessionID = frame.SessionID
	}
	if s.sessionID != frame.SessionID {
		return
	}
	var event struct {
		Type    string          `json:"type"`
		Message *claudeMessage  `json:"message"`
		Usage   json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(frame.Event, &event) != nil {
		s.active = nil
		return
	}
	switch event.Type {
	case "message_start":
		s.active = event.Message
		if s.active != nil {
			s.active.Usage.OutputTokens = nil
		}
	case "message_delta":
		if s.active != nil && len(event.Usage) != 0 && json.Unmarshal(event.Usage, &s.active.Usage) != nil {
			s.active = nil
		}
	case "message_stop":
		m := s.active
		s.active = nil
		if m == nil || m.ID == "" || len(m.ID) > 256 || s.seen[m.ID] || !m.Usage.complete() {
			return
		}
		model := m.Model
		if model == "" || len(model) > 256 || model == "<synthetic>" || strings.TrimSpace(model) != model || strings.IndexFunc(model, unicode.IsControl) >= 0 ||
			strings.Contains(model, "://") || req.ClaimToken != "" && strings.Contains(model, req.ClaimToken) || req.MCPToken != "" && strings.Contains(model, req.MCPToken) {
			return
		}
		t := m.Usage.tokens()
		if !usage.ValidTokens(t) || t == (domain.UsageTokens{}) {
			return
		}
		if s.seen == nil {
			s.seen = make(map[string]bool)
		}
		s.seen[m.ID] = true
		s.calls = append(s.calls, domain.UsageCall{Time: time.Now().UTC(), Model: model, UsageTokens: t, CostBasis: domain.UsageUnknown})
	}
}

func claudeEstimate(raw json.RawMessage) *float64 {
	var amount float64
	if len(raw) == 0 || json.Unmarshal(raw, &amount) != nil || amount <= 0 {
		return nil
	}
	return &amount
}

func (out *claudeTurnResult) setUsage(frame claudeFrame, stream claudeCallStream, resumed bool) {
	var models domain.UsageTokens
	knownWrites := true
	for _, m := range frame.ModelUsage {
		t := m.tokens()
		models.Input += t.Input
		models.Output += t.Output
		models.CacheRead += t.CacheRead
		models.CacheWrite += t.CacheWrite
		knownWrites = knownWrites && m.CacheCreationInputTokens != nil
	}
	var total domain.UsageTokens
	a := &domain.InferenceAccounting{}
	if frame.Usage != nil {
		total = frame.Usage.tokens()
		a.CacheWriteTokens = frame.Usage.CacheCreationInputTokens
		a.Complete = frame.Usage.complete()
	} else if !resumed {
		total = models
		if knownWrites {
			a.CacheWriteTokens = &total.CacheWrite
		}
	}
	if total == (domain.UsageTokens{}) || !usage.ValidTokens(total) {
		return
	}
	out.usage = claudeUsage(total)
	a.Usage = out.usage
	out.accounting = a
	var prices map[string]claudeModelUsage
	if !resumed && (len(frame.ModelUsage) == 0 || models == total) {
		prices = frame.ModelUsage
		if cost := claudeEstimate(frame.TotalCostUSD); cost != nil {
			a.Cost = &domain.MonetaryCost{Amount: strconv.FormatFloat(*cost, 'f', -1, 64), Currency: "USD", Basis: domain.CostCLIEstimate}
		}
	}
	if a.Complete && stream.active == nil && stream.sessionID == frame.SessionID {
		out.calls = stream.verified(total, prices)
	}
}

func (s claudeCallStream) verified(remaining domain.UsageTokens, prices map[string]claudeModelUsage) []domain.UsageCall {
	counts := make(map[string]int)
	for _, call := range s.calls {
		remaining.Input -= call.Input
		remaining.Output -= call.Output
		remaining.CacheRead -= call.CacheRead
		remaining.CacheWrite -= call.CacheWrite
		if !usage.ValidTokens(remaining) {
			return nil
		}
		counts[call.Model]++
	}
	if remaining != (domain.UsageTokens{}) {
		return nil
	}
	for i, call := range s.calls {
		m := prices[call.Model]
		if counts[call.Model] != 1 || m.tokens() != call.UsageTokens {
			continue
		}
		if cost := claudeEstimate(m.CostUSD); cost != nil {
			s.calls[i].CostUSD = cost
			s.calls[i].CostBasis = domain.UsageEstimated
		}
	}
	return s.calls
}
