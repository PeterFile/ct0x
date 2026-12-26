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
) STRICT, WITHOUT ROWID;`

func (r repository) SkillImportSource(project domain.ID, uri string) (domain.SkillImportSource, error) {
	return readOne(r, func(row scanner) (source domain.SkillImportSource, err error) {
		err = row.Scan(&source.Kind, &source.Location, &source.Ref, &source.Subdir)
		return
	}, `SELECT kind, location, ref, subdir FROM skill_imports WHERE project_id IS ? AND source_uri=?`, nullZero(project), uri)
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
		scopedSkillSelect+` AND s.project_id IS ? AND s.source_uri=?`, "s.created_at, s.id",
		project, "", project, "", nullZero(project), uri)
}
