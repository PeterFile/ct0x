package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

//go:embed search_index.sql
var searchIndexSQL string

const searchIndexRevision = "1/"
const searchIndexVersion = searchIndexRevision + unicode.Version
const searchIndexBatch = 256

const enqueueSearchSources = `
	INSERT OR IGNORE INTO search_pending_messages(sequence) SELECT sequence FROM messages;
	INSERT OR IGNORE INTO search_pending_skills(skill_id) SELECT id FROM skill_snapshots;
`

const resetSearchIndex = `
	INSERT INTO search_message_trigram(search_message_trigram) VALUES('delete-all');
	INSERT INTO search_message_han(search_message_han) VALUES('delete-all');
	INSERT INTO search_skill_trigram(search_skill_trigram) VALUES('delete-all');
	INSERT INTO search_skill_han(search_skill_han) VALUES('delete-all');
`

func initializeSearchIndex(db *sql.DB) error {
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var version string
	err = tx.QueryRowContext(ctx, "SELECT value FROM schema_meta WHERE key='search_index_revision'").Scan(&version)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, searchIndexSQL); err != nil {
			return err
		}
	case err != nil:
		return err
	case version == searchIndexVersion:
	case strings.HasPrefix(version, searchIndexRevision):
		if _, err := tx.ExecContext(ctx, resetSearchIndex); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w：未知的检索索引版本 %q", domain.Invalid, version)
	}
	if version != searchIndexVersion {
		if _, err := tx.ExecContext(ctx, enqueueSearchSources); err != nil {
			return err
		}
	}
	r := repository{ctx: ctx, tx: tx}
	if err := r.refreshSearchIndex(); err != nil {
		return err
	}
	if version != searchIndexVersion {
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_meta(key,value) VALUES('search_index_revision',?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, searchIndexVersion); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type messageSearchDocument struct {
	sequence         int64
	project, channel domain.ID
	body             string
}

type skillSearchDocument struct {
	id                domain.ID
	name, description string
	present           bool
}

func (r repository) syncSearchIndex() error {
	if r.searchDirty == nil || !*r.searchDirty {
		return nil
	}
	if err := r.refreshSearchIndex(); err != nil {
		return err
	}
	*r.searchDirty = false
	return nil
}

func (r repository) refreshSearchIndex() error {
	if err := r.indexPendingMessages(); err != nil {
		return err
	}
	return r.indexPendingSkills()
}

func (r repository) indexPendingMessages() error {
	for {
		batch, err := readList(r, func(row scanner) (d messageSearchDocument, err error) {
			err = row.Scan(&d.sequence, &d.project, &d.channel, &d.body)
			return
		}, `SELECT m.sequence,m.project_id,m.channel_id,m.content
			FROM search_pending_messages p CROSS JOIN messages m ON m.sequence=p.sequence
			ORDER BY p.sequence LIMIT ?`, searchIndexBatch)
		if err != nil || len(batch) == 0 {
			return err
		}
		for _, d := range batch {
			scope := searchScopeHash(d.project, d.channel)
			if err := r.exec(`INSERT OR REPLACE INTO search_message_trigram(rowid,body,scope) VALUES(?,lower(?),?)`, d.sequence, d.body, trigramScopeTerm(scope)); err != nil {
				return err
			}
			if err := r.exec(`INSERT OR REPLACE INTO search_message_han(rowid,terms) VALUES(?,?)`, d.sequence, shortScopeTerm(scope)+hanSearchTerms(d.body)); err != nil {
				return err
			}
		}
		if err := r.exec("DELETE FROM search_pending_messages WHERE sequence<=?", batch[len(batch)-1].sequence); err != nil {
			return err
		}
	}
}

func (r repository) indexPendingSkills() error {
	for {
		batch, err := readList(r, func(row scanner) (d skillSearchDocument, err error) {
			err = row.Scan(&d.id, &d.name, &d.description, &d.present)
			return
		}, `SELECT p.skill_id,COALESCE(s.name,''),COALESCE(json_extract(s.metadata_json,'$.description'),''),s.id IS NOT NULL
			FROM search_pending_skills p LEFT JOIN skill_snapshots s ON s.id=p.skill_id
			ORDER BY p.skill_id LIMIT ?`, searchIndexBatch)
		if err != nil || len(batch) == 0 {
			return err
		}
		for _, d := range batch {
			if err := r.indexSkillDocument(d); err != nil {
				return err
			}
		}
		if err := r.exec("DELETE FROM search_pending_skills WHERE skill_id<=?", batch[len(batch)-1].id); err != nil {
			return err
		}
	}
}

func (r repository) indexSkillDocument(d skillSearchDocument) error {
	if !d.present {
		for _, table := range []string{"search_skill_trigram", "search_skill_han"} {
			if err := r.exec("DELETE FROM "+table+" WHERE rowid=(SELECT id FROM search_skill_documents WHERE skill_id=?)", d.id); err != nil {
				return err
			}
		}
		return r.exec("DELETE FROM search_skill_documents WHERE skill_id=?", d.id)
	}
	var rowID int64
	if err := r.tx.QueryRowContext(r.ctx, `INSERT INTO search_skill_documents(skill_id) VALUES(?)
		ON CONFLICT(skill_id) DO UPDATE SET skill_id=excluded.skill_id RETURNING id`, d.id).Scan(&rowID); err != nil {
		return dbError(err)
	}
	if err := r.exec(`INSERT OR REPLACE INTO search_skill_trigram(rowid,name,description) VALUES(?,lower(?),lower(?))`, rowID, d.name, d.description); err != nil {
		return err
	}
	return r.exec(`INSERT OR REPLACE INTO search_skill_han(rowid,terms) VALUES(?,?)`, rowID, hanSearchTerms(d.name, d.description))
}

func searchScopeHash(project, channel domain.ID) [32]byte {
	data := strconv.AppendQuote(nil, string(project))
	return sha256.Sum256(strconv.AppendQuote(data, string(channel)))
}

func trigramScopeTerm(scope [32]byte) string {
	var points [3]rune
	for i := range points {
		value := uint16(scope[i*2])<<8 | uint16(scope[i*2+1])
		points[i] = 0xf0000 + rune(value%65534)
	}
	return string(points[:])
}

func shortScopeTerm(scope [32]byte) string {
	return "s" + hex.EncodeToString(scope[:8])
}

func trigramPhrase(text string) string {
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) || utf8.RuneCountInString(text) < 3 {
		return ""
	}
	return `"` + strings.ReplaceAll(strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, text), `"`, `""`) + `"`
}

