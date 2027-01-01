package store

import (
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

type skillMetadata struct {
	Commit        string   `json:"commit,omitempty"`
	Description   string   `json:"description"`
	Compatibility string   `json:"compatibility"`
	Tools         []string `json:"tools"`
	Resources     []string `json:"resources"`
	Content       string   `json:"content"`
	ObservedAt    string   `json:"observed_at,omitempty"`
	SourceMissing bool     `json:"source_missing,omitempty"`
}

const skillColumns = `s.id,COALESCE(s.project_id,''),COALESCE(s.channel_id,''),s.name,s.source_kind,s.source_uri,
	s.content_sha256,s.metadata_json,s.created_at,
	(SELECT policy FROM skill_access a WHERE a.source_kind=s.source_kind AND a.source_uri=s.source_uri)`

const nativeSkillHost = `SELECT 1 FROM projects p JOIN execution_nodes n ON n.id=p.node_id WHERE n.is_default=1 AND p.id=`

const skillScope = `(project_id IS NULL OR project_id=?1) AND (channel_id IS NULL OR channel_id=?2)
	AND (source_kind<>'native' OR ?1='' OR EXISTS(` + nativeSkillHost + `?1))`

const turnSkillScope = `(s.project_id IS NULL OR s.project_id=t.project_id) AND (s.channel_id IS NULL OR s.channel_id=t.channel_id)
	AND (s.source_kind<>'native' OR EXISTS(` + nativeSkillHost + `t.project_id))`

const skillSourcePresent = `COALESCE(json_extract(metadata_json,'$.source_missing'),0)=0`

const selectedSkillCommit = `(SELECT git_commit FROM skill_import_selections WHERE snapshot_id=s.id)`

const skillProjection = `SELECT ` + skillColumns + `,
	(SELECT observed_sha256 FROM skill_local_watches WHERE snapshot_id=s.id),EXISTS(
	SELECT 1 FROM skill_snapshots c WHERE c.name=s.name AND (c.source_kind<>s.source_kind OR c.source_uri<>s.source_uri)
	AND ` + skillSourcePresent + `
	AND ` + skillScope + `
)`

const scopedSkillProjection = skillProjection + `,COALESCE(` + selectedSkillCommit + `,'')`
const scopedSkillSelect = scopedSkillProjection + ` FROM skill_snapshots s WHERE ` + skillScope
const originalSkillSelect = skillProjection + `,'' FROM skill_snapshots s WHERE ` + skillScope

func scanSkill(row scanner) (s domain.SkillSnapshot, err error) {
	var m skillMetadata
	var watch domain.LocalSkillWatch
	err = row.Scan(&s.ID, &s.ProjectID, &s.ChannelID, &s.Name, &s.Source, &s.SourceURI, &s.ContentSHA256, jsonInto(&m), when(&s.CreatedAt), jsonInto(&s.Access), &watch.ObservedSHA256, &s.Conflict, &s.Commit)
	s.LocalWatch = watch.State(s.ContentSHA256)
	s.Description, s.Compatibility, s.Tools, s.Resources, s.Content = m.Description, m.Compatibility, m.Tools, m.Resources, m.Content
	s.SourceMissing = m.SourceMissing
	if s.Commit == "" {
		s.Commit = m.Commit
	}
	s.Conflict = s.Conflict && !s.SourceMissing
	if err == nil && m.ObservedAt != "" {
		s.ObservedAt, err = time.Parse(time.RFC3339Nano, m.ObservedAt)
	}
	return
}

func (r repository) Skills(s domain.Scope, text string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	return r.listSkills(s, text, q, "")
}

func (r repository) AvailableSkills(s domain.Scope, text string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	return r.listSkills(s, text, q, "imports")
}

func (r repository) InstalledSkills(text string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	return r.listSkills(domain.Scope{}, text, q, "installed")
}

func (r repository) listSkills(s domain.Scope, text string, q domain.PageQuery, filter string) (domain.Page[domain.SkillSnapshot], error) {
	if text != "" {
		if err := r.syncSearchIndex(); err != nil {
			return domain.Page[domain.SkillSnapshot]{}, err
		}
	}
	ordered, err := r.preferSearchPageOrder("search_skill_short_vocab", "search_skill_documents", text, q)
	if err != nil {
		return domain.Page[domain.SkillSnapshot]{}, err
	}
	query, args := skillsStatement(s, text, ordered)
	if filter != "" {
		current := `s.id=(
			SELECT v.id FROM skill_snapshots v WHERE v.name=s.name AND v.project_id IS s.project_id
				AND v.channel_id IS NULL AND v.source_kind=s.source_kind AND v.source_uri=s.source_uri
			ORDER BY COALESCE(json_extract(v.metadata_json,'$.observed_at'),v.created_at) DESC,v.id DESC LIMIT 1)`
		if filter == "imports" {
			current = "(s.source_uri NOT GLOB 'import/*' OR " + current + ")"
		}
		query += " AND " + current
	}
	return readPage(r, scanSkill, q, func(s domain.SkillSnapshot) []string { return []string{s.Name, string(s.ID)} }, query, "s.name, s.id", args...)
}

func skillsStatement(s domain.Scope, text string, ordered bool) (string, []any) {
	query := scopedSkillSelect
	if ordered {
		query = scopedSkillProjection + ` FROM skill_snapshots s INDEXED BY search_skill_page WHERE ` + skillScope
	}
	args := []any{s.ProjectID, s.ChannelID}
	if text != "" {
		if table, match := skillSearchMatch(text); table != "" {
			query += ` AND s.id IN (SELECT d.skill_id FROM ` + table +
				` CROSS JOIN search_skill_documents d ON d.id=` + table + `.rowid WHERE ` + table + ` MATCH ?)`
			args = append(args, match)
		}
		query += ` AND (instr(lower(s.name),lower(?))>0 OR instr(lower(COALESCE(json_extract(s.metadata_json,'$.description'),'')),lower(?))>0)`
		args = append(args, text, text)
	}
	return query, args
}

func skillSearchMatch(text string) (table, match string) {
	if phrase := trigramPhrase(text); phrase != "" {
		return "search_skill_trigram", phrase
	}
	if term := shortSearchPhrase(text); term != "" {
		return "search_skill_short", term
	}
	return "", ""
}

func (r repository) Skill(s domain.Scope, id domain.ID) (domain.SkillSnapshot, error) {
	return readOne(r, scanSkill, scopedSkillSelect+` AND s.id=?`, s.ProjectID, s.ChannelID, id)
}

func (r repository) TurnSkills(turn domain.ID) ([]domain.SkillSnapshot, error) {
	return readList(r, scanSkill, `SELECT `+skillColumns+`,NULL,false,COALESCE(c.git_commit,'') FROM skill_snapshots s JOIN turn_skill_bindings b ON b.skill_snapshot_id=s.id
		LEFT JOIN turn_skill_commits c ON c.turn_id=b.turn_id AND c.skill_snapshot_id=b.skill_snapshot_id
		JOIN turns t ON t.id=b.turn_id WHERE b.turn_id=? AND `+turnSkillScope+` ORDER BY b.loaded_at,s.id`, turn)
}

func (r repository) InsertSkill(s domain.SkillSnapshot) error {
	meta := skillMetadata{Description: s.Description, Compatibility: s.Compatibility, Tools: s.Tools, Resources: s.Resources, Content: s.Content, Commit: s.Commit}
	if !s.ObservedAt.IsZero() {
		meta.ObservedAt = stamp(s.ObservedAt)
	}
	err := r.change(`INSERT INTO skill_snapshots(id,project_id,channel_id,name,source_kind,source_uri,content_sha256,metadata_json,created_at)
		SELECT ?,?,?,?,?,?,?,?,? WHERE ? IS NULL OR EXISTS(SELECT 1 FROM channels WHERE project_id=? AND id=?)`,
		domain.Invalid, s.ID, nullZero(s.ProjectID), nullZero(s.ChannelID), s.Name, s.Source, s.SourceURI, s.ContentSHA256, asJSON(meta),
		stamp(s.CreatedAt), nullZero(s.ChannelID), s.ProjectID, s.ChannelID)
	if err == nil {
		*r.searchDirty = true
	}
	return err
}

func (r repository) SkillSourceLatest(s domain.Scope, source domain.SkillSource, sourceURI string) (domain.SkillSourceHead, error) {
	return readOne(r, func(row scanner) (out domain.SkillSourceHead, err error) {
		err = row.Scan(&out.ID, when(&out.ObservedAt), &out.Commit)
		return
	}, `SELECT id,COALESCE(json_extract(metadata_json,'$.observed_at'),created_at) AS observed_at,
		COALESCE(`+selectedSkillCommit+`,json_extract(metadata_json,'$.commit'),'')
		FROM skill_snapshots s WHERE project_id IS ? AND channel_id IS ? AND source_kind=? AND source_uri=?
		ORDER BY observed_at DESC,id DESC LIMIT 1`,
		nullZero(s.ProjectID), nullZero(s.ChannelID), source, sourceURI)
}

func (r repository) SaveSkillAccess(s domain.SkillSnapshot, access domain.SkillAccess) error {
	return r.exec(`INSERT INTO skill_access(source_kind,source_uri,policy) VALUES(?,?,?)
		ON CONFLICT(source_kind,source_uri) DO UPDATE SET policy=excluded.policy`,
		s.Source, s.SourceURI, asJSON(access))
}

func (r repository) TouchSkill(s domain.Scope, id domain.ID, at time.Time) error {
	return r.change(`UPDATE skill_snapshots SET metadata_json=json_set(metadata_json,'$.observed_at',?)
		WHERE project_id IS ? AND channel_id IS ? AND id=?`,
		domain.NotFound, stamp(at), nullZero(s.ProjectID), nullZero(s.ChannelID), id)
}

func (r repository) MarkUndeclaredNativeSkillsMissing(roots []string) ([]domain.ID, error) {
	return readList(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `UPDATE skill_snapshots SET metadata_json=json_set(metadata_json,'$.source_missing',json('true'))
		WHERE source_kind=? AND project_id IS NULL AND channel_id IS NULL AND `+skillSourcePresent+`
		AND substr(source_uri,1,instr(source_uri,'/')-1) NOT IN (SELECT value FROM json_each(?))
		RETURNING id`, domain.NativeSkill, jsonArray(roots))
}

func (r repository) ReconcileSkillSources(project domain.ID, source domain.SkillSource, root string, observed, uncertain []string) ([]domain.SkillSourceChange, error) {
	return readList(r, func(row scanner) (out domain.SkillSourceChange, err error) {
		err = row.Scan(&out.ID, &out.ProjectID)
		return
	}, `WITH changes AS (
		SELECT id,source_uri NOT IN (SELECT value FROM json_each(?)) AS missing
		FROM skill_snapshots
		WHERE source_kind=? AND channel_id IS NULL AND project_id IS ?
		AND source_uri=COALESCE(project_id||'/','')||?||'/'||name||'/SKILL.md'
		AND source_uri NOT IN (SELECT value FROM json_each(?))
	)
	UPDATE skill_snapshots AS s SET metadata_json=CASE WHEN changes.missing
		THEN json_set(s.metadata_json,'$.source_missing',json('true'))
		ELSE json_remove(s.metadata_json,'$.source_missing') END
	FROM changes WHERE s.id=changes.id AND COALESCE(json_extract(s.metadata_json,'$.source_missing'),0)<>changes.missing
	RETURNING id,COALESCE(project_id,'')`,
		jsonArray(observed), source, nullZero(project), root, jsonArray(uncertain))
}

func (r repository) BindSkill(turn, id domain.ID, at time.Time) error {
	err := r.change(`INSERT INTO turn_skill_bindings(turn_id,skill_snapshot_id,loaded_at)
		SELECT t.id,s.id,? FROM turns t JOIN skill_snapshots s ON s.id=? WHERE t.id=?
		AND `+turnSkillScope+`
		ON CONFLICT(turn_id,skill_snapshot_id) DO NOTHING`, domain.PreconditionFailed, stamp(at), id, turn)
	if err != nil {
		return err
	}
	return r.exec(`INSERT INTO turn_skill_commits(turn_id,skill_snapshot_id,git_commit)
		SELECT ?,snapshot_id,git_commit FROM skill_import_selections WHERE snapshot_id=?`, turn, id)
}

const experienceColumns = `e.id,e.project_id,e.channel_id,e.problem,e.decision,e.component,e.applicable_version,e.conditions,
	e.original_message_id,COALESCE(e.confirmation_message_id,''),COALESCE(e.task_id,''),COALESCE(e.report_id,''),
	e.confirmed_at,e.selected_at,e.retired_at,COALESCE(e.retirement_message_id,''),e.replacement_version,
	COALESCE(e.retirement_task_id,''),COALESCE(e.retirement_report_id,'')`

const experienceSelect = `SELECT ` + experienceColumns + ` FROM project_experiences e WHERE e.project_id=?`

func scanExperience(row scanner) (x domain.ProjectExperience, err error) {
	var retirement domain.RetireExperienceInput
	err = row.Scan(&x.ID, &x.ProjectID, &x.ChannelID, &x.Problem, &x.Decision, &x.Component, &x.ApplicableVersion, &x.Conditions,
		&x.OriginalMessageID, &x.ConfirmationMessageID, &x.TaskID, &x.ReportID, when(&x.ConfirmedAt), when(&x.SelectedAt),
		maybeWhen(&x.RetiredAt), &retirement.RetirementMessageID, &retirement.ReplacementVersion, &retirement.TaskID, &retirement.ReportID)
	if x.RetiredAt != nil {
		x.Retirement = &retirement
	}
	return
}

func (r repository) PromptExperiences(s domain.Scope, task domain.ID) ([]domain.ProjectExperience, error) {
	const recent = " ORDER BY e.confirmed_at DESC,e.id DESC LIMIT 12"
	if task != "" {
		return readList(r, scanExperience, experienceSelect+" AND e.channel_id=? AND e.task_id=?"+recent, s.ProjectID, s.ChannelID, task)
	}
	return readList(r, func(row scanner) (item domain.ProjectExperience, err error) {
		item.ProjectID, item.ChannelID = s.ProjectID, s.ChannelID
		err = row.Scan(&item.ID, &item.OriginalMessageID, &item.ConfirmationMessageID, &item.TaskID, &item.ReportID)
		return
	}, `SELECT e.id,e.original_message_id,COALESCE(e.confirmation_message_id,''),COALESCE(e.task_id,''),COALESCE(e.report_id,'')
		FROM project_experiences e WHERE e.project_id=? AND e.channel_id=? AND e.retired_at IS NULL`+recent, s.ProjectID, s.ChannelID)
}

func (r repository) Experiences(s domain.Scope, text string, q domain.PageQuery) (domain.Page[domain.ProjectExperience], error) {
	terms := strings.Fields(text)
	if len(terms) != 0 {
		if err := r.syncSearchIndex(); err != nil {
			return domain.Page[domain.ProjectExperience]{}, err
		}
	}
	ordered := false
	if len(terms) == 1 && s.ChannelID != "" {
		var err error
		ordered, err = r.preferSearchPageOrder("search_experience_short_vocab", "search_experience_documents", terms[0], q)
		if err != nil {
			return domain.Page[domain.ProjectExperience]{}, err
		}
	}
	query, args := experiencesStatement(s, terms, ordered)
	return readPage(r, scanExperience, q, func(x domain.ProjectExperience) []string { return timeKey(x.ConfirmedAt, x.ID) },
		query, "e.confirmed_at, e.id", args...)
}

const experienceLiteral = ` AND NOT EXISTS(SELECT 1 FROM json_each(?) term
	WHERE instr(lower(e.component),lower(term.value))=0
	AND instr(lower(e.problem),lower(term.value))=0
	AND instr(lower(e.decision),lower(term.value))=0
	AND instr(lower(e.applicable_version),lower(term.value))=0
	AND instr(lower(e.conditions),lower(term.value))=0
	AND instr(lower(e.replacement_version),lower(term.value))=0)`

func experiencesStatement(s domain.Scope, terms []string, ordered bool) (string, []any) {
	query, args := experienceSelect, []any{s.ProjectID}
	if len(terms) != 0 {
		table, match := experienceSearchMatch(s, terms)
		query = `SELECT ` + experienceColumns + ` FROM ` + table + `
			CROSS JOIN search_experience_documents d ON d.id=` + table + `.rowid
			CROSS JOIN project_experiences e ON e.id=d.experience_id
			WHERE ` + table + ` MATCH ? AND e.project_id=?`
		if ordered {
			query = `SELECT ` + experienceColumns + ` FROM project_experiences e INDEXED BY search_experience_page_scope
				WHERE e.id IN (
					SELECT d.experience_id FROM ` + table + ` CROSS JOIN search_experience_documents d ON d.id=` + table + `.rowid
					WHERE ` + table + ` MATCH ?) AND e.project_id=?`
		}
		args = []any{match, s.ProjectID}
	}
	query, args = optionalFilter(query, "e.channel_id", s.ChannelID, args)

	if len(terms) != 0 {
		query += experienceLiteral
		args = append(args, jsonArray(terms))
	}
	return query, args
}

func experienceSearchMatch(s domain.Scope, terms []string) (table, match string) {
	scope := searchScopeHash(s.ProjectID, s.ChannelID)
	var longest string
	for _, term := range terms {
		if len(term) > len(longest) && trigramPhrase(term) != "" {
			longest = term
		}
	}
	if longest != "" {
		return "search_experience_trigram", "-scope : " + trigramPhrase(longest) + ` AND scope : "` + trigramScopeTerm(scope) + `"`
	}
	return "search_experience_short", shortSearchPrefix(string([]rune(terms[0]))) + " AND " + shortScopeTerm(scope)
}

func (r repository) Experience(project, id domain.ID) (domain.ProjectExperience, error) {
	return readOne(r, scanExperience, experienceSelect+` AND e.id=?`, project, id)
}

func (r repository) SaveExperience(x domain.ProjectExperience) error {
	var retirement domain.RetireExperienceInput
	var retirementID any
	if x.Retirement != nil {
		retirement = *x.Retirement
		retirementID = "experience:" + string(x.ID)
	}
	err := r.change(`INSERT INTO project_experiences(id,workspace_id,project_id,channel_id,problem,decision,component,
		applicable_version,conditions,original_message_id,confirmation_message_id,task_id,report_id,confirmed_at,selected_at,
		retirement_id,retired_at,retirement_message_id,replacement_version,retirement_task_id,retirement_report_id)
		SELECT ?,p.workspace_id,p.id,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,? FROM projects p WHERE p.id=?
		ON CONFLICT(id) DO UPDATE SET selected_at=excluded.selected_at,retired_at=excluded.retired_at,
		retirement_id=excluded.retirement_id,retirement_message_id=excluded.retirement_message_id,
		replacement_version=excluded.replacement_version,retirement_task_id=excluded.retirement_task_id,
		retirement_report_id=excluded.retirement_report_id
		WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id AND retired_at IS NULL`,
		domain.PreconditionFailed, x.ID, x.ChannelID, x.Problem, x.Decision, x.Component, x.ApplicableVersion,
		x.Conditions, x.OriginalMessageID, nullZero(x.ConfirmationMessageID), nullZero(x.TaskID), nullZero(x.ReportID),
		stamp(x.ConfirmedAt), stamp(x.SelectedAt), retirementID, optionalTime(x.RetiredAt), nullZero(retirement.RetirementMessageID),
		retirement.ReplacementVersion, nullZero(retirement.TaskID), nullZero(retirement.ReportID), x.ProjectID)
	if err == nil {
		*r.searchDirty = true
	}
	return err
}
