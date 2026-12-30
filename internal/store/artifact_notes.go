package store

import (
	"agentworkspace/internal/domain"
)

const artifactNoteSchema = `
CREATE INDEX IF NOT EXISTS idx_artifact_root_successors ON run_artifact_roots(project_id,previous_root_key,root_key);
CREATE TABLE IF NOT EXISTS artifact_feedback_groups (
 message_id TEXT NOT NULL PRIMARY KEY,
 batch_id TEXT NOT NULL,
 project_id TEXT NOT NULL,
 channel_id TEXT NOT NULL,
 task_id TEXT NOT NULL,
 member_id TEXT NOT NULL,
 instruction TEXT NOT NULL,
 part INTEGER NOT NULL,
 parts INTEGER NOT NULL CHECK(part>0 AND part<=parts),
 UNIQUE(batch_id, project_id, channel_id, task_id, member_id, part),
 FOREIGN KEY(message_id, project_id, channel_id) REFERENCES messages(id,project_id,channel_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS artifact_notes (
 id TEXT NOT NULL PRIMARY KEY,
 version_id TEXT NOT NULL REFERENCES run_artifacts(id) ON DELETE CASCADE,
 parent_id TEXT REFERENCES artifact_notes(id) ON DELETE SET NULL,
 revision INTEGER NOT NULL CHECK(revision>0),
 state TEXT NOT NULL CHECK(state IN ('draft','submitted','reported','resolved','ignored')),
 anchor TEXT NOT NULL CHECK(json_valid(anchor)),
 body TEXT NOT NULL,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL,
 message_id TEXT REFERENCES artifact_feedback_groups(message_id) ON DELETE CASCADE,
 current_version_id TEXT REFERENCES run_artifacts(id) ON DELETE SET NULL,
 result_version_id TEXT REFERENCES run_artifacts(id) ON DELETE SET NULL,
 result_run_id TEXT REFERENCES turns(id) ON DELETE SET NULL,
 report TEXT NOT NULL,
 reason TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_artifact_notes_version ON artifact_notes(version_id,created_at,id);
CREATE INDEX IF NOT EXISTS idx_artifact_notes_group ON artifact_notes(message_id);
CREATE TABLE IF NOT EXISTS artifact_note_events (
 note_id TEXT NOT NULL REFERENCES artifact_notes(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL,
 event TEXT NOT NULL CHECK(json_valid(event)),
 PRIMARY KEY(note_id,revision)
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS artifact_feedback_packets (
 turn_id TEXT NOT NULL PRIMARY KEY REFERENCES turns(id) ON DELETE CASCADE,
 packet_id TEXT NOT NULL UNIQUE,
 body BLOB NOT NULL
) STRICT, WITHOUT ROWID;`

func (r repository) InsertArtifactGroup(g domain.ArtifactFeedbackGroup) error {
	return r.exec(`INSERT INTO artifact_feedback_groups(message_id,batch_id,project_id,channel_id,task_id,member_id,instruction,part,parts)
 VALUES(?,?,?,?,?,?,?,?,?)`, g.MessageID, g.BatchID, g.ProjectID, g.ChannelID, g.TaskID, g.MemberID, g.Instruction, g.Part, g.Parts)
}

func (r repository) SaveArtifactNote(n domain.ArtifactNote) error {
	if n.Revision == 1 {
		if err := r.exec(`INSERT INTO artifact_notes(id,version_id,parent_id,revision,state,anchor,body,created_at,updated_at,report,reason)
    VALUES(?,?,?,?,?,?,?,?,?,'','')`, n.ID, n.VersionID, nullZero(n.ParentID), n.Revision, n.State, asJSON(n.Anchor), n.Body, stamp(n.CreatedAt), stamp(n.UpdatedAt)); err != nil {
			return err
		}
	} else {
		if err := r.change(`UPDATE artifact_notes SET revision=?,state=?,anchor=?,body=?,updated_at=?,message_id=?,current_version_id=?,
    result_version_id=?,result_run_id=?,report=?,reason=? WHERE id=? AND version_id=? AND revision=?`, domain.Conflict,
			n.Revision, n.State, asJSON(n.Anchor), n.Body, stamp(n.UpdatedAt), nullZero(n.MessageID), nullZero(n.CurrentVersionID),
			nullZero(n.ResultVersionID), nullZero(n.ResultRunID), n.Report, n.Reason, n.ID, n.VersionID, n.Revision-1); err != nil {
			return err
		}
	}
	event := domain.ArtifactNoteEvent{At: n.UpdatedAt, State: n.State}
	if n.State == domain.ArtifactNoteDraft {
		event.Body = n.Body
	}
	if n.State == domain.ArtifactNoteReported || n.State == domain.ArtifactNoteSubmitted {
		event.Report = n.Report
		event.Reason = n.Reason
	}
	return r.exec(`INSERT INTO artifact_note_events(note_id,revision,event) VALUES(?,?,?)`, n.ID, n.Revision, asJSON(event))
}

