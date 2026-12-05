package store

import (
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const artifactSelect = `SELECT a.id,a.project_id,a.channel_id,a.name,a.current_version_id,a.created_at
	FROM artifacts a WHERE a.project_id=? AND a.channel_id=?`

func scanArtifact(row scanner) (a domain.Artifact, err error) {
	err = row.Scan(&a.ID, &a.ProjectID, &a.ChannelID, &a.Name, &a.CurrentVersionID, when(&a.CreatedAt))
	return
}

func (r repository) Artifacts(s domain.Scope, q domain.PageQuery) (domain.Page[domain.Artifact], error) {
	return readPage(r, scanArtifact, q, func(a domain.Artifact) []string { return timeKey(a.CreatedAt, a.ID) },
		artifactSelect, "a.created_at, a.id", s.ProjectID, s.ChannelID)
}

func (r repository) Artifact(s domain.Scope, id domain.ID) (domain.Artifact, error) {
	a, err := readOne(r, scanArtifact, artifactSelect+` AND a.id=?`, s.ProjectID, s.ChannelID, id)
	if err != nil {
		return a, err
	}
	page, err := r.ArtifactVersions(s, id, domain.PageQuery{Limit: maxLimit})
	a.Versions = page.Items
	return a, err
}

func (r repository) SaveArtifact(a domain.Artifact) error {
	return r.change(`INSERT INTO artifacts(id,project_id,channel_id,name,current_version_id,created_at)
		VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,current_version_id=excluded.current_version_id
		WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id`, domain.NotFound,
		a.ID, a.ProjectID, a.ChannelID, a.Name, a.CurrentVersionID, stamp(a.CreatedAt))
}

const versionSelect = `SELECT id,artifact_id,COALESCE(source_task_id,''),COALESCE(source_operation_id,''),author_id,blob_hash,size,
	COALESCE(expected_version_id,''),COALESCE(observed_version_id,''),applied,created_at
	FROM artifact_versions WHERE project_id=? AND channel_id=? AND artifact_id=?`

func scanVersion(row scanner) (v domain.ArtifactVersion, err error) {
	err = row.Scan(&v.ID, &v.ArtifactID, &v.SourceTaskID, &v.SourceOperationID, &v.AuthorID, &v.BlobHash, &v.Size,
		&v.ExpectedVersionID, &v.ObservedVersionID, &v.Applied, when(&v.CreatedAt))
	return
}

func (r repository) ArtifactVersions(s domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.ArtifactVersion], error) {
	return readPage(r, scanVersion, q, func(v domain.ArtifactVersion) []string { return timeKey(v.CreatedAt, v.ID) },
		versionSelect, "created_at, id", s.ProjectID, s.ChannelID, id)
}

func (r repository) ArtifactVersion(s domain.Scope, ref domain.ArtifactRef) (domain.ArtifactVersion, error) {
	return readOne(r, scanVersion, versionSelect+` AND id=?`, s.ProjectID, s.ChannelID, ref.ArtifactID, ref.VersionID)
}

