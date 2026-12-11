package domain

import "time"

type TaskMessageLink struct {
	Scope
	TaskID    ID
	MessageID ID
	LinkedBy  ID
	Reason    string
	Sequence  int64
	CreatedAt time.Time
}

type TaskMessage struct {
	Sequence int64
	Message  Message
}
