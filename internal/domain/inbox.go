package domain

type InboxBoundary struct {
	SubareaID ID `json:"subarea_id,omitempty"`
	Scope
	ThroughMessageID ID `json:"through_message_id"`
}

type InboxChannel struct {
	SubareaName string `json:"subarea_name,omitempty"`
	InboxBoundary
	ProjectName string `json:"project_name"`
	ChannelName string `json:"channel_name"`
	Unread      int    `json:"unread"`
	Mentions    int    `json:"mentions"`
}

type InboxMessage struct {
	Message
	SenderName string `json:"sender_name"`
}

type InboxReadInput struct {
	Channels []InboxBoundary `json:"channels"`
}