func hanSearchTerm(first, second rune) string {
	var buf [16]byte
	term := strconv.AppendInt(append(buf[:0], 'h'), int64(first), 16)
	if second != 0 {
		term = strconv.AppendInt(append(term, 'x'), int64(second), 16)
	}
	return string(term)
}

func hanSearchTerms(parts ...string) string {
	terms := make(map[string]struct{})
	for _, part := range parts {
		var previous rune
		for _, r := range part {
			if !unicode.Is(unicode.Han, r) {
				previous = 0
				continue
			}
			terms[hanSearchTerm(r, 0)] = struct{}{}
			if previous != 0 {
				terms[hanSearchTerm(previous, r)] = struct{}{}
			}
			previous = r
		}
	}
	sorted := make([]string, 0, len(terms))
	for term := range terms {
		sorted = append(sorted, term)
	}
	slices.Sort(sorted)
	if len(sorted) == 0 {
		return ""
	}
	return " " + strings.Join(sorted, " ")
}

func shortHanPhrase(text string) string {
	if text == "" || utf8.RuneCountInString(text) > 2 {
		return ""
	}
	var chars [2]rune
	var n int
	for _, r := range text {
		if !unicode.Is(unicode.Han, r) {
			return ""
		}
		chars[n] = r
		n++
	}
	return hanSearchTerm(chars[0], chars[1])
}
