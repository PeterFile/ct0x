package store

import (
	_ "embed"
	"time"

	"agentworkspace/internal/domain"
)

//go:embed steer.sql
var steerSchemaSQL string

const steerSelect = `SELECT message_id,project_id,channel_id,turn_id,session_id,member_id,generation,claim_token,
	native_session_id,native_turn_id,state,updated_at FROM message_steers`

func scanMessageSteer(s scanner) (x domain.SteerRecord, err error) {
	err = s.Scan(&x.MessageID, &x.ProjectID, &x.ChannelID, &x.TurnID, &x.SessionID, &x.MemberID, &x.Generation,
		&x.ClaimToken, &x.Target.NativeSessionID, &x.Target.NativeTurnID, &x.State, when(&x.UpdatedAt))
	return
}

func (r repository) MessageSteer(message domain.ID) (domain.SteerRecord, error) {
	return readOne(r, scanMessageSteer, steerSelect+` WHERE message_id=?`, message)
}

func (r repository) MessageSteers(state domain.SteerState, limit int) ([]domain.SteerRecord, error) {
	return readList(r, scanMessageSteer, steerSelect+` WHERE state=? ORDER BY updated_at,message_id LIMIT ?`, state, limit)
}

func (r repository) InsertMessageSteer(x domain.SteerRecord) error {
	return r.change(`INSERT INTO message_steers(message_id,project_id,channel_id,turn_id,session_id,member_id,generation,
		claim_token,native_session_id,native_turn_id,state,updated_at)
		SELECT ?,t.project_id,t.channel_id,t.id,s.id,t.member_id,s.generation,t.claim_token,?,?,'pending',?
		FROM turns t JOIN sessions s ON s.id=t.session_id
		WHERE t.id=? AND t.project_id=? AND t.channel_id=? AND t.session_id=? AND t.member_id=? AND t.claim_token=?
		AND s.generation=? AND COALESCE(t.task_id,'')='' AND COALESCE(s.task_id,'')=''`,
		domain.PreconditionFailed, x.MessageID, x.Target.NativeSessionID, x.Target.NativeTurnID, stamp(x.UpdatedAt),
		x.TurnID, x.ProjectID, x.ChannelID, x.SessionID, x.MemberID, x.ClaimToken, x.Generation)
}

func (r repository) UpdateMessageSteer(message domain.ID, expected, state domain.SteerState, when time.Time) error {
	return r.change(`UPDATE message_steers SET state=?,updated_at=? WHERE message_id=? AND state=?
		AND ((state='pending' AND ?='sending') OR (state='sending' AND ? IN ('accepted','rejected','unknown'))
		OR (state='unknown' AND ? IN ('accepted','rejected')))`,
		domain.PreconditionFailed, state, stamp(when), message, expected, state, state, state)
}
