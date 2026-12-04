package contextpack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	LegacySummaryVersion     int64 = 1
	StructuredSummaryVersion int64 = 2
	maxSummaryProposalBytes        = 16 << 10
	maxSummaryManifestBytes        = 96 << 10
	maxStoredSummaryBytes          = 64 << 10
	maxSummarySources              = 192
	maxSummaryStatements           = 16
	maxStatementSources            = 32
	maxRetainedSources             = 12
	maxStatementBytes              = 800
)

type SummarySnapshot struct {
	Scope             domain.Scope `json:"scope"`
	TaskID            domain.ID    `json:"task_id,omitempty"`
	TaskRevision      int64        `json:"task_revision,omitempty"`
	SessionID         domain.ID    `json:"session_id"`
	Generation        string       `json:"generation"`
	ContextRevision   string       `json:"context_revision"`
	AuthorityRevision string       `json:"authority_revision"`
	PriorAnchor       Source       `json:"prior_anchor,omitzero"`
}

type SummaryEvidence struct {
	Message      domain.Message
	TaskID       domain.ID
	TaskRevision int64
	Protected    bool
}

type SummaryBinding struct {
	Snapshot       SummarySnapshot `json:"snapshot"`
	EvidenceDigest string          `json:"evidence_digest"`
}

type SummaryRequest struct {
	binding SummaryBinding
	refs    []Source
	input   []byte
}

type modelSummarySource struct {
	Handle   string            `json:"handle"`
	Sequence int64             `json:"sequence"`
	Kind     domain.SourceKind `json:"source_kind"`
	Content  string            `json:"content"`
}

type modelSummaryInput struct {
	Schema  int64                `json:"schema"`
	Sources []modelSummarySource `json:"sources"`
}

func PrepareSummary(snapshot SummarySnapshot, evidence []SummaryEvidence) (*SummaryRequest, error) {
	if !validSummarySnapshot(snapshot) || len(evidence) == 0 || len(evidence) > maxSummarySources {
		return nil, ErrInvalid
	}
	req := &SummaryRequest{binding: SummaryBinding{Snapshot: snapshot}, refs: make([]Source, 0, len(evidence))}
	model := modelSummaryInput{Schema: StructuredSummaryVersion, Sources: make([]modelSummarySource, 0, len(evidence))}
	var previous int64
	seen := make(map[domain.ID]bool, len(evidence))
	var contentBytes int
	for i, row := range evidence {
		m := row.Message
		if row.TaskID != snapshot.TaskID || row.TaskRevision != snapshot.TaskRevision || row.Protected ||
			effectiveScope(m) != snapshot.Scope || !validSummaryID(string(m.ID)) || seen[m.ID] ||
			m.Sequence <= previous || (m.Sequence == snapshot.PriorAnchor.Sequence && m.ID != snapshot.PriorAnchor.ID) ||
			!validSummaryText(m.Content) {
			return nil, ErrInvalid
		}
		if len(m.Content) > maxSummaryManifestBytes-contentBytes {
			return nil, &BudgetError{Required: contentBytes + len(m.Content), Limit: maxSummaryManifestBytes}
		}
		previous, seen[m.ID], contentBytes = m.Sequence, true, contentBytes+len(m.Content)
		req.refs = append(req.refs, Source{Scope: snapshot.Scope, ID: m.ID, Sequence: m.Sequence})
		model.Sources = append(model.Sources, modelSummarySource{Handle: summaryHandle(i), Sequence: m.Sequence, Kind: m.SourceKind, Content: m.Content})
	}
	if previous <= snapshot.PriorAnchor.Sequence {
		return nil, ErrInvalid
	}
	var err error
	req.input, err = json.Marshal(model)
	if err != nil {
		return nil, err
	}
	if len(req.input) > maxSummaryManifestBytes {
		return nil, &BudgetError{Required: len(req.input), Limit: maxSummaryManifestBytes}
	}
	refs, err := json.Marshal(req.refs)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	_, _ = hash.Write(refs)
	_, _ = hash.Write(req.input)
	req.binding.EvidenceDigest = hex.EncodeToString(hash.Sum(nil))
	return req, nil
}

func (r *SummaryRequest) ModelInput() []byte {
	return slices.Clone(r.input)
}

func (r *SummaryRequest) BindProposal(raw []byte) (*Summary, error) {
	if r == nil || len(r.refs) == 0 {
		return nil, ErrInvalid
	}
	p, err := parseSummaryProposal(raw)
	if err != nil {
		return nil, err
	}
	binding := r.binding
	result := &Summary{
		Scope: binding.Snapshot.Scope, Version: StructuredSummaryVersion, CoverageAnchor: r.refs[len(r.refs)-1],
		Statements: make([]Statement, 0, len(p.Claims)), Binding: &binding,
	}
	for _, claim := range p.Claims {
		statement := Statement{Kind: claim.Kind, Text: claim.Text}
		for _, handle := range claim.Refs {
			source, err := r.sourceByHandle(handle)
			if err != nil {
				return nil, err
			}
			statement.Sources = append(statement.Sources, source)
		}
		result.Statements = append(result.Statements, statement)
	}
	for _, handle := range p.KeepVerbatim {
		source, err := r.sourceByHandle(handle)
		if err != nil {
			return nil, err
		}
		result.Retained = append(result.Retained, source)
	}
	slices.SortFunc(result.Retained, compareSummarySources)
	if err := validateBoundSummary(result, r); err != nil {
		return nil, err
	}
	if encoded, err := json.Marshal(result); err != nil {
		return nil, err
	} else if len(encoded) > maxStoredSummaryBytes {
		return nil, &BudgetError{Required: len(encoded), Limit: maxStoredSummaryBytes}
	}
	return result, nil
}

