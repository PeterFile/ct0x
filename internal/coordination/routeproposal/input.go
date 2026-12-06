package routeproposal

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	MaxMessageBytes      = 8 * 1024
	MaxQuoteBytes        = 2 * 1024
	MaxInputBytes        = 24 * 1024
	MaxTopicCandidates   = 12
	MaxSpeakerCandidates = 12
	MaxRootCandidates    = 8
	maxSpeakerRefs       = 6
	maxTitleRunes        = 120
	maxGoalRunes         = 400
	maxClarifyRunes      = 200
)

type Input struct {
	Message       string
	Project       Project
	Quote         *Quote
	Topics        []TopicCandidate
	Speakers      []SpeakerCandidate
	Roots         []RootCandidate
	TextSources   []TextSourceCandidate
	RecentContext []ContextCandidate
}

type Project struct {
	Name             string `json:"name"`
	DefaultRootLabel string `json:"default_root_label,omitempty"`
}

type Quote struct {
	ThreadID domain.ID `json:"-"`
	Message  string
}

type TopicCandidate struct {
	ID    domain.ID `json:"-"`
	Title string
	Goal  string
}

type SpeakerCandidate struct {
	ID   domain.ID `json:"-"`
	Kind SpeakerKind
	Name string
	Role string
}

type RootCandidate struct {
	ID    domain.ID `json:"-"`
	Label string
}

type TextSourceCandidate struct {
	ID   domain.ID `json:"-"`
	Text string
}

type ContextCandidate struct {
	TopicID domain.ID
	Kind    domain.SourceKind
	Text    string
}

type Request struct {
	prompt   string
	topics   map[string]domain.ID
	speakers map[string]Speaker
	roots    map[string]domain.ID
	sources  map[string]TextSourceCandidate
}

type routeInput struct {
	Topics            []topicInput      `json:"visible_topics"`
	Speakers          []speakerInput    `json:"visible_speakers"`
	Message           string            `json:"message"`
	CurrentMessageRef string            `json:"current_message_ref"`
	Quote             *quoteInput       `json:"quoted_in_reply,omitempty"`
	Project           Project           `json:"current_project"`
	Roots             []rootInput       `json:"visible_root_candidates"`
	TextSources       []textSourceInput `json:"text_sources"`
	RecentContext     []contextInput    `json:"recent_context,omitempty"`
}

type topicInput struct {
	Ref   string `json:"ref"`
	Title string `json:"title"`
	Goal  string `json:"goal"`
}

type speakerInput struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type quoteInput struct {
	TopicRef string `json:"topic_ref,omitempty"`
	Message  string `json:"message"`
}

