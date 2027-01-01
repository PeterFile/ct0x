package contextpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type Source struct {
	Scope    domain.Scope `json:"scope"`
	ID       domain.ID    `json:"id"`
	Sequence int64        `json:"sequence"`
}

type Statement struct {
	Kind    string   `json:"kind"`
	Text    string   `json:"text"`
	Sources []Source `json:"sources"`
}

type Summary struct {
	Scope          domain.Scope    `json:"scope"`
	Version        int64           `json:"version"`
	CoverageAnchor Source          `json:"coverage_anchor"`
	Statements     []Statement     `json:"statements"`
	Binding        *SummaryBinding `json:"binding,omitempty"`
	Retained       []Source        `json:"retained,omitempty"`
}

func Summarize(scope domain.Scope, prior *Summary, messages []domain.Message) (Summary, error) {
	summary := Summary{Scope: scope, Version: LegacySummaryVersion, Statements: []Statement{}}
	if len(messages) == 0 {
		return summary, ErrInvalid
	}
	if prior != nil {
		if prior.Version != LegacySummaryVersion || prior.Binding != nil || len(prior.Retained) != 0 {
			return summary, ErrInvalid
		}
		summary = *prior
		summary.Statements = slices.Clone(prior.Statements)
	}
	for _, m := range messages {
		if m.Scope != scope || m.ID == "" || m.Sequence <= summary.CoverageAnchor.Sequence {
			return summary, ErrInvalid
		}
		source := Source{Scope: scope, ID: m.ID, Sequence: m.Sequence}
		summary.CoverageAnchor = source
		text := "历史消息原文见来源"
		excerpt := strings.TrimSpace(m.Content)
		if validText(excerpt) {
			const maxExcerptBytes = 256
			if len(excerpt) > maxExcerptBytes {
				cut := maxExcerptBytes
				for !utf8.RuneStart(excerpt[cut]) {
					cut--
				}
				excerpt = excerpt[:cut] + "…"
			}
			text = "历史消息摘录：" + excerpt
		}
		summary.Statements = append(summary.Statements, Statement{Kind: "observation", Text: text, Sources: []Source{source}})
	}
	const maxSummaryBytes = 16 << 10
	data, err := json.Marshal(summary)
	if err != nil {
		return summary, err
	}
	size := len(data)
	for size > maxSummaryBytes && len(summary.Statements) > 1 {
		statement, _ := json.Marshal(summary.Statements[0])
		size -= len(statement) + 1
		summary.Statements = summary.Statements[1:]
	}
	if size > maxSummaryBytes {
		return summary, &BudgetError{Required: size, Limit: maxSummaryBytes}
	}
	return summary, nil
}

type RepositoryTarget struct {
	ID         domain.ID `json:"id"`
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	BaseCommit string    `json:"base_commit"`
}

type WorktreeTarget struct {
	Repositories []RepositoryTarget `json:"repositories,omitempty"`
	Path         string             `json:"path"`
	Instruction  string             `json:"instruction"`
}

type Teammate struct {
	ID         domain.ID            `json:"id"`
	Name       string               `json:"name"`
	Role       string               `json:"role"`
	Discussion *DiscussionCandidate `json:"discussion,omitempty"`
}

type DiscussionCandidate struct {
	Available  bool        `json:"available"`
	Skills     []string    `json:"skills,omitempty"`
	LatestPost *PublicPost `json:"latest_post,omitempty"`
}

type PublicPost struct {
	ID      domain.ID `json:"id"`
	At      time.Time `json:"at"`
	Excerpt string    `json:"excerpt"`
}

type ReviewCopy struct {
	AttemptID  domain.ID       `json:"attempt_id"`
	Path       string          `json:"path,omitempty"`
	BaseCommit string          `json:"base_commit,omitempty"`
	State      domain.RunState `json:"state"`
}

type DelegationSummary struct {
	Pending int `json:"pending,omitempty"`
	Failed  int `json:"failed,omitempty"`
	Unknown int `json:"unknown,omitempty"`
}

type TaskCard struct {
	PauseState      domain.TaskPauseState `json:"pause_state,omitempty"`
	ReviewCopy      *ReviewCopy           `json:"review_copy,omitempty"`
	ResultMessageID domain.ID             `json:"result_message_id,omitempty"`
	ID              domain.ID             `json:"id"`
	Title           string                `json:"title"`
	Status          domain.TaskStatus     `json:"status"`
	OwnerID         domain.ID             `json:"owner_id,omitempty"`
	Team            []Teammate            `json:"team,omitempty"`
	Delegations     *DelegationSummary    `json:"delegations,omitempty"`
}

