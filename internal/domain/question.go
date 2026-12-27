package domain

type QuestionKind string

const (
	QuestionYesNo    QuestionKind = "yes_no"
	QuestionSingle   QuestionKind = "single"
	QuestionMultiple QuestionKind = "multiple"
)

type QuestionItem struct {
	ID      ID               `json:"id"`
	Text    string           `json:"text"`
	Kind    QuestionKind     `json:"kind"`
	Options []QuestionOption `json:"options"`
}

type QuestionOption struct {
	ID                ID     `json:"id"`
	Label             string `json:"label"`
	Impact            string `json:"impact,omitempty"`
	RecommendedReason string `json:"recommended_reason,omitempty"`
}

type QuestionAnswer struct {
	QuestionID ID     `json:"question_id"`
	OptionIDs  []ID   `json:"option_ids,omitempty"`
	Text       string `json:"text,omitempty"`
}

type ChatAnswerSource struct {
	SubareaID ID `json:"subarea_id,omitempty"`
	Scope
	MessageID ID `json:"message_id"`
}

const DirectQuestionPrefix = "dq_"

type DirectAnswerSource struct {
	DirectChatID ID `json:"direct_chat_id"`
	MessageID    ID `json:"message_id"`
}