func VerifySummary(summary *Summary, current SummarySnapshot, evidence []SummaryEvidence) error {
	request, err := PrepareSummary(current, evidence)
	if err != nil {
		return err
	}
	return validateBoundSummary(summary, request)
}

func DecodeSummary(raw []byte) (*Summary, error) {
	if len(raw) == 0 || len(raw) > maxStoredSummaryBytes || !validateSummaryJSON(raw) {
		return nil, ErrInvalid
	}
	var out Summary
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		return nil, ErrInvalid
	}
	if out.Version == LegacySummaryVersion && out.Binding == nil && len(out.Retained) == 0 {
		return &out, nil
	}
	if out.Version != StructuredSummaryVersion || out.Binding == nil || !validSummarySnapshot(out.Binding.Snapshot) ||
		out.Scope != out.Binding.Snapshot.Scope || !validSummaryDigest(out.Binding.EvidenceDigest) ||
		out.CoverageAnchor.Scope != out.Scope || out.CoverageAnchor.Sequence <= out.Binding.Snapshot.PriorAnchor.Sequence ||
		!validSummaryID(string(out.CoverageAnchor.ID)) {
		return nil, ErrInvalid
	}
	refs := out.SourceRefs()
	if len(refs) == 0 || len(refs) > maxSummarySources {
		return nil, ErrInvalid
	}
	prior := out.Binding.Snapshot.PriorAnchor
	var previous int64
	seen := make(map[domain.ID]bool, len(refs))
	for _, ref := range refs {
		if ref.Scope != out.Scope || ref.Sequence <= previous || (ref.Sequence == prior.Sequence && ref != prior) ||
			!validSummaryID(string(ref.ID)) || seen[ref.ID] {
			return nil, ErrInvalid
		}
		previous, seen[ref.ID] = ref.Sequence, true
	}
	if err := validateBoundSummary(&out, &SummaryRequest{binding: *out.Binding, refs: refs}); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Summary) SourceRefs() []Source {
	if s == nil {
		return nil
	}
	out := slices.Clone(s.Retained)
	for _, statement := range s.Statements {
		out = append(out, statement.Sources...)
	}
	slices.SortFunc(out, compareSummarySources)
	return slices.Compact(out)
}

func compareSummarySources(a, b Source) int {
	switch {
	case a.Sequence < b.Sequence:
		return -1
	case a.Sequence > b.Sequence:
		return 1
	default:
		return strings.Compare(string(a.ID), string(b.ID))
	}
}

func summaryHandle(i int) string {
	return "s" + strconv.Itoa(i+1)
}

func (r *SummaryRequest) sourceByHandle(handle string) (Source, error) {
	if !strings.HasPrefix(handle, "s") {
		return Source{}, ErrInvalid
	}
	index, err := strconv.Atoi(handle[1:])
	if err != nil || index <= 0 || index > len(r.refs) || handle != summaryHandle(index-1) {
		return Source{}, ErrInvalid
	}
	return r.refs[index-1], nil
}

func validSummarySnapshot(s SummarySnapshot) bool {
	if !validSummaryID(string(s.Scope.ProjectID)) || !validSummaryID(string(s.Scope.ChannelID)) ||
		!validSummaryID(string(s.Scope.ThreadID)) || !validSummaryID(string(s.SessionID)) ||
		!validSummaryID(s.Generation) || !validSummaryID(s.ContextRevision) || !validSummaryID(s.AuthorityRevision) ||
		(s.TaskID == "") != (s.TaskRevision == 0) || s.TaskRevision < 0 ||
		(s.TaskID != "" && !validSummaryID(string(s.TaskID))) {
		return false
	}
	return s.PriorAnchor == (Source{}) || (s.PriorAnchor.Scope == s.Scope &&
		validSummaryID(string(s.PriorAnchor.ID)) && s.PriorAnchor.Sequence > 0)
}

func validSummaryID(value string) bool {
	return len(value) <= 512 && validSummaryText(value)
}

func validSummaryText(text string) bool {
	return utf8.ValidString(text) && strings.TrimSpace(text) != "" && !strings.ContainsRune(text, 0)
}

func validSummaryDigest(digest string) bool {
	if len(digest) != sha256.Size*2 || digest != strings.ToLower(digest) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func validateBoundSummary(summary *Summary, r *SummaryRequest) error {
	if summary == nil || summary.Version != StructuredSummaryVersion || summary.Binding == nil ||
		*summary.Binding != r.binding || summary.Scope != r.binding.Snapshot.Scope ||
		summary.CoverageAnchor != r.refs[len(r.refs)-1] ||
		len(summary.Statements) == 0 || len(summary.Statements) > maxSummaryStatements ||
		len(summary.Retained) > maxRetainedSources {
		return ErrInvalid
	}
	refs := make(map[Source]bool, len(r.refs))
	for _, ref := range r.refs {
		refs[ref] = false
	}
	for _, statement := range summary.Statements {
		if !validStructuredClaim(statement.Kind, statement.Text) || len(statement.Sources) == 0 || len(statement.Sources) > maxStatementSources {
			return ErrInvalid
		}
		if err := markSummaryRefs(refs, statement.Sources, false); err != nil {
			return err
		}
	}
	if err := markSummaryRefs(refs, summary.Retained, true); err != nil {
		return err
	}
	for _, seen := range refs {
		if !seen {
			return fmt.Errorf("%w：摘要缺少已授权来源", ErrInvalid)
		}
	}
	return nil
}

func markSummaryRefs(refs map[Source]bool, sources []Source, disjoint bool) error {
	var previous int64
	for _, source := range sources {
		seen, ok := refs[source]
		if !ok || source.Sequence <= previous || (disjoint && seen) {
			return ErrInvalid
		}
		previous, refs[source] = source.Sequence, true
	}
	return nil
}
