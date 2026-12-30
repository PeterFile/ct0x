package store

import (
	"time"

	"agentworkspace/internal/domain"
)

func (r repository) InsertBrowserRead(read domain.BrowserRead) error {
	if read.TurnID == "" || read.Revision == "" || read.Binding == "" || read.ExpiresAt.IsZero() {
		return domain.Invalid
	}
	return r.change(`INSERT INTO direct_browser_reads(turn_id,request_json)
	 SELECT id,? FROM direct_turns WHERE id=? AND state='queued'`, domain.PreconditionFailed, asJSON(read), read.TurnID)
}

func (r repository) GrantBrowserRead(read domain.BrowserRead, g domain.BrowserGrant, claim string, at time.Time) error {
	if g.TurnID != read.TurnID || g.Document == "" || g.Digest == "" || claim == "" || !at.Before(g.ExpiresAt) || g.ExpiresAt.After(read.ExpiresAt) {
		return domain.PreconditionFailed
	}
	return r.change(`UPDATE direct_browser_reads SET grant_json=?
	WHERE turn_id=? AND request_json=? AND grant_json IS NULL AND consumed_at IS NULL
	AND EXISTS(SELECT 1 FROM direct_turns t WHERE t.id=turn_id AND t.state='starting' AND t.claim_token=? AND t.accepted_at IS NULL)`,
		domain.PreconditionFailed, asJSON(g), g.TurnID, asJSON(read), claim)
}

func (r repository) ConsumeBrowserRead(read domain.BrowserRead, g domain.BrowserGrant, claim string, at time.Time) error {
	if g.TurnID != read.TurnID || claim == "" || !at.Before(g.ExpiresAt) || !at.Before(read.ExpiresAt) {
		return domain.PreconditionFailed
	}
	return r.change(`UPDATE direct_browser_reads SET consumed_at=?
	WHERE turn_id=? AND request_json=? AND grant_json=? AND consumed_at IS NULL
	AND EXISTS(SELECT 1 FROM direct_turns t WHERE t.id=turn_id AND t.state='starting' AND t.claim_token=? AND t.accepted_at IS NULL)`,
		domain.PreconditionFailed, stamp(at), g.TurnID, asJSON(read), asJSON(g), claim)
}
