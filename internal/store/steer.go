package store

import (
	_ "embed"
	"time"

	"agentworkspace/internal/domain"
)

//go:embed steer.sql
var steerSchemaSQL string

const steerSelect = `SELECT message_id,project_id,channel_id,turn_id,session_id,member_id,generation,claim_token,
	target_json,state,updated_at FROM message_steers`

func scanMessageSteer(s scanner) (x domain.SteerRecord, err error) {
	err = s.Scan(&x.MessageID, &x.ProjectID, &x.ChannelID, &x.TurnID, &x.SessionID, &x.MemberID, &x.Generation,
		&x.ClaimToken, jsonInto(&x.Target), &x.State, when(&x.UpdatedAt))
	return
}

func (r repository) MessageSteer(message domain.ID) (domain.SteerRecord, error) {
	return readOne(r, scanMessageSteer, steerSelect+` WHERE message_id=?`, message)
}

func (r repository) MessageSteers(state domain.SteerState, limit int) ([]domain.SteerRecord, error) {
	return readList(r, scanMessageSteer, steerSelect+` WHERE state=? ORDER BY updated_at,message_id LIMIT ?`, state, limit)
}

func (r repository) UnconfirmedSteers(before time.Time, limit int) ([]domain.SteerRecord, error) {
	return readList(r, scanMessageSteer, steerSelect+` WHERE state='unknown'
		AND (proof_checked_at IS NULL OR proof_checked_at<?)
		AND EXISTS(SELECT 1 FROM turns t WHERE t.id=message_steers.turn_id
			AND t.state NOT IN ('starting','running','cancel_requested'))
		ORDER BY proof_checked_at,updated_at,message_id LIMIT ?`, stamp(before), limit)
}

func (r repository) InsertMessageSteer(x domain.SteerRecord) error {
	return r.change(`INSERT INTO message_steers(message_id,project_id,channel_id,turn_id,session_id,member_id,generation,
		claim_token,target_json,state,updated_at)
		SELECT ?,t.project_id,t.channel_id,t.id,s.id,t.member_id,s.generation,t.claim_token,?,'pending',?
		FROM turns t JOIN sessions s ON s.id=t.session_id
		WHERE t.id=? AND t.project_id=? AND t.channel_id=? AND t.session_id=? AND t.member_id=? AND t.claim_token=?
		AND s.generation=? AND t.task_id IS s.task_id AND s.member_id=t.member_id
			AND s.project_id=t.project_id AND s.channel_id=t.channel_id
			AND EXISTS(SELECT 1 FROM messages m WHERE m.id=?1 AND m.project_id=t.project_id AND m.channel_id=t.channel_id
				AND m.task_id IS t.task_id AND (t.task_id IS NULL OR m.subarea_id IS NULL OR m.subarea_id=t.task_id))`,
		domain.PreconditionFailed, x.MessageID, asJSON(x.Target), stamp(x.UpdatedAt),
		x.TurnID, x.ProjectID, x.ChannelID, x.SessionID, x.MemberID, x.ClaimToken, x.Generation)
}

func (r repository) UpdateMessageSteer(message domain.ID, expected, state domain.SteerState, when time.Time) error {
	return r.change(`UPDATE message_steers SET state=?,updated_at=? WHERE message_id=? AND state=?
		AND ((state='pending' AND ?='sending') OR (state='sending' AND ? IN ('accepted','rejected','unknown'))
		OR (state='unknown' AND ? IN ('accepted','rejected')))`,
		domain.PreconditionFailed, state, stamp(when), message, expected, state, state, state)
}

func (r repository) RecordSteerCheck(message domain.ID, when time.Time) error {
	return r.change(`UPDATE message_steers SET proof_checked_at=? WHERE message_id=? AND state='unknown'`,
		domain.PreconditionFailed, stamp(when), message)
}
