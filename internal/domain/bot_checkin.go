package domain

import "time"

type BotCheckinKey struct {
	Kind    string `json:"kind"`
	ID      ID     `json:"id"`
	Version int64  `json:"version"`
}

type BotCheckin struct {
	BotCheckinKey
	At time.Time `json:"at"`
}

type BotCheckins struct {
	ChatID ID           `json:"chat_id,omitempty"`
	BotID  ID           `json:"bot_id"`
	Items  []BotCheckin `json:"items"`
	NextMS int64        `json:"next_ms,omitempty"`
}
