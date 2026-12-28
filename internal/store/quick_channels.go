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
