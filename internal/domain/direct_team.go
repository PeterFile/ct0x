package domain

import "time"

type DirectInputOrigin string

const (
	DirectLocalInput      DirectInputOrigin = "local"
	DirectRemoteInput     DirectInputOrigin = "remote"
	DirectScheduledInput  DirectInputOrigin = "scheduled"
	DirectUnverifiedInput DirectInputOrigin = "unverified"
)

type DirectTeamState string

const (
	DirectTeamPending   DirectTeamState = "pending"
	DirectTeamCreated   DirectTeamState = "created"
	DirectTeamDismissed DirectTeamState = "dismissed"
	DirectTeamExpired   DirectTeamState = "expired"
)

type PlannedBot struct {
	BotID  ID        `json:"bot_id,omitempty"`
	Name   string    `json:"name"`
	Role   string    `json:"role"`
	Avatar BotAvatar `json:"avatar"`
}

type DirectTeamGroup struct {
	Scope
	Name string `json:"name,omitempty"`
}

type DirectTeamPlan struct {
	Group          *DirectTeamGroup `json:"group,omitempty"`
	Review         string           `json:"review,omitempty"`
	CanPublish     bool             `json:"can_publish,omitempty"`
	RolesPublished bool             `json:"roles_published,omitempty"`
	SourceTurnID   ID               `json:"-"`
	SourceVersion  time.Time        `json:"-"`
	ChatID         ID               `json:"chat_id"`
	MessageID      ID               `json:"message_id"`
	State          DirectTeamState  `json:"state"`
	ExpiresAt      time.Time        `json:"expires_at"`
	Model          BotModel         `json:"model"`
	Bots           []PlannedBot     `json:"bots"`
}

type DirectTeamDecision struct {
	Action       string `json:"action"`
	Review       string `json:"review,omitempty"`
	PublishRoles bool   `json:"publish_roles,omitempty"`
}