func (r repository) InsertArtifactVersion(s domain.Scope, v domain.ArtifactVersion) error {
	return r.exec(`INSERT INTO artifact_versions(id,artifact_id,project_id,channel_id,source_task_id,source_operation_id,author_id,
		blob_hash,size,expected_version_id,observed_version_id,applied,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		v.ID, v.ArtifactID, s.ProjectID, s.ChannelID, nullZero(v.SourceTaskID), nullZero(v.SourceOperationID), v.AuthorID, v.BlobHash,
		v.Size, nullZero(v.ExpectedVersionID), nullZero(v.ObservedVersionID), v.Applied, stamp(v.CreatedAt))
}

type skillMetadata struct {
	Description   string   `json:"description"`
	Compatibility string   `json:"compatibility"`
	Tools         []string `json:"tools"`
	Resources     []string `json:"resources"`
	Content       string   `json:"content"`
	ObservedAt    string   `json:"observed_at,omitempty"`
	SourceMissing bool     `json:"source_missing,omitempty"`
}

const skillColumns = `s.id,COALESCE(s.project_id,''),COALESCE(s.channel_id,''),s.name,s.source_kind,s.source_uri,
	s.content_sha256,s.metadata_json,s.created_at`

const skillScope = `(project_id IS NULL OR project_id=?) AND (channel_id IS NULL OR channel_id=?)`

const skillSourcePresent = `COALESCE(json_extract(metadata_json,'$.source_missing'),0)=0`

const scopedSkillProjection = `SELECT ` + skillColumns + `,EXISTS(
	SELECT 1 FROM skill_snapshots c WHERE c.name=s.name AND (c.source_kind<>s.source_kind OR c.source_uri<>s.source_uri)
	AND ` + skillSourcePresent + `
	AND ` + skillScope + `
)`

const scopedSkillSelect = scopedSkillProjection + ` FROM skill_snapshots s WHERE ` + skillScope

func scanSkill(row scanner) (s domain.SkillSnapshot, err error) {
	var m skillMetadata
	err = row.Scan(&s.ID, &s.ProjectID, &s.ChannelID, &s.Name, &s.Source, &s.SourceURI, &s.ContentSHA256, jsonInto(&m), when(&s.CreatedAt), &s.Conflict)
	s.Description, s.Compatibility, s.Tools, s.Resources, s.Content = m.Description, m.Compatibility, m.Tools, m.Resources, m.Content
	s.SourceMissing = m.SourceMissing
	s.Conflict = s.Conflict && !s.SourceMissing
	if err == nil && m.ObservedAt != "" {
		s.ObservedAt, err = time.Parse(time.RFC3339Nano, m.ObservedAt)
	}
	return
}

func (r repository) Skills(s domain.Scope, text string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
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
	return readPage(r, scanSkill, q, func(s domain.SkillSnapshot) []string { return []string{s.Name, string(s.ID)} }, query, "s.name, s.id", args...)
}

func skillsStatement(s domain.Scope, text string, ordered bool) (string, []any) {
	query := scopedSkillSelect
	if ordered {
		query = scopedSkillProjection + ` FROM skill_snapshots s INDEXED BY search_skill_page WHERE ` + skillScope
	}
	args := []any{s.ProjectID, s.ChannelID, s.ProjectID, s.ChannelID}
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
	return readOne(r, scanSkill, scopedSkillSelect+` AND s.id=?`, s.ProjectID, s.ChannelID, s.ProjectID, s.ChannelID, id)
}

func (r repository) TurnSkills(turn domain.ID) ([]domain.SkillSnapshot, error) {
	return readList(r, scanSkill, `SELECT `+skillColumns+`,false FROM skill_snapshots s JOIN turn_skill_bindings b ON b.skill_snapshot_id=s.id
		JOIN turns t ON t.id=b.turn_id WHERE b.turn_id=? AND (s.project_id IS NULL OR s.project_id=t.project_id)
		AND (s.channel_id IS NULL OR s.channel_id=t.channel_id) ORDER BY b.loaded_at,s.id`, turn)
}

func (r repository) InsertSkill(s domain.SkillSnapshot) error {
	meta := skillMetadata{Description: s.Description, Compatibility: s.Compatibility, Tools: s.Tools, Resources: s.Resources, Content: s.Content}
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

func (r repository) SkillSourceLatest(s domain.Scope, source domain.SkillSource, sourceURI string) (domain.ID, time.Time, error) {
	type latest struct {
		id domain.ID
		at time.Time
	}
	row, err := readOne(r, func(row scanner) (out latest, err error) {
		err = row.Scan(&out.id, when(&out.at))
		return
	}, `SELECT id,COALESCE(json_extract(metadata_json,'$.observed_at'),created_at) AS observed_at
		FROM skill_snapshots WHERE project_id IS ? AND channel_id IS ? AND source_kind=? AND source_uri=?
		ORDER BY observed_at DESC,id DESC LIMIT 1`,
		nullZero(s.ProjectID), nullZero(s.ChannelID), source, sourceURI)
	return row.id, row.at, err
}

func (r repository) TouchSkill(s domain.Scope, id domain.ID, at time.Time) error {
	return r.change(`UPDATE skill_snapshots SET metadata_json=json_set(metadata_json,'$.observed_at',?)
		WHERE project_id IS ? AND channel_id IS ? AND id=?`,
		domain.NotFound, stamp(at), nullZero(s.ProjectID), nullZero(s.ChannelID), id)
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
	return r.change(`INSERT INTO turn_skill_bindings(turn_id,skill_snapshot_id,loaded_at)
		SELECT t.id,s.id,? FROM turns t JOIN skill_snapshots s ON s.id=? WHERE t.id=?
		AND (s.project_id IS NULL OR s.project_id=t.project_id) AND (s.channel_id IS NULL OR s.channel_id=t.channel_id)
		ON CONFLICT(turn_id,skill_snapshot_id) DO NOTHING`, domain.PreconditionFailed, stamp(at), id, turn)
}

const experienceColumns = `e.id,e.project_id,e.channel_id,e.thread_id,e.problem,e.decision,e.component,e.applicable_version,e.conditions,
	e.original_message_id,COALESCE(e.confirmation_message_id,''),COALESCE(e.review_id,''),COALESCE(e.submission_id,''),
	COALESCE(e.task_id,''),COALESCE(e.artifact_id,''),COALESCE(e.version_id,''),e.confirmed_at,e.selected_at,e.retired_at,
	COALESCE(e.retirement_message_id,''),e.replacement_version,COALESCE(e.retirement_review_id,''),
	COALESCE(e.retirement_submission_id,''),COALESCE(e.retirement_task_id,''),COALESCE(e.retirement_artifact_id,''),
	COALESCE(e.retirement_version_id,'')`

const experienceSelect = `SELECT ` + experienceColumns + ` FROM project_experiences e WHERE e.project_id=?`

func scanExperience(row scanner) (x domain.ProjectExperience, err error) {
	var artifact, retiredArtifact domain.ArtifactRef
	var retirement domain.RetireExperienceInput
	err = row.Scan(&x.ID, &x.ProjectID, &x.ChannelID, &x.ThreadID, &x.Problem, &x.Decision, &x.Component, &x.ApplicableVersion, &x.Conditions,
		&x.OriginalMessageID, &x.ConfirmationMessageID, &x.ReviewID, &x.SubmissionID, &x.TaskID, &artifact.ArtifactID, &artifact.VersionID,
		when(&x.ConfirmedAt), when(&x.SelectedAt), maybeWhen(&x.RetiredAt), &retirement.RetirementMessageID, &retirement.ReplacementVersion,
		&retirement.ReviewID, &retirement.SubmissionID, &retirement.TaskID, &retiredArtifact.ArtifactID, &retiredArtifact.VersionID)
	if artifact.ArtifactID != "" {
		x.Artifact = &artifact
	}
	if x.RetiredAt != nil {
		x.Retirement = &retirement
		if retiredArtifact.ArtifactID != "" {
			retirement.Artifact = &retiredArtifact
		}
	}
	return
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

const experienceVisible = ` AND (e.review_id IS NULL OR e.confirmation_message_id IS NOT NULL OR e.confirmed_at=e.selected_at
	OR NOT EXISTS(SELECT 1 FROM messages m WHERE m.id=e.original_message_id AND m.created_at>e.confirmed_at))`

const experienceLiteral = ` AND NOT EXISTS(SELECT 1 FROM json_each(?) term
	WHERE instr(lower(e.component),lower(term.value))=0
	AND instr(lower(e.problem),lower(term.value))=0
	AND instr(lower(e.decision),lower(term.value))=0
	AND instr(lower(e.applicable_version),lower(term.value))=0
	AND instr(lower(e.conditions),lower(term.value))=0
	AND instr(lower(e.replacement_version),lower(term.value))=0
	AND instr(lower(COALESCE(t.issue_id,'')),lower(term.value))=0)`

func experiencesStatement(s domain.Scope, terms []string, ordered bool) (string, []any) {
	query, args := experienceSelect, []any{s.ProjectID}
	if len(terms) != 0 {
		table, match := experienceSearchMatch(s, terms)
		query = `SELECT ` + experienceColumns + ` FROM ` + table + `
			CROSS JOIN search_experience_documents d ON d.id=` + table + `.rowid
			CROSS JOIN project_experiences e ON e.id=d.experience_id
			LEFT JOIN threads t ON t.id=e.thread_id WHERE ` + table + ` MATCH ? AND e.project_id=?`
		if ordered {
			query = `SELECT ` + experienceColumns + ` FROM project_experiences e INDEXED BY search_experience_page_scope
				LEFT JOIN threads t ON t.id=e.thread_id WHERE e.id IN (
					SELECT d.experience_id FROM ` + table + ` CROSS JOIN search_experience_documents d ON d.id=` + table + `.rowid
					WHERE ` + table + ` MATCH ?) AND e.project_id=?`
		}
		args = []any{match, s.ProjectID}
	}
	query, args = optionalFilter(query+experienceVisible, "e.channel_id", s.ChannelID, args)
	query, args = scopedRead(query, s, "e.thread_id", args...)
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
	var artifact, retiredArtifact domain.ArtifactRef
	var retirement domain.RetireExperienceInput
	var retirementID any
	if x.Artifact != nil {
		artifact = *x.Artifact
	}
	if x.Retirement != nil {
		retirement = *x.Retirement
		retirementID = "experience:" + string(x.ID)
		if retirement.Artifact != nil {
			retiredArtifact = *retirement.Artifact
		}
	}
	err := r.change(`INSERT INTO project_experiences(id,workspace_id,project_id,channel_id,thread_id,problem,decision,component,
		applicable_version,conditions,original_message_id,confirmation_message_id,review_id,submission_id,task_id,artifact_id,version_id,
		confirmed_at,selected_at,retirement_id,retired_at,retirement_message_id,replacement_version,retirement_review_id,
		retirement_submission_id,retirement_task_id,retirement_artifact_id,retirement_version_id)
		SELECT ?,p.workspace_id,p.id,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,? FROM projects p WHERE p.id=?
		AND (? IS NULL OR EXISTS(SELECT 1 FROM submissions s WHERE s.id=? AND s.project_id=p.id AND s.channel_id=?))
		AND (? IS NULL OR EXISTS(SELECT 1 FROM submissions s WHERE s.id=? AND s.project_id=p.id AND s.channel_id=?))
		AND (? IS NULL OR EXISTS(SELECT 1 FROM artifact_versions v WHERE v.id=? AND v.artifact_id=? AND v.project_id=p.id AND v.channel_id=?))
		ON CONFLICT(id) DO UPDATE SET selected_at=excluded.selected_at,retired_at=excluded.retired_at,
		retirement_id=excluded.retirement_id,retirement_message_id=excluded.retirement_message_id,
		replacement_version=excluded.replacement_version,retirement_review_id=excluded.retirement_review_id,
		retirement_submission_id=excluded.retirement_submission_id,retirement_task_id=excluded.retirement_task_id,
		retirement_artifact_id=excluded.retirement_artifact_id,retirement_version_id=excluded.retirement_version_id
		WHERE project_id=excluded.project_id AND channel_id=excluded.channel_id AND thread_id=excluded.thread_id AND retired_at IS NULL`,
		domain.PreconditionFailed, x.ID, x.ChannelID, x.ThreadID, x.Problem, x.Decision, x.Component, x.ApplicableVersion,
		x.Conditions, x.OriginalMessageID, nullZero(x.ConfirmationMessageID), nullZero(x.ReviewID), nullZero(x.SubmissionID), nullZero(x.TaskID),
		nullZero(artifact.ArtifactID), nullZero(artifact.VersionID), stamp(x.ConfirmedAt), stamp(x.SelectedAt), retirementID,
		optionalTime(x.RetiredAt), nullZero(retirement.RetirementMessageID), retirement.ReplacementVersion, nullZero(retirement.ReviewID),
		nullZero(retirement.SubmissionID), nullZero(retirement.TaskID), nullZero(retiredArtifact.ArtifactID), nullZero(retiredArtifact.VersionID),
		x.ProjectID, nullZero(x.SubmissionID), x.SubmissionID, x.ChannelID, nullZero(retirement.SubmissionID), retirement.SubmissionID, x.ChannelID,
		nullZero(artifact.VersionID), artifact.VersionID, artifact.ArtifactID, x.ChannelID)
	if err == nil {
		*r.searchDirty = true
	}
	return err
}
