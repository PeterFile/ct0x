package store

import "agentworkspace/internal/domain"

const skillImportSchema = `
CREATE TABLE IF NOT EXISTS skill_imports (
    source_uri TEXT PRIMARY KEY NOT NULL,
    project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('git', 'local')),
    location TEXT NOT NULL,
    ref TEXT NOT NULL,
    subdir TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS skill_import_selections (
    source_uri TEXT PRIMARY KEY NOT NULL REFERENCES skill_imports(source_uri) ON DELETE CASCADE,
    snapshot_id TEXT NOT NULL UNIQUE REFERENCES skill_snapshots(id) ON DELETE CASCADE,
    git_commit TEXT NOT NULL CHECK(git_commit <> '')
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS turn_skill_commits (
    turn_id TEXT NOT NULL,
    skill_snapshot_id TEXT NOT NULL,
    git_commit TEXT NOT NULL,
    PRIMARY KEY(turn_id,skill_snapshot_id),
    FOREIGN KEY(turn_id,skill_snapshot_id) REFERENCES turn_skill_bindings(turn_id,skill_snapshot_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;`

func (r repository) ImportedSkill(project, id domain.ID) (domain.SkillSnapshot, domain.SkillImportSource, error) {
	record, err := readOne(r, scanSkill, originalSkillSelect+` AND s.id=? AND s.project_id IS ?`, project, "", project, "", id, nullZero(project))
	if err != nil {
		return record, domain.SkillImportSource{}, err
	}
	source, err := readOne(r, func(row scanner) (source domain.SkillImportSource, err error) {
		err = row.Scan(&source.Kind, &source.Location, &source.Ref, &source.Subdir)
		return
	}, `SELECT kind, location, ref, subdir FROM skill_imports WHERE project_id IS ? AND source_uri=?`, nullZero(project), record.SourceURI)
	return record, source, err
}

func (r repository) SelectSkillCommit(record domain.SkillSnapshot) error {
	return r.change(`INSERT INTO skill_import_selections(source_uri,snapshot_id,git_commit)
		SELECT source_uri,id,? FROM skill_snapshots WHERE id=? AND source_uri=? AND project_id IS ?
		ON CONFLICT(source_uri) DO UPDATE SET snapshot_id=excluded.snapshot_id,git_commit=excluded.git_commit`,
		domain.NotFound, record.Commit, record.ID, record.SourceURI, nullZero(record.ProjectID))
}

func (r repository) SaveSkillImportSource(project domain.ID, uri string, source domain.SkillImportSource) error {
	return r.exec(`INSERT INTO skill_imports(source_uri, project_id, kind, location, ref, subdir)
        VALUES(?,?,?,?,?,?) ON CONFLICT(source_uri) DO NOTHING`,
		uri, nullZero(project), source.Kind, source.Location, source.Ref, source.Subdir)
}

func (r repository) SkillImportConflict(project domain.ID, name, uri string) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM skill_snapshots
        WHERE name=? AND project_id IS ? AND channel_id IS NULL AND source_uri<>? AND `+skillSourcePresent+`)`,
		name, nullZero(project), uri)
}

func (r repository) SkillVersions(project domain.ID, uri string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	return readPage(r, scanSkill, q, func(s domain.SkillSnapshot) []string { return timeKey(s.CreatedAt, s.ID) },
		originalSkillSelect+` AND s.project_id IS ? AND s.source_uri=?`, "s.created_at, s.id",
		project, "", project, "", nullZero(project), uri)
}