func (r repository) DeleteArtifactNote(n domain.ArtifactNoteRef) error {
	return r.change(`DELETE FROM artifact_notes WHERE id=? AND revision=? AND state='draft'`, domain.Conflict, n.ID, n.Revision)
}

func (r repository) ArtifactNotes(projectID domain.ID, q domain.ArtifactNoteQuery) (domain.Page[domain.ArtifactNote], error) {
	query := `SELECT n.id,n.revision,n.version_id,x.artifact_id,coalesce(n.parent_id,''),n.state,n.anchor,n.body,n.created_at,n.updated_at,
 coalesce(g.part,0),coalesce(g.parts,0),coalesce(g.message_id,''),coalesce(g.batch_id,''),coalesce(g.instruction,''),coalesce(n.current_version_id,''),coalesce(n.result_version_id,''),
 coalesce(n.result_run_id,''),n.report,n.reason,exists(SELECT 1 FROM run_artifacts result WHERE result.id=n.result_version_id AND result.deleted=1),
 (SELECT json_group_array(json(event) ORDER BY revision) FROM artifact_note_events e WHERE e.note_id=n.id)
 FROM artifact_notes n JOIN run_artifacts x ON x.id=n.version_id` + activeArtifacts + `
 LEFT JOIN artifact_feedback_groups g ON g.message_id=n.message_id WHERE x.project_id=?`
	query, args := optionalFilter(query, "x.artifact_id", q.ArtifactID, []any{defaultWorkspaceID, projectID})
	if len(q.IDs) > 0 {
		query += " AND n.id IN (SELECT value FROM json_each(?))"
		args = append(args, asJSON(q.IDs))
	}
	if q.TurnID != "" {
		query += ` AND n.message_id IN (
   SELECT d.message_id FROM turns t JOIN turn_wakeups tw ON tw.turn_id=t.id JOIN wakeups w ON w.id=tw.wakeup_id
   JOIN deliveries d ON d.id=w.delivery_id JOIN artifact_feedback_groups f ON f.message_id=d.message_id
   WHERE t.id=? AND t.project_id=f.project_id AND t.channel_id=f.channel_id
   AND t.member_id=f.member_id AND t.member_id=d.recipient_member_id AND coalesce(t.task_id,'')=f.task_id)`
		args = append(args, q.TurnID)
	}
	scan := func(row scanner) (n domain.ArtifactNote, err error) {
		err = row.Scan(&n.ID, &n.Revision, &n.VersionID, &n.ArtifactID, &n.ParentID, &n.State, jsonInto(&n.Anchor), &n.Body, when(&n.CreatedAt), when(&n.UpdatedAt),
			&n.Part, &n.Parts, &n.MessageID, &n.BatchID, &n.Instruction, &n.CurrentVersionID, &n.ResultVersionID, &n.ResultRunID, &n.Report, &n.Reason, &n.ResultDeleted, jsonInto(&n.History))
		return
	}
	var page domain.Page[domain.ArtifactNote]
	var err error
	if len(q.IDs) > 0 || q.TurnID != "" {
		page.Items, err = readList(r, scan, query+" ORDER BY n.created_at, n.id", args...)
	} else {
		page, err = readPage(r, scan, q.PageQuery, func(n domain.ArtifactNote) []string { return timeKey(n.CreatedAt, n.ID) }, query, "n.created_at, n.id", args...)
	}
	if err != nil || len(page.Items) == 0 {
		return page, err
	}
	ids := make([]domain.ID, len(page.Items))
	for i, n := range page.Items {
		ids[i] = n.VersionID
	}
	rows, err := readList(r, func(row scanner) (artifactRow, error) { return scanArtifact(row, false) },
		artifactFields+artifactSource+` AND x.id IN (SELECT value FROM json_each(?))`, defaultWorkspaceID, projectID, asJSON(ids))
	if err != nil {
		return page, err
	}
	byID := make(map[domain.ID]domain.ArtifactVersion, len(rows))
	for _, row := range rows {
		byID[row.ID] = row.ArtifactVersion
	}
	for i := range page.Items {
		n := &page.Items[i]
		n.Version = byID[n.VersionID]
		if n.Version.ID == "" {
			return page, domain.NotFound
		}
	}
	return page, nil
}

