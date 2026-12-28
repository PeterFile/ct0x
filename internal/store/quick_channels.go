package store

import (
	"cmp"
	"strconv"

	"agentworkspace/internal/domain"
)

const quickChannelSchema = `
CREATE TABLE IF NOT EXISTS unassigned_projects (
 project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS channel_naming (
 channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
 state TEXT NOT NULL CHECK(state IN ('waiting','claimed','failed'))
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS channel_naming_waiting ON channel_naming(channel_id) WHERE state='waiting';
CREATE VIEW IF NOT EXISTS channel_labels AS
 SELECT c.id,c.project_id,c.name AS lookup_name,c.description,c.created_at,c.archived_at,c.default_chat_member_id,
  CASE WHEN n.channel_id IS NULL THEN c.name ELSE '新频道' END AS name
 FROM channels c LEFT JOIN channel_naming n ON n.channel_id=c.id;
`

func channelLookupName(c domain.Channel) string {
	return cmp.Or(c.LookupName, c.Name)
}

func (r repository) QuickChannelName(project domain.ID) (string, error) {
	names, err := readList(r, func(row scanner) (name string, err error) {
		err = row.Scan(&name)
		return
	}, `SELECT name FROM channels WHERE project_id=? AND name GLOB '新频道*'`, project)
	if err != nil {
		return "", err
	}
	taken := make(map[string]bool, len(names))
	for _, name := range names {
		taken[name] = true
	}
	name := "新频道"
	for n := 2; taken[name]; n++ {
		name = "新频道 " + strconv.Itoa(n)
	}
	return name, nil
}

func (r repository) StartChannelNaming(channel domain.ID) error {
	return r.exec(`INSERT INTO channel_naming(channel_id,state) VALUES(?,'waiting')`, channel)
}

func (r repository) ClearChannelNaming(channel domain.ID) error {
	return r.exec(`DELETE FROM channel_naming WHERE channel_id=?`, channel)
}

const nextChannelDiscussion = `SELECT c.project_id,c.id,substr(q.content,1,1200),substr(a.content,1,1200)
 FROM channel_naming n INDEXED BY channel_naming_waiting CROSS JOIN channels c ON c.id=n.channel_id
 CROSS JOIN turns t ON t.project_id=c.project_id AND t.channel_id=c.id
 CROSS JOIN deliveries d ON d.id=t.delivery_id
 CROSS JOIN messages q ON q.id=d.message_id
 CROSS JOIN messages a ON a.id=t.reply_message_id AND a.project_id=c.project_id AND a.channel_id=c.id
 WHERE n.state='waiting' AND t.state='succeeded' AND t.cancel_requested_at IS NULL AND t.task_id IS NULL
 AND q.source_kind='local_user_chat' AND q.sender_id=? AND q.background=0 AND q.subarea_id IS NULL AND q.task_id IS NULL
 AND a.source_kind='member' AND a.sender_id=t.member_id AND a.background=0 AND a.subarea_id IS NULL AND a.task_id IS NULL
 ORDER BY a.sequence LIMIT 1`

func (r repository) NextChannelDiscussion() (domain.ChannelDiscussion, error) {
	return readOne(r, func(row scanner) (d domain.ChannelDiscussion, err error) {
		err = row.Scan(&d.ProjectID, &d.ChannelID, &d.Question, &d.Reply)
		return
	}, nextChannelDiscussion, domain.LocalUser)
}

func (r repository) ClaimChannelNaming(id domain.ID) error {
	return r.change(`UPDATE channel_naming SET state='claimed' WHERE channel_id=? AND state='waiting'`, domain.PreconditionFailed, id)
}

func (r repository) ChannelNamingClaimed(id domain.ID) (bool, error) {
	return readOne(r, func(row scanner) (claimed bool, err error) {
		err = row.Scan(&claimed)
		return
	}, `SELECT EXISTS (SELECT 1 FROM channel_naming WHERE channel_id=? AND state='claimed')`, id)
}

func (r repository) FailChannelNaming(id domain.ID) error {
	return r.exec(`UPDATE channel_naming SET state='failed' WHERE channel_id=? AND state='claimed'`, id)
}