type rootInput struct {
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

type textSourceInput struct {
	Ref  string `json:"ref"`
	Text string `json:"text"`
}

type contextInput struct {
	TopicRef string `json:"topic_ref,omitempty"`
	Author   string `json:"author"`
	Text     string `json:"text"`
}

func Build(in Input) (Request, error) {
	if len(in.Message) > MaxMessageBytes || len(in.Topics) > MaxTopicCandidates ||
		len(in.Speakers) > MaxSpeakerCandidates || len(in.Roots) > MaxRootCandidates ||
		(in.Quote != nil && len(in.Quote.Message) > MaxQuoteBytes) {
		return Request{}, ErrInputTooLarge
	}
	if !utf8.ValidString(in.Message) || strings.TrimSpace(in.Message) == "" ||
		!validLabel(in.Project.Name, true, maxTitleRunes) || !validLabel(in.Project.DefaultRootLabel, false, maxTitleRunes) {
		return Request{}, ErrInvalidInput
	}
	request := Request{
		topics:   make(map[string]domain.ID, len(in.Topics)),
		speakers: make(map[string]Speaker, len(in.Speakers)),
		roots:    make(map[string]domain.ID, len(in.Roots)),
		sources:  make(map[string]TextSourceCandidate, len(in.TextSources)+1),
	}
	request.sources[currentMessageRef] = TextSourceCandidate{Text: in.Message}
	payload := routeInput{
		Message:           in.Message,
		CurrentMessageRef: currentMessageRef,
		Project:           in.Project,
		Topics:            make([]topicInput, 0, len(in.Topics)),
		Speakers:          make([]speakerInput, 0, len(in.Speakers)),
		Roots:             make([]rootInput, 0, len(in.Roots)),
		TextSources:       make([]textSourceInput, 0, len(in.TextSources)),
	}
	seenTopics := make(map[domain.ID]string, len(in.Topics))
	for i, topic := range in.Topics {
		if !validID(topic.ID) || seenTopics[topic.ID] != "" ||
			!validLabel(topic.Title, true, maxTitleRunes) || !validLabel(topic.Goal, false, maxGoalRunes) {
			return Request{}, fmt.Errorf("%w，话题候选无效或重复", ErrInvalidInput)
		}
		ref := "T" + strconv.Itoa(i+1)
		seenTopics[topic.ID], request.topics[ref] = ref, topic.ID
		payload.Topics = append(payload.Topics, topicInput{Ref: ref, Title: topic.Title, Goal: topic.Goal})
	}
	if in.Quote != nil {
		if !utf8.ValidString(in.Quote.Message) || strings.TrimSpace(in.Quote.Message) == "" {
			return Request{}, fmt.Errorf("%w，引用消息无效", ErrInvalidInput)
		}
		ref := seenTopics[in.Quote.ThreadID]
		if in.Quote.ThreadID != "" && ref == "" {
			return Request{}, fmt.Errorf("%w，引用话题不在候选中", ErrInvalidInput)
		}
		payload.Quote = &quoteInput{TopicRef: ref, Message: in.Quote.Message}
	}
	seenSpeakers := make(map[Speaker]struct{}, len(in.Speakers))
	for i, candidate := range in.Speakers {
		speaker := Speaker{ID: candidate.ID, Kind: candidate.Kind}
		_, duplicate := seenSpeakers[speaker]
		if !validID(speaker.ID) || duplicate || (speaker.Kind != MemberSpeaker && speaker.Kind != ProfileSpeaker) ||
			!validLabel(candidate.Name, true, maxTitleRunes) || !validLabel(candidate.Role, false, maxTitleRunes) {
			return Request{}, fmt.Errorf("%w，发言候选无效或重复", ErrInvalidInput)
		}
		ref := "S" + strconv.Itoa(i+1)
		seenSpeakers[speaker], request.speakers[ref] = struct{}{}, speaker
		payload.Speakers = append(payload.Speakers, speakerInput{Ref: ref, Name: candidate.Name, Role: candidate.Role})
	}
	seenRoots := make(map[domain.ID]struct{}, len(in.Roots))
	for i, root := range in.Roots {
		_, duplicate := seenRoots[root.ID]
		if !validID(root.ID) || duplicate || !validLabel(root.Label, true, maxTitleRunes) {
			return Request{}, fmt.Errorf("%w，目录候选无效或重复", ErrInvalidInput)
		}
		ref := "R" + strconv.Itoa(i+1)
		seenRoots[root.ID], request.roots[ref] = struct{}{}, root.ID
		payload.Roots = append(payload.Roots, rootInput{Ref: ref, Label: root.Label})
	}
	seenSources := make(map[domain.ID]bool, len(in.TextSources))
	for i, source := range in.TextSources {
		if !validID(source.ID) || seenSources[source.ID] || !utf8.ValidString(source.Text) || strings.TrimSpace(source.Text) == "" {
			return Request{}, fmt.Errorf("%w，原文候选无效或重复", ErrInvalidInput)
		}
		ref := historyReference(i + 1)
		seenSources[source.ID], request.sources[ref] = true, source
		payload.TextSources = append(payload.TextSources, textSourceInput{Ref: ref, Text: source.Text})
	}

	for _, entry := range in.RecentContext {
		ref := seenTopics[entry.TopicID]
		if (entry.TopicID != "" && ref == "") || !utf8.ValidString(entry.Text) || strings.TrimSpace(entry.Text) == "" {
			return Request{}, fmt.Errorf("%w，近期对话上下文无效", ErrInvalidInput)
		}
		var author string
		switch entry.Kind {
		case domain.SourceUser:
			author = "local_user"
		case domain.SourceMember:
			author = "member"
		default:
			return Request{}, fmt.Errorf("%w，近期对话来源无效", ErrInvalidInput)
		}
		payload.RecentContext = append(payload.RecentContext, contextInput{TopicRef: ref, Author: author, Text: entry.Text})
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return Request{}, err
	}
	if len(raw) > MaxInputBytes {
		return Request{}, ErrInputTooLarge
	}
	request.prompt = string(raw)
	return request, nil
}

func (r Request) Prompt() string {
	return r.prompt
}

func (r Request) EstimatedInputTokens() int {
	var ascii, unicode int
	for _, ch := range r.prompt {
		if ch < utf8.RuneSelf {
			ascii++
		} else {
			unicode++
		}
	}
	return (ascii+2)/3 + 2*unicode
}

func historyReference(number int) string {
	return "U" + strconv.Itoa(number)
}

func validLabel(value string, required bool, maxRunes int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= maxRunes &&
		(!required || strings.TrimSpace(value) != "")
}

func validID(id domain.ID) bool {
	value := string(id)
	return len(value) <= 128 && utf8.ValidString(value) && strings.TrimSpace(value) == value && value != ""
}