func (r repository) ArtifactFeedbackProgress(scope domain.Scope, messageID domain.ID) (domain.ArtifactFeedbackProgress, error) {
	return readOne(r, func(row scanner) (p domain.ArtifactFeedbackProgress, err error) {
		err = row.Scan(&p.Delivery, &p.Wakeup, &p.Failure, &p.RunID, &p.RunState, &p.Accepted, &p.WakeupID, &p.NeedsWork)
		return
	}, `SELECT d.state,w.state,CASE WHEN instr(coalesce(nullif(d.error,''),t.reason,''),t.claim_token)>0 THEN '' ELSE coalesce(nullif(d.error,''),t.reason,'') END,coalesce(t.id,''),coalesce(t.state,''),t.accepted_at IS NOT NULL,w.id,
 EXISTS(SELECT 1 FROM artifact_notes n WHERE n.message_id=g.message_id AND n.state='submitted')
 FROM artifact_feedback_groups g JOIN deliveries d ON d.message_id=g.message_id AND d.recipient_member_id=g.member_id
 JOIN wakeups w ON w.delivery_id=d.id LEFT JOIN turn_wakeups tw ON tw.wakeup_id=w.id LEFT JOIN turns t ON t.id=tw.turn_id
 WHERE g.project_id=? AND g.channel_id=? AND g.message_id=? AND coalesce(w.task_id,'')=g.task_id
 ORDER BY t.created_at DESC,t.id DESC LIMIT 1`, scope.ProjectID, scope.ChannelID, messageID)
}

func (r repository) SaveArtifactPacket(turnID, packetID domain.ID, body []byte) error {
	return r.exec(`INSERT INTO artifact_feedback_packets(turn_id,packet_id,body) VALUES(?,?,?)`, turnID, packetID, body)
}

func (r repository) ArtifactPacket(turnID, packetID domain.ID, offset int64, length int) ([]byte, int64, error) {
	var body []byte
	var size int64
	err := r.tx.QueryRowContext(r.ctx, `SELECT substr(body,?,?),length(body) FROM artifact_feedback_packets WHERE turn_id=? AND packet_id=?`, offset+1, length, turnID, packetID).Scan(&body, &size)
	return body, size, dbError(err)
}

func (r repository) DropArtifactPacket(turnID domain.ID) error {
	return r.exec(`DELETE FROM artifact_feedback_packets WHERE turn_id=?`, turnID)
}

func (r repository) ArtifactFeedbackTarget(projectID, artifactID domain.ID, predecessor string) (domain.ArtifactVersion, error) {
	const head = `WITH RECURSIVE head AS (
  SELECT seq,root_key FROM run_artifacts WHERE project_id=? AND artifact_id=? ORDER BY version DESC LIMIT 1
 ), successors(key) AS (
  SELECT root_key FROM head UNION
  SELECT g.root_key FROM run_artifact_roots g JOIN successors s ON s.key=g.previous_root_key WHERE g.project_id=?
 ) `
	row, err := readOne(r, func(row scanner) (artifactRow, error) { return scanArtifact(row, false) },
		head+artifactFields+artifactSource+` AND x.seq=(SELECT seq FROM head) AND x.deleted=0
 AND (?='' OR ? IN (SELECT key FROM successors))
 AND NOT EXISTS(SELECT 1 FROM run_artifacts other WHERE other.project_id=x.project_id AND other.seq>x.seq
 AND other.root_key IN (SELECT key FROM successors) AND other.path=x.path)`,
		projectID, artifactID, projectID, defaultWorkspaceID, projectID, predecessor, predecessor)
	return row.ArtifactVersion, err
}

func (r repository) ArtifactFeedbackTransfer(t domain.Turn, destination string) (domain.ID, error) {
	return readOne(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT coalesce(CASE WHEN count(*)=1 THEN min(x.id) END,'') FROM run_artifacts x`+activeArtifacts+`
 JOIN turns t ON t.id=x.run_id AND t.project_id=x.project_id AND t.channel_id=x.channel_id
 WHERE t.id=? AND t.project_id=? AND t.channel_id=? AND t.task_id=? AND t.member_id=?
 AND x.source='task' AND x.path=? AND x.version=1 AND x.deleted=0 AND x.old_path='' AND x.unavailable=''
 AND x.digest<>'' AND x.attribution<>'conflict'`, defaultWorkspaceID, t.ID, t.ProjectID, t.ChannelID, t.TaskID, t.MemberID, destination)
}