type ChangedFile struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Type      string `json:"type"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type HistoryMessage struct {
	domain.Message
	ExcerptOnly  bool          `json:"excerpt_only,omitempty"`
	ChangedFiles []ChangedFile `json:"changed_files,omitempty"`
}

type Report struct {
	AssignmentID domain.ID `json:"assignment_id"`
	DelegationID domain.ID `json:"delegation_id,omitempty"`
	ID           domain.ID `json:"id"`
	MemberID     domain.ID `json:"member_id"`
	Text         string    `json:"text"`
}

type ExecutorHandoff struct {
	ExecutorProgress
	AttemptID domain.ID          `json:"attempt_id"`
	Earlier   []ExecutorProgress `json:"earlier,omitempty"`
}

type ExecutorProgress struct {
	TurnID  domain.ID                 `json:"turn_id"`
	State   domain.RunState           `json:"state"`
	Result  string                    `json:"result,omitempty"`
	Tools   []domain.LiveToolActivity `json:"tools,omitempty"`
	Cropped bool                      `json:"cropped,omitempty"`
}

type WorkInput struct {
	ID              domain.ID `json:"id"`
	SourceMessageID domain.ID `json:"source_message_id"`
}

type BotReference struct {
	Kind    domain.BotDocumentKind `json:"kind"`
	Content string                 `json:"content"`
}

type CollaborationBudget struct {
	Instruction              string `json:"instruction"`
	NewTurnsLeft             int    `json:"new_turns_left"`
	SharedRuntimeSecondsLeft int64  `json:"shared_runtime_seconds_left"`
	DirectedWakeupsLeft      int    `json:"directed_wakeups_left"`
	DiscussionHopsLeft       *int   `json:"discussion_hops_left,omitempty"`
	TaskDelegationsLeft      *int   `json:"task_delegations_left,omitempty"`
	DelegationDepthLeft      *int   `json:"delegation_depth_left,omitempty"`
}

type TurnControls struct {
	ArtifactRework   json.RawMessage `json:"artifact_rework,omitempty"`
	Coordination     bool            `json:"coordination,omitempty"`
	CanForward       bool            `json:"can_forward,omitempty"`
	ReplyOnly        bool            `json:"reply_only,omitempty"`
	View             string          `json:"view,omitempty"`
	TurnInstructions string          `json:"turn_instructions,omitempty"`
	ProposalHeading  string          `json:"proposal_heading,omitempty"`
	ReplyAs          string          `json:"reply_as,omitempty"`
	CanAsk           bool            `json:"can_ask"`
}

type Input struct {
	ExecutorHandoff *ExecutorHandoff
	TurnControls
	WorkspaceDir     string
	ReferenceRoots   map[domain.ID]string
	Collaboration    *CollaborationBudget
	SubareaID        domain.ID
	RecentChat       bool
	Scope            domain.Scope
	Responsibility   string
	SkillIDs         []domain.ID
	BotReferences    []BotReference
	WorkspaceBots    []domain.BotRosterEntry
	Worktree         *WorktreeTarget
	TaskArtifacts    *domain.TaskArtifactSpace
	TaskID           domain.ID
	TaskRevision     int64
	Facts            []domain.ContextFact
	Teammates        []Teammate
	TaskTeam         []Teammate
	TaskDependencies []domain.TaskDependencyResult
	TaskBoard        []TaskCard
	Reports          []Report
	WorkInputs       []WorkInput
	AvailableTools   []domain.ToolName
	History, Pending []domain.Message
	MessageChanges   map[domain.ID][]ChangedFile
	SummaryEvidence  []domain.Message
	Summary          *Summary
	SummarySnapshot  *SummarySnapshot
	SummaryManifest  []SummaryEvidence
	ProtectedFacts   []ProtectedFact
	Experience       []domain.ProjectExperience
	AfterSequence    int64
	MaxBytes         int

	SharedExperienceID domain.ID
}

var ErrInvalid = errors.New("上下文输入无效")

type BudgetError struct {
	Required int
	Limit    int
}

func (e *BudgetError) Error() string {
	return fmt.Sprintf("上下文预算不足：需要 %d 字节，上限 %d 字节", e.Required, e.Limit)
}

type experienceReference struct {
	ID        domain.ID  `json:"id"`
	SourceID  string     `json:"source_id"`
	RetiredAt *time.Time `json:"retired_at,omitempty"`
	*domain.ExperienceInput
	Retirement *domain.RetireExperienceInput `json:"retirement,omitempty"`
}

type contextState struct {
	Facts      []domain.ContextFact  `json:"facts"`
	Experience []experienceReference `json:"experience,omitempty"`
}

type packet struct {
	ExecutorHandoff *ExecutorHandoff `json:"executor_handoff,omitempty"`
	TurnControls
	WorkspaceDir   string                    `json:"workspace_dir,omitempty"`
	ReferenceRoots map[domain.ID]string      `json:"reference_roots,omitempty"`
	Collaboration  *CollaborationBudget      `json:"collaboration_budget,omitempty"`
	AfterSequence  int64                     `json:"after_sequence,omitempty"`
	Scope          domain.Scope              `json:"scope"`
	Responsibility string                    `json:"responsibility,omitempty"`
	SkillIDs       []domain.ID               `json:"skill_snapshot_ids,omitempty"`
	BotReferences  []BotReference            `json:"bot_references,omitempty"`
	WorkspaceBots  []domain.BotRosterEntry   `json:"workspace_bots,omitempty"`
	Worktree       *WorktreeTarget           `json:"worktree,omitempty"`
	TaskArtifacts  *domain.TaskArtifactSpace `json:"task_artifacts,omitempty"`
	State          *contextState             `json:"context_state,omitempty"`
	TaskID         domain.ID                 `json:"task_id,omitempty"`
	TaskRevision   int64                     `json:"task_revision,omitempty"`
	Teammates      []Teammate                `json:"teammates,omitempty"`
	TaskBoard      []TaskCard                `json:"task_board,omitempty"`
	Reports        []Report                  `json:"reports,omitempty"`
	WorkInputs     []WorkInput               `json:"work_inputs,omitempty"`
	AvailableTools []domain.ToolName         `json:"available_tools,omitempty"`
	ProtectedFacts []ProtectedFact           `json:"protected_facts,omitempty"`
	Summary        *Summary                  `json:"summary,omitempty"`
	Retained       []domain.Message          `json:"retained,omitempty"`
	History        []HistoryMessage          `json:"history"`
	Overflow       []Source                  `json:"overflow"`
	Pending        []domain.Message          `json:"pending"`

	TaskDependencies []domain.TaskDependencyResult `json:"task_dependencies,omitempty"`
}

func MarshalPrompt(v any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func FitBotRoster(entries []domain.BotRosterEntry, budget int) ([]domain.BotRosterEntry, int) {
	budget = min(budget, 8<<10)
	size := 0
	for i, entry := range entries {
		data, _ := MarshalPrompt(entry)
		extra := len(data) + 1
		if i == 0 {
			extra = len(data) + len(`,"workspace_bots":[]`)
		}
		if extra > budget-size {
			return entries[:i], size
		}
		size += extra
	}
	return entries, size
}

func promptMessage(m domain.Message) domain.Message {
	if m.Route != nil && len(m.Route.DeliveryOutcomes) > 0 {
		route := *m.Route
		route.DeliveryOutcomes = nil
		m.Route = &route
	}
	return m
}

func Build(in Input) ([]byte, error) {
	if in.Scope.ProjectID == "" || in.Scope.ChannelID == "" ||
		in.MaxBytes < 0 || in.AfterSequence < 0 || (in.TaskID == "") != (in.TaskRevision == 0) || in.TaskRevision < 0 {
		return nil, ErrInvalid
	}
	p := packet{TurnControls: in.TurnControls, WorkspaceDir: in.WorkspaceDir, ReferenceRoots: in.ReferenceRoots, Scope: in.Scope,
		AfterSequence: in.AfterSequence, TaskID: in.TaskID, TaskRevision: in.TaskRevision,
		Collaboration: in.Collaboration, TaskArtifacts: in.TaskArtifacts,
		History: []HistoryMessage{}, Overflow: []Source{}, Pending: []domain.Message{}}
	if in.TaskID == "" {
		p.Teammates, p.TaskBoard = in.Teammates, in.TaskBoard
	} else {
		p.TaskDependencies = in.TaskDependencies
		p.Reports, p.WorkInputs, p.Teammates = in.Reports, in.WorkInputs, in.TaskTeam
		p.ExecutorHandoff = in.ExecutorHandoff
	}
	p.AvailableTools = in.AvailableTools
	protected, err := selectProtectedFacts(in)
	if err != nil {
		return nil, err
	}
	p.ProtectedFacts = protected
	var covered int64
	var summarized map[Source]bool
	var retained []domain.Message
	if in.AfterSequence == 0 {
		if !validText(in.Responsibility) {
			return nil, ErrInvalid
		}
		for _, id := range in.SkillIDs {
			if !validText(string(id)) {
				return nil, ErrInvalid
			}
		}
		p.Responsibility, p.SkillIDs, p.Worktree = in.Responsibility, in.SkillIDs, in.Worktree
		p.State = &contextState{Facts: []domain.ContextFact{}}
		for _, f := range in.Facts {
			if f.Scope != in.Scope || f.TaskID != in.TaskID || f.TaskRevision != in.TaskRevision {
				continue
			}
			switch f.Kind {
			case domain.FactGoal, domain.FactConstraint, domain.FactDecision, domain.FactPlan:
			default:
				return nil, ErrInvalid
			}
			if f.Revision <= 0 || f.SourceSequence <= 0 || !validText(f.Content) ||
				(f.CoveredThroughMessageID == "") != (f.CoveredThroughSequence == 0) || f.CoveredThroughSequence < 0 {
				return nil, ErrInvalid
			}
			p.State.Facts = append(p.State.Facts, f)
			covered = max(covered, f.CoveredThroughSequence)
		}
		for _, experience := range in.Experience {
			shared := in.SharedExperienceID != "" && experience.ID == in.SharedExperienceID
			inLane := in.TaskID == "" && (shared || experience.RetiredAt == nil) || in.TaskID != "" && experience.TaskID == in.TaskID
			if experience.ProjectID == in.Scope.ProjectID && experience.ChannelID == in.Scope.ChannelID && inLane {
				ref := experienceReference{ID: experience.ID, SourceID: "experience:" + string(experience.ID), RetiredAt: experience.RetiredAt}
				if shared || in.TaskID != "" {
					ref.ExperienceInput = &experience.ExperienceInput
					ref.Retirement = experience.Retirement
				}
				p.State.Experience = append(p.State.Experience, ref)
			}
		}
		if in.Summary != nil {
			p.Summary, summarized, retained, err = summaryForPacket(in)
			if err != nil {
				return nil, err
			}
		}
	}
	history := make([]HistoryMessage, 0, len(in.History))
	ids := make(map[domain.ID]bool)
	sequences := make(map[int64]bool)
	for i, messages := range [][]domain.Message{in.History, in.Pending} {
		var previous int64
		for _, m := range messages {
			if m.Scope != in.Scope || (in.TaskID == "" && m.SubareaID != in.SubareaID) {
				continue
			}
			if m.Sequence <= previous || m.ID == "" || ids[m.ID] || sequences[m.Sequence] ||
				!utf8.ValidString(m.Content) || !utf8.ValidString(m.QuoteExcerpt) ||
				(m.ReplyToMessageID == "" && (m.QuoteExcerpt != "" || m.QuotedSourceKind != "")) {
				return nil, ErrInvalid
			}
			previous, ids[m.ID], sequences[m.Sequence] = m.Sequence, true, true
			m = promptMessage(m)
			if i == 1 {
				p.Pending = append(p.Pending, m)
			} else if (in.TaskID != "" || m.Sequence > max(covered, in.AfterSequence)) &&
				!summarized[Source{Scope: in.Scope, ID: m.ID, Sequence: m.Sequence}] {
				entry := HistoryMessage{Message: m}
				if files := in.MessageChanges[m.ID]; len(files) > 0 {
					entry.ChangedFiles = slices.Clone(files)
				}
				if in.TaskID == "" && m.SourceKind == domain.SourceMember && len(m.Content) > 512 && !slices.ContainsFunc(in.Pending, func(trigger domain.Message) bool { return trigger.ReplyToMessageID == m.ID }) {
					end := 144
					for !utf8.RuneStart(m.Content[end]) {
						end--
					}
					entry.Content = m.Content[:end] + "…"
					entry.ExcerptOnly = true
				}
				history = append(history, entry)
			}
		}
	}
	for _, message := range retained {
		if !slices.ContainsFunc(p.Pending, func(pending domain.Message) bool { return pending.ID == message.ID }) {
			p.Retained = append(p.Retained, promptMessage(message))
		}
	}
	minimal, err := MarshalPrompt(p)
	if len(minimal) > in.MaxBytes && p.TaskArtifacts != nil && len(p.TaskArtifacts.Files) > 0 {
		compact := *p.TaskArtifacts
		compact.Files = nil
		p.TaskArtifacts = &compact
		minimal, err = MarshalPrompt(p)
	}
	if len(minimal) > in.MaxBytes && p.WorkspaceDir != "" {
		p.WorkspaceDir = ""
		minimal, err = MarshalPrompt(p)
	}
	if len(minimal) > in.MaxBytes && p.Collaboration != nil {
		p.Collaboration = nil
		minimal, err = MarshalPrompt(p)
	}
	if len(minimal) > in.MaxBytes && slices.ContainsFunc(p.Teammates, func(card Teammate) bool { return card.Discussion != nil }) {
		p.Teammates = slices.Clone(p.Teammates)
		for i := range p.Teammates {
			p.Teammates[i].Discussion = nil
		}
		minimal, err = MarshalPrompt(p)
	}
	if len(minimal) > in.MaxBytes && p.State != nil && len(p.State.Experience) != 0 {
		for i := range p.State.Experience {
			p.State.Experience[i].ExperienceInput = nil
			p.State.Experience[i].Retirement = nil
		}
		minimal, err = MarshalPrompt(p)
		if len(minimal) > in.MaxBytes {
			p.State.Experience = slices.DeleteFunc(p.State.Experience, func(ref experienceReference) bool { return ref.ID != in.SharedExperienceID })
			minimal, err = MarshalPrompt(p)
		}
	}
	if err != nil {
		return nil, err
	}
	size := len(minimal)
	if size > in.MaxBytes {
		return nil, &BudgetError{Required: size, Limit: in.MaxBytes}
	}
	var refs []Source
	var refSizes []int
	for i := len(history) - 1; i >= 0; i-- {
		ref := Source{Scope: in.Scope, ID: history[i].ID, Sequence: history[i].Sequence}
		data, _ := MarshalPrompt(ref)
		extra := len(data)
		if len(refs) > 0 {
			extra++
		}
		if extra > in.MaxBytes-size {
			break
		}
		size += extra
		refs, refSizes = append(refs, ref), append(refSizes, len(data))
	}
	for _, ref := range in.BotReferences {
		if len(ref.Content) > in.MaxBytes-size || !validText(ref.Content) {
			continue
		}
		data, _ := MarshalPrompt(ref)
		extra := len(data) + 1
		if len(p.BotReferences) == 0 {
			extra = len(data) + len(`,"bot_references":[]`)
		}
		if extra <= in.MaxBytes-size {
			size += extra
			p.BotReferences = append(p.BotReferences, ref)
		}
	}
	var rosterBytes int
	p.WorkspaceBots, rosterBytes = FitBotRoster(in.WorkspaceBots, in.MaxBytes-size)
	size += rosterBytes
	cut := len(history)
	for j, refSize := range refSizes {
		data, _ := MarshalPrompt(history[cut-1])
		extra := len(data) - refSize
		if j == 0 {
			extra--
		}
		if j == len(refSizes)-1 {
			extra++
		}
		if extra > in.MaxBytes-size {
			break
		}
		size, cut = size+extra, cut-1
	}
	p.History = history[cut:]
	for i := len(refs) - 1; i >= len(history)-cut; i-- {
		p.Overflow = append(p.Overflow, refs[i])
	}
	return MarshalPrompt(p)
}

func validText(text string) bool {
	return utf8.ValidString(text) && strings.TrimSpace(text) != ""
}

func validatedSummarySources(in Input) map[Source]bool {
	summary := in.Summary
	sources := make(map[Source]bool)
	for _, messages := range [][]domain.Message{in.History, in.Pending, in.SummaryEvidence} {
		for _, m := range messages {
			if scope := m.Scope; scope == in.Scope && m.ID != "" && m.Sequence > 0 {
				sources[Source{Scope: scope, ID: m.ID, Sequence: m.Sequence}] = true
			}
		}
	}
	if summary.Scope != in.Scope || summary.Version != LegacySummaryVersion || summary.Binding != nil ||
		len(summary.Retained) != 0 || !sources[summary.CoverageAnchor] {
		return nil
	}
	summarized := make(map[Source]bool)
	for _, statement := range summary.Statements {
		switch statement.Kind {
		case "observation", "suggestion", "dispute":
		default:
			return nil
		}
		if !validText(statement.Text) || len(statement.Sources) == 0 {
			return nil
		}
		var previous int64
		for _, source := range statement.Sources {
			if !sources[source] || source.Sequence <= previous || source.Sequence > summary.CoverageAnchor.Sequence ||
				(source.Sequence == summary.CoverageAnchor.Sequence && source != summary.CoverageAnchor) {
				return nil
			}
			previous = source.Sequence
			summarized[source] = true
		}
	}
	return summarized
}
