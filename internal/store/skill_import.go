package store

import (
	"errors"

	"agentworkspace/internal/domain"
)

const skillImportSchema = `
CREATE TABLE IF NOT EXISTS skill_access (
    source_kind TEXT NOT NULL,
    source_uri TEXT NOT NULL,
    policy TEXT NOT NULL CHECK(json_valid(policy)),
    PRIMARY KEY(source_kind,source_uri)
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS skill_imports (
    source_uri TEXT PRIMARY KEY NOT NULL,
    project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('git', 'local')),
    location TEXT NOT NULL,
    ref TEXT NOT NULL,
    subdir TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS skill_local_watches (
    source_uri TEXT PRIMARY KEY NOT NULL REFERENCES skill_imports(source_uri) ON DELETE CASCADE,
    snapshot_id TEXT NOT NULL UNIQUE REFERENCES skill_snapshots(id) ON DELETE CASCADE,
    directory_id TEXT NOT NULL,
    generation INTEGER NOT NULL CHECK(generation > 0),
    observed_sha256 TEXT CHECK(observed_sha256 IS NULL OR (directory_id <> '' AND length(observed_sha256) IN (0,64)))
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_skill_local_watches_enabled ON skill_local_watches(source_uri) WHERE observed_sha256 IS NOT NULL;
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
	record, err := readOne(r, scanSkill, originalSkillSelect+` AND s.id=? AND s.project_id IS ?`, project, "", id, nullZero(project))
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
        VALUES(?,?,?,?,?,?) ON CONFLICT(source_uri) DO UPDATE SET location=excluded.location,subdir=excluded.subdir
        WHERE kind='local' AND excluded.kind='local' AND project_id IS excluded.project_id`,
		uri, nullZero(project), source.Kind, source.Location, source.Ref, source.Subdir)
}

func (r repository) LocalSkillWatch(uri string) (domain.LocalSkillWatch, error) {
	watch, err := readOne(r, func(row scanner) (w domain.LocalSkillWatch, err error) {
		err = row.Scan(&w.SnapshotID, &w.DirectoryID, &w.Generation, &w.ObservedSHA256)
		return
	}, `SELECT snapshot_id,directory_id,generation,observed_sha256 FROM skill_local_watches WHERE source_uri=?`, uri)
	if errors.Is(err, domain.NotFound) {
		return domain.LocalSkillWatch{}, nil
	}
	return watch, err
}

func (r repository) SaveLocalSkillWatch(uri string, w domain.LocalSkillWatch) error {
	return r.change(`INSERT INTO skill_local_watches(source_uri,snapshot_id,directory_id,generation,observed_sha256)
		SELECT i.source_uri,s.id,?,?,? FROM skill_imports i JOIN skill_snapshots s ON s.source_uri=i.source_uri
		WHERE i.source_uri=? AND i.kind='local' AND s.id=? AND s.project_id IS i.project_id
		ON CONFLICT(source_uri) DO UPDATE SET snapshot_id=excluded.snapshot_id,directory_id=excluded.directory_id,
			generation=excluded.generation,observed_sha256=excluded.observed_sha256`,
		domain.PreconditionFailed, w.DirectoryID, w.Generation, w.ObservedSHA256, uri, w.SnapshotID)
}

func (r repository) WatchedSkills(after string, limitCount int) ([]domain.WatchedSkill, error) {
	return readList(r, func(row scanner) (w domain.WatchedSkill, err error) {
		err = row.Scan(&w.SourceURI, &w.ProjectID, &w.Source.Kind, &w.Source.Location, &w.Source.Subdir, &w.SnapshotID,
			&w.DirectoryID, &w.Generation, &w.ObservedSHA256)
		return
	}, `SELECT w.source_uri,COALESCE(i.project_id,''),i.kind,i.location,i.subdir,w.snapshot_id,
			w.directory_id,w.generation,w.observed_sha256
		FROM skill_local_watches w INDEXED BY idx_skill_local_watches_enabled
		JOIN skill_imports i ON i.source_uri=w.source_uri AND i.kind='local'
		JOIN skill_snapshots s ON s.id=w.snapshot_id AND s.source_uri=w.source_uri AND s.project_id IS i.project_id
		WHERE w.observed_sha256 IS NOT NULL AND w.source_uri>? AND
			(i.project_id IS NULL OR EXISTS(SELECT 1 FROM projects p WHERE p.id=i.project_id AND p.archived_at IS NULL))
		ORDER BY w.source_uri LIMIT ?`, after, limit(limitCount))
}

func (r repository) SkillImportConflict(project domain.ID, name, uri string) (bool, error) {
	return readOne(r, scanBool, `SELECT EXISTS(SELECT 1 FROM skill_snapshots
        WHERE name=? AND project_id IS ? AND channel_id IS NULL AND source_uri<>? AND `+skillSourcePresent+`)`,
		name, nullZero(project), uri)
}

func (r repository) SkillVersions(project domain.ID, uri string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	return readPage(r, scanSkill, q, func(s domain.SkillSnapshot) []string { return timeKey(s.CreatedAt, s.ID) },
		originalSkillSelect+` AND s.project_id IS ? AND s.source_uri=?`, "s.created_at, s.id",
		project, "", nullZero(project), uri)
}
