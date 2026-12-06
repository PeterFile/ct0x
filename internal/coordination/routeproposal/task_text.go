package routeproposal

import (
	"errors"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const (
	MaxCriterionBytes = 1024
	currentMessageRef = "U0"
)

type AcceptanceCriterion struct {
	MessageID domain.ID
	Quote     string
}

func CanProposeCriterion(intent Intent) bool {
	switch intent {
	case Discuss, DiscussOnly, RequestWork, BeginWork, AddConstraint:
		return true
	default:
		return false
	}
}

func CriterionMatchesSource(quote, source string) bool {
	return len(quote) <= MaxCriterionBytes && utf8.ValidString(quote) &&
		strings.TrimSpace(quote) != "" && strings.Contains(source, quote)
}

func (r Request) decodeObjective(raw []byte, intent Intent) (domain.ID, error) {
	if jsonNull(raw) {
		return "", nil
	}
	ref, err := jsonText(raw, len(historyReference(len(r.sources))))
	source := r.sources[ref]
	if intent != BeginWork || err != nil || source.ID == "" {
		return "", errors.New("只有开始工作能引用本次可见的历史目标原话")
	}
	return source.ID, nil
}

func (r Request) decodeCriterion(raw []byte, intent Intent) (*AcceptanceCriterion, error) {
	if jsonNull(raw) {
		return nil, nil
	}
	if !CanProposeCriterion(intent) {
		return nil, errors.New("此意图不能附带验收条件")
	}
	fields, err := exactObject(raw, "source_ref", "quote")
	if err != nil {
		return nil, err
	}
	ref, err := jsonText(fields["source_ref"], len(historyReference(len(r.sources))))
	source, known := r.sources[ref]
	if err != nil || !known {
		return nil, errors.New("验收条件须引用本次可见的用户原话")
	}
	quote, err := jsonText(fields["quote"], MaxCriterionBytes)
	if err != nil || !CriterionMatchesSource(quote, source.Text) {
		return nil, errors.New("验收条件须是有界的逐字原文引用")
	}
	return &AcceptanceCriterion{MessageID: source.ID, Quote: quote}, nil
}
