package store

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

const artifactSchema = `
CREATE TABLE IF NOT EXISTS run_artifacts (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	id TEXT NOT NULL UNIQUE,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	run_id TEXT NOT NULL,
	root_key TEXT NOT NULL CHECK(root_key<>''),
	artifact_id TEXT NOT NULL,
	version INTEGER NOT NULL CHECK(version>0),
	repository_id TEXT NOT NULL,
	repository_name TEXT NOT NULL,
	tree_id TEXT NOT NULL,
	file_key TEXT NOT NULL,
	source TEXT NOT NULL,
	attribution TEXT NOT NULL,
	path TEXT NOT NULL CHECK(path<>''),
	old_path TEXT NOT NULL,
	size INTEGER NOT NULL CHECK(size>=0),
	digest TEXT NOT NULL,
	unavailable TEXT NOT NULL,
	deleted INTEGER NOT NULL,
	private INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	manifest TEXT NOT NULL,
	chunks_json TEXT NOT NULL CHECK(json_valid(chunks_json)),
	UNIQUE(run_id,root_key,path),
	UNIQUE(artifact_id,version),
	FOREIGN KEY(run_id,project_id,channel_id) REFERENCES turns(id,project_id,channel_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX IF NOT EXISTS idx_artifacts_recent ON run_artifacts(project_id,seq);
CREATE INDEX IF NOT EXISTS idx_artifacts_path ON run_artifacts(project_id,root_key,path,seq);
CREATE TABLE IF NOT EXISTS run_artifact_roots (
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	run_id TEXT NOT NULL,
	root_key TEXT NOT NULL CHECK(root_key<>''),
	previous_root_key TEXT NOT NULL CHECK(previous_root_key<>'' AND previous_root_key<>root_key),
	PRIMARY KEY(project_id,root_key),
	FOREIGN KEY(run_id,project_id,channel_id) REFERENCES turns(id,project_id,channel_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_artifacts_repo ON run_artifacts(project_id,repository_id,seq);
CREATE TABLE IF NOT EXISTS artifact_resources (
	version_id TEXT NOT NULL REFERENCES run_artifacts(id) ON DELETE CASCADE,
	path TEXT NOT NULL CHECK(path<>''),
	size INTEGER NOT NULL CHECK(size>=0),
	digest TEXT NOT NULL,
	unavailable TEXT NOT NULL,
	chunks_json TEXT NOT NULL CHECK(json_valid(chunks_json)),
	PRIMARY KEY(version_id,path)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_artifact_resource_path ON artifact_resources(path,version_id);`

const activeArtifacts = `
	JOIN projects p ON p.id=x.project_id AND p.workspace_id=? AND p.archived_at IS NULL
	JOIN channel_labels c ON c.id=x.channel_id AND c.project_id=x.project_id AND c.archived_at IS NULL`

func (r repository) LinkArtifactRoots(t domain.Turn, root, prior string) error {
	return r.change(`INSERT INTO run_artifact_roots(project_id,channel_id,run_id,root_key,previous_root_key)
		VALUES(?,?,?,?,?) ON CONFLICT(project_id,root_key) DO UPDATE SET previous_root_key=excluded.previous_root_key
		WHERE run_id=excluded.run_id AND previous_root_key=excluded.previous_root_key`, domain.Conflict,
		t.ProjectID, t.ChannelID, t.ID, root, prior)
}

const artifactRoots = `WITH RECURSIVE roots(key) AS (
	VALUES(?)
	UNION
	SELECT x.previous_root_key FROM roots r JOIN run_artifact_roots x ON x.root_key=r.key
	JOIN channels c ON c.id=x.channel_id AND c.project_id=x.project_id AND c.archived_at IS NULL
	WHERE x.project_id=?
) `

type artifactHead struct {
	id       domain.ID
	version  int
	digest   string
	manifest string
	private  bool
}

func (r repository) artifactParent(projectID domain.ID, v domain.ArtifactVersion) (artifactHead, error) {
	if v.Created && v.OldPath == "" || v.Attribution == "conflict" {
		return artifactHead{}, nil
	}
	root, path := cmp.Or(v.PreviousRootKey, v.RootKey), cmp.Or(v.OldPath, v.Path)
	previous, err := readOne(r, func(row scanner) (h artifactHead, err error) {
		err = row.Scan(&h.id, &h.version, &h.digest, &h.manifest, &h.private)
		return
	}, artifactRoots+`SELECT x.artifact_id,x.version,x.digest,x.manifest,x.private FROM run_artifacts x`+activeArtifacts+`
		WHERE x.seq=(SELECT max(seq) FROM run_artifacts WHERE project_id=? AND root_key IN (SELECT key FROM roots) AND path=?)
		AND x.deleted=0 AND x.attribution<>'conflict'
		AND NOT EXISTS(SELECT 1 FROM run_artifacts n WHERE n.artifact_id=x.artifact_id AND n.version>x.version)`,
		root, projectID, defaultWorkspaceID, projectID, path)
	if errors.Is(err, domain.NotFound) {
		return artifactHead{}, nil
	}
	if err != nil {
		return artifactHead{}, err
	}
	if v.PreviousDigest != "" && previous.digest != v.PreviousDigest ||
		v.OldPath != "" && v.PreviousDigest == "" && (previous.digest == "" || previous.digest != v.Digest) {
		return artifactHead{}, nil
	}
	return previous, nil
}

