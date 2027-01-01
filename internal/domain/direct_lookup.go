package domain

type DirectLookupState string

const (
	LookupFound     DirectLookupState = "found"
	LookupMissing   DirectLookupState = "missing"
	LookupAmbiguous DirectLookupState = "ambiguous"
	LookupChanged   DirectLookupState = "changed"
)

type DirectLookup struct {
	ChatID     ID                `json:"chat_id"`
	MessageID  ID                `json:"message_id"`
	State      DirectLookupState `json:"state"`
	Name       string            `json:"name"`
	BotID      ID                `json:"bot_id,omitempty"`
	PublicRole string            `json:"public_role,omitempty"`
}
