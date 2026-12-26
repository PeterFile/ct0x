package domain

import "time"

type Attachment struct {
	DirectChatID ID `json:"direct_chat_id,omitempty"`
	Scope
	ID              ID        `json:"id"`
	Name            string    `json:"name"`
	MediaType       string    `json:"media_type"`
	Size            int64     `json:"size"`
	BlobHash        string    `json:"-"`
	AuthorID        ID        `json:"author_id"`
	SourceMessageID ID        `json:"source_message_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type AttachmentContent struct {
	Attachment Attachment `json:"attachment"`
	Content    string     `json:"content"`
	Encoding   string     `json:"encoding"`
	Offset     int64      `json:"offset,omitempty"`
	NextOffset *int64     `json:"next_offset,omitempty"`
}

type ToolReadAttachmentInput struct {
	AttachmentID ID    `json:"attachment_id"`
	Offset       int64 `json:"offset,omitempty"`
	Length       int   `json:"length,omitempty"`
}

func AttachmentURL(scope Scope, id ID) string {
	return "/api/v1/projects/" + string(scope.ProjectID) + "/channels/" + string(scope.ChannelID) + "/attachments/" + string(id) + "/content"
}
