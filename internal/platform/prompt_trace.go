package platform

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

type sessionReason string

const (
	sessionNew               sessionReason = "new"
	sessionResumed           sessionReason = "resumed"
	sessionCompacted         sessionReason = "compacted"
	sessionRevisionChanged   sessionReason = "revision_changed"
	sessionResumeUnsupported sessionReason = "resume_unsupported"
	sessionMissingNativeID   sessionReason = "missing_native_id"
	sessionSingleUse         sessionReason = "single_use"
)

var promptTraceLog = slog.New(slog.NewJSONHandler(os.Stderr, nil))
var promptTraceKey = sync.OnceValue(func() []byte { return []byte(rand.Text()) })

func traceDigest(text string) string {
	if text == "" {
		return ""
	}
	mac := hmac.New(sha256.New, promptTraceKey())
	mac.Write([]byte(text))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

type promptSegment struct {
	Field string `json:"field"`
	Start int    `json:"start"`
	Bytes int    `json:"bytes"`
	Hash  string `json:"hash"`
}

func promptSegments(text string) []promptSegment {
	var segments []promptSegment
	offset := 0
	if !strings.HasPrefix(text, "{") {
		i := strings.Index(text, "\n{")
		if i < 0 {
			return nil
		}
		offset = i + 1
		segments = append(segments, promptSegment{"instruction", 0, offset, traceDigest(text[:offset])})
	}
	dec := json.NewDecoder(strings.NewReader(text[offset:]))
	if _, err := dec.Token(); err != nil {
		return nil
	}
	var value json.RawMessage
	for dec.More() {
		start := offset + int(dec.InputOffset())
		if text[start] == ',' {
			start++
		}
		key, err := dec.Token()
		if err != nil || dec.Decode(&value) != nil {
			return nil
		}
		field, _ := key.(string)
		switch field {
		case "role", "project", "messages", "inherited_messages", "inherited_messages_omitted", "inherited_anchor_truncated",
			"handoff_reports", "attachments", "bot_references", "skills", "workspace_bots", "executor_handoff",
			"artifact_rework", "coordination", "can_forward", "reply_only", "view", "turn_instructions", "proposal_heading", "reply_as", "can_ask",
			"workspace_dir", "reference_roots", "collaboration_budget", "after_sequence", "scope", "responsibility", "skill_snapshot_ids",
			"worktree", "task_artifacts", "context_state", "task_id", "task_revision", "teammates", "task_board", "reports", "work_inputs",
			"available_tools", "protected_facts", "summary", "retained", "history", "overflow", "pending", "task_dependencies",
			"prerequisite_reports", "delegation_id", "question", "followup", "previous_report", "child_reports", "title", "requirement",
			"requirement_source_id", "constraints":
		default:
			field = "other"
		}
		part := text[start : offset+int(dec.InputOffset())]
		segments = append(segments, promptSegment{field, start, len(part), traceDigest(part)})
	}
	if _, err := dec.Token(); err != nil || offset+int(dec.InputOffset()) != len(text) {
		return nil
	}
	return segments
}

func logPromptTrace(req domain.RunRequest, r domain.ExecutionReceipt, reason sessionReason, firstText *int64, elapsed time.Duration) {
	provider := req.ProviderID
	switch provider {
	case "codex", "claude", "pi", "opencode":
	default:
		provider = "other"
	}
	state := r.State
	if !scheduler.ProvenTerminal(state) {
		state = domain.RunUnknown
	}
	var applied *bool
	if r.Provider != nil {
		applied = r.Provider.PromptCacheKeyApplied
	}
	var writes *int64
	if r.Accounting != nil {
		writes = r.Accounting.CacheWriteTokens
	}
	promptTraceLog.Info("prompt_trace",
		"provider", provider, "model_hash", traceDigest(req.Model), "state", state,
		"session", traceDigest(string(req.SessionID)), "session_reason", reason, "generation", traceDigest(req.ContextGeneration),
		"native_in", traceDigest(req.NativeSessionID), "native_out", traceDigest(r.NativeSessionID),
		"resumed", req.NativeSessionID != "", "single_use", req.SingleUse,
		"cache_key", traceDigest(req.PromptCacheKey), "key_applied", applied,
		"system_bytes", len(req.SystemPrompt), "system_hash", traceDigest(req.SystemPrompt),
		"prompt_bytes", len(req.Prompt), "prompt_hash", traceDigest(req.Prompt), "segments", promptSegments(req.Prompt),
		"first_usage", r.FirstCallUsage, "usage", r.Usage, "cache_write_tokens", writes, "call_receipts", len(r.UsageCalls),
		"first_text_us", firstText, "elapsed_us", elapsed.Microseconds())
}