func (r repository) InsertArtifactVersions(t domain.Turn, versions []domain.ArtifactVersion) error {
	for _, v := range versions {
		head, err := r.artifactParent(t.ProjectID, v)
		if err != nil {
			return err
		}
		slices.SortFunc(v.Resources, func(a, b domain.ArtifactResource) int { return strings.Compare(a.Path, b.Path) })
		sum := sha256.Sum256([]byte(jsonArray(v.Resources)))
		manifest := hex.EncodeToString(sum[:])
		if v.Digest != "" && !v.Deleted && v.Unavailable == "" && v.PreviousRootKey == "" && v.OldPath == "" &&
			v.Digest == head.digest && head.manifest == manifest && v.Private == head.private {
			continue
		}
		if v.ID == "" {
			v.ID = domain.ID(rand.Text())
		}
		result, err := r.tx.ExecContext(r.ctx, `INSERT INTO run_artifacts
			(id,project_id,channel_id,run_id,root_key,artifact_id,version,repository_id,repository_name,tree_id,
			file_key,source,attribution,path,old_path,size,digest,unavailable,deleted,private,created_at,manifest,chunks_json)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(run_id,root_key,path) DO NOTHING`,
			v.ID, t.ProjectID, t.ChannelID, t.ID, v.RootKey, cmp.Or(head.id, v.ID), head.version+1, v.RepositoryID, v.RepositoryName,
			v.TreeID, v.FileKey, v.Source, cmp.Or(v.Attribution, "observed"), v.Path, v.OldPath, v.Size, v.Digest,
			v.Unavailable, v.Deleted, v.Private, stamp(t.UpdatedAt), manifest, jsonArray(v.Chunks))
		if err != nil {
			return dbError(err)
		}
		added, err := result.RowsAffected()
		if err != nil {
			return dbError(err)
		}
		if added == 0 {
			continue
		}
		for _, resource := range v.Resources {
			if err := r.exec(`INSERT INTO artifact_resources(version_id,path,size,digest,unavailable,chunks_json)
				VALUES(?,?,?,?,?,?)`, v.ID, resource.Path, resource.Size, resource.Digest, resource.Unavailable, jsonArray(resource.Chunks)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r repository) ArtifactEntrypoints(projectID domain.ID, rootKey string, changed []string) ([]string, error) {
	if len(changed) == 0 {
		return nil, nil
	}
	return readList(r, func(row scanner) (path string, err error) {
		err = row.Scan(&path)
		return
	}, artifactRoots+`SELECT DISTINCT x.path FROM artifact_resources a JOIN run_artifacts x ON x.id=a.version_id`+activeArtifacts+`
		WHERE x.project_id=? AND x.root_key IN (SELECT key FROM roots) AND x.deleted=0 AND x.attribution<>'conflict'
			AND a.path IN (SELECT value FROM json_each(?))
			AND NOT EXISTS(SELECT 1 FROM run_artifacts n WHERE n.artifact_id=x.artifact_id AND n.version>x.version)
			AND NOT EXISTS(SELECT 1 FROM run_artifacts n WHERE n.project_id=x.project_id AND n.root_key IN (SELECT key FROM roots) AND n.path=x.path AND n.seq>x.seq)
		ORDER BY x.path`, rootKey, projectID, defaultWorkspaceID, projectID, asJSON(changed))
}

const artifactFields = `SELECT x.seq,x.id,x.project_id,x.channel_id,x.artifact_id,x.version,x.created_at,x.root_key,x.repository_id,x.repository_name,
	x.tree_id,x.run_id,x.file_key,x.source,x.attribution,x.path,x.old_path,x.size,x.digest,x.unavailable,x.deleted,x.private,
	c.name AS channel_name,t.member_id,m.name AS member_name,coalesce(t.task_id,'') AS task_id,coalesce(k.title,'') AS task_title,
	d.message_id AS trigger_message_id,coalesce(nullif(rc.reply_message_id,''),t.reply_message_id) AS reply_message_id,
	coalesce(reply.subarea_id,'') AS subarea_id,coalesce(msg.subarea_id,'') AS trigger_subarea_id`

const artifactSource = ` FROM run_artifacts x` + activeArtifacts + `
	JOIN turns t ON t.id=x.run_id AND t.project_id=x.project_id AND t.channel_id=x.channel_id
	JOIN deliveries d ON d.id=t.delivery_id AND d.project_id=t.project_id AND d.channel_id=t.channel_id
	JOIN messages msg ON msg.id=d.message_id AND msg.project_id=t.project_id AND msg.channel_id=t.channel_id
	JOIN channel_members m ON m.id=t.member_id AND m.project_id=t.project_id AND m.channel_id=t.channel_id
	LEFT JOIN tasks k ON k.id=t.task_id AND k.project_id=t.project_id AND k.channel_id=t.channel_id
	LEFT JOIN run_changes rc ON rc.turn_id=t.id
	LEFT JOIN messages reply ON reply.id=coalesce(nullif(rc.reply_message_id,''),t.reply_message_id)
		AND reply.project_id=t.project_id AND reply.channel_id=t.channel_id
	WHERE x.project_id=?`

type artifactRow struct {
	seq int64
	domain.ArtifactVersion
}

func scanArtifact(row scanner, content bool) (v artifactRow, err error) {
	fields := []any{&v.seq, &v.ID, &v.ProjectID, &v.ChannelID, &v.ArtifactID, &v.Version, when(&v.CreatedAt), &v.RootKey, &v.RepositoryID, &v.RepositoryName,
		&v.TreeID, &v.RunID, &v.FileKey, &v.Source, &v.Attribution, &v.Path, &v.OldPath, &v.Size, &v.Digest, &v.Unavailable, &v.Deleted, &v.Private,
		&v.ChannelName, &v.MemberID, &v.MemberName, &v.TaskID, &v.TaskTitle, &v.TriggerMessageID, &v.ReplyMessageID, &v.SubareaID, &v.TriggerSubareaID}
	if content {
		fields = append(fields, jsonInto(&v.Chunks))
	}
	err = row.Scan(fields...)
	return
}

func (r repository) ArtifactVersion(projectID, versionID domain.ID) (domain.ArtifactVersion, error) {
	v, err := readOne(r, func(row scanner) (artifactRow, error) { return scanArtifact(row, true) },
		artifactFields+`,x.chunks_json`+artifactSource+` AND x.id=?`, defaultWorkspaceID, projectID, versionID)
	if err != nil {
		return domain.ArtifactVersion{}, err
	}
	v.Resources, err = readList(r, scanArtifactFile, `SELECT path,size,digest,unavailable,chunks_json FROM artifact_resources WHERE version_id=? ORDER BY path`, v.ID)
	return v.ArtifactVersion, err
}

func scanArtifactFile(row scanner) (a domain.ArtifactResource, err error) {
	err = row.Scan(&a.Path, &a.Size, &a.Digest, &a.Unavailable, jsonInto(&a.Chunks))
	return
}

func (r repository) ArtifactFile(projectID, versionID domain.ID, resource string) (domain.ArtifactResource, error) {
	const available = ` WHERE x.project_id=? AND x.id=? AND x.deleted=0 AND x.unavailable='' AND x.digest<>''`
	if resource == "" {
		return readOne(r, scanArtifactFile, `SELECT x.path,x.size,x.digest,x.unavailable,x.chunks_json FROM run_artifacts x`+activeArtifacts+available, defaultWorkspaceID, projectID, versionID)
	}
	return readOne(r, scanArtifactFile, `SELECT a.path,a.size,a.digest,a.unavailable,a.chunks_json
		FROM run_artifacts x JOIN artifact_resources a ON a.version_id=x.id`+activeArtifacts+available+
		` AND a.path=? AND a.unavailable='' AND a.digest<>''`, defaultWorkspaceID, projectID, versionID, resource)
}

func (r repository) ArtifactVersions(scope domain.Scope, q domain.ArtifactQuery) (domain.Page[domain.ArtifactVersion], error) {
	query, args := optionalFilter(artifactFields+artifactSource, "x.channel_id", scope.ChannelID, []any{defaultWorkspaceID, scope.ProjectID})
	query, args = optionalFilter(query, "x.artifact_id", q.ArtifactID, args)
	query, args = optionalFilter(query, "x.run_id", q.RunID, args)
	query, args = optionalFilter(query, "t.task_id", q.TaskID, args)
	query, args = optionalFilter(query, "t.member_id", q.MemberID, args)
	query, args = optionalFilter(query, "x.repository_id", q.RepositoryID, args)
	query, args = optionalFilter(query, "x.file_key", domain.ID(q.FileKey), args)
	if term := strings.TrimSpace(q.Query); term != "" {
		query += ` AND instr(lower(x.path||char(10)||x.old_path||char(10)||x.repository_name||char(10)||c.name||char(10)||
			m.name||char(10)||coalesce(k.title,'')||char(10)||x.run_id),lower(?))>0`
		args = append(args, term)
	}
	query = `WITH matches AS NOT MATERIALIZED (` + query + `) SELECT * FROM matches v WHERE 1`
	if q.ArtifactID == "" {
		query += ` AND NOT EXISTS(SELECT 1 FROM matches n WHERE n.artifact_id=v.artifact_id AND n.version>v.version)`
	}
	page, err := readPage(r, func(row scanner) (artifactRow, error) { return scanArtifact(row, false) }, q.PageQuery,
		func(v artifactRow) []string { return []string{strconv.FormatInt(v.seq, 10)} }, query, "v.seq", args...)
	if err != nil {
		return domain.Page[domain.ArtifactVersion]{}, err
	}
	result := domain.Page[domain.ArtifactVersion]{Items: make([]domain.ArtifactVersion, len(page.Items)), NextCursor: page.NextCursor}
	for i, v := range page.Items {
		result.Items[i] = v.ArtifactVersion
	}
	return result, nil
}
