package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

//go:embed search_index.sql
var searchIndexSQL string

const searchIndexVersion = "4"
const previousSearchIndexVersion = "3"
const searchIndexBatch = 256

func initializeSearchIndex(db *sql.DB) error {
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r := repository{ctx: ctx, tx: tx}
	var revision string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM schema_meta WHERE key='search_index_revision'`).Scan(&revision); err != nil {
		return err
	}
	switch revision {
	case searchIndexVersion:
	case previousSearchIndexVersion:
		if err := r.exec(`
			INSERT INTO search_message_trigram(search_message_trigram) VALUES('delete-all');
			INSERT INTO search_message_short(search_message_short) VALUES('delete-all');
			INSERT INTO search_skill_trigram(search_skill_trigram) VALUES('delete-all');
			INSERT INTO search_skill_short(search_skill_short) VALUES('delete-all');
			INSERT INTO search_experience_trigram(search_experience_trigram) VALUES('delete-all');
			INSERT INTO search_experience_short(search_experience_short) VALUES('delete-all');
			INSERT OR IGNORE INTO search_pending_messages SELECT sequence FROM messages;
			INSERT OR IGNORE INTO search_pending_skills SELECT id FROM skill_snapshots;
			INSERT OR IGNORE INTO search_pending_experiences SELECT id FROM project_experiences;
			UPDATE schema_meta SET value=? WHERE key='search_index_revision'`, searchIndexVersion); err != nil {
			return err
		}
	default:
		return unrecognizedDatabase(TargetUserVersion)
	}
	if err := r.refreshSearchIndex(); err != nil {
		return err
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

type experienceSearchDocument struct {
	id               domain.ID
	project, channel domain.ID
	fields           [6]string
	present          bool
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
	if err := r.indexPendingSkills(); err != nil {
		return err
	}
	return r.indexPendingExperiences()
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
			d.body = publicHistory(d.body)
			scope := searchScopeHash(d.project, d.channel)
			if err := r.exec(`INSERT OR REPLACE INTO search_message_trigram(rowid,body,scope) VALUES(?,lower(?),?)`, d.sequence, d.body, trigramScopeTerm(scope)); err != nil {
				return err
			}
			if err := r.exec(`INSERT OR REPLACE INTO search_message_short(rowid,terms) VALUES(?,?)`, d.sequence, shortScopeTerm(scope)+shortSearchTerms(d.body)); err != nil {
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
		return r.deleteSearchDocument("search_skill_documents", "skill_id", "search_skill_trigram", "search_skill_short", d.id)
	}
	d.name, d.description = publicHistory(d.name), publicHistory(d.description)
	rowID, err := r.searchDocumentID("search_skill_documents", "skill_id", d.id)
	if err != nil {
		return err
	}
	if err := r.exec(`INSERT OR REPLACE INTO search_skill_trigram(rowid,name,description) VALUES(?,lower(?),lower(?))`, rowID, d.name, d.description); err != nil {
		return err
	}
	return r.exec(`INSERT OR REPLACE INTO search_skill_short(rowid,terms) VALUES(?,?)`, rowID, shortSearchTerms(d.name, d.description))
}

func (r repository) indexPendingExperiences() error {
	for {
		batch, err := readList(r, func(row scanner) (d experienceSearchDocument, err error) {
			err = row.Scan(&d.id, &d.project, &d.channel, &d.fields[0], &d.fields[1], &d.fields[2],
				&d.fields[3], &d.fields[4], &d.fields[5], &d.present)
			return
		}, `SELECT p.experience_id,COALESCE(e.project_id,''),COALESCE(e.channel_id,''),
			COALESCE(e.problem,''),COALESCE(e.decision,''),COALESCE(e.component,''),
			COALESCE(e.applicable_version,''),COALESCE(e.conditions,''),COALESCE(e.replacement_version,''),e.id IS NOT NULL
			FROM search_pending_experiences p LEFT JOIN project_experiences e ON e.id=p.experience_id
			ORDER BY p.experience_id LIMIT ?`, searchIndexBatch)
		if err != nil || len(batch) == 0 {
			return err
		}
		for _, d := range batch {
			if err := r.indexExperienceDocument(d); err != nil {
				return err
			}
		}
		if err := r.exec("DELETE FROM search_pending_experiences WHERE experience_id<=?", batch[len(batch)-1].id); err != nil {
			return err
		}
	}
}

func (r repository) indexExperienceDocument(d experienceSearchDocument) error {
	if !d.present {
		return r.deleteSearchDocument("search_experience_documents", "experience_id", "search_experience_trigram", "search_experience_short", d.id)
	}
	for i, value := range d.fields {
		d.fields[i] = publicHistory(value)
	}
	rowID, err := r.searchDocumentID("search_experience_documents", "experience_id", d.id)
	if err != nil {
		return err
	}
	project, channel := searchScopeHash(d.project, ""), searchScopeHash(d.project, d.channel)
	scope := trigramScopeTerm(project) + " " + trigramScopeTerm(channel)
	if err := r.exec(`INSERT OR REPLACE INTO search_experience_trigram
		(rowid,problem,decision,component,applicable_version,conditions,replacement_version,scope)
		VALUES(?,lower(?),lower(?),lower(?),lower(?),lower(?),lower(?),?)`, rowID,
		d.fields[0], d.fields[1], d.fields[2], d.fields[3], d.fields[4], d.fields[5], scope); err != nil {
		return err
	}
	terms := shortScopeTerm(project) + " " + shortScopeTerm(channel) + shortSearchTerms(d.fields[:]...)
	return r.exec(`INSERT OR REPLACE INTO search_experience_short(rowid,terms) VALUES(?,?)`, rowID, terms)
}

func (r repository) searchDocumentID(table, key string, id domain.ID) (int64, error) {
	var rowID int64
	err := r.tx.QueryRowContext(r.ctx, "INSERT INTO "+table+"("+key+") VALUES(?) ON CONFLICT("+key+
		") DO UPDATE SET "+key+"=excluded."+key+" RETURNING id", id).Scan(&rowID)
	return rowID, dbError(err)
}

func (r repository) deleteSearchDocument(documents, key, trigram, short string, id domain.ID) error {
	for _, table := range []string{trigram, short} {
		if err := r.exec("DELETE FROM "+table+" WHERE rowid=(SELECT id FROM "+documents+" WHERE "+key+"=?)", id); err != nil {
			return err
		}
	}
	return r.exec("DELETE FROM "+documents+" WHERE "+key+"=?", id)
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

func searchLower(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + ('a' - 'A')
	}
	return r
}

func trigramPhrase(text string) string {
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) || utf8.RuneCountInString(text) < 3 {
		return ""
	}
	return `"` + strings.ReplaceAll(strings.Map(searchLower, text), `"`, `""`) + `"`
}

func (r repository) preferSearchPageOrder(vocab, documents, text string, q domain.PageQuery) (bool, error) {
	term := shortSearchPhrase(text)
	if term == "" {
		return false, nil
	}
	var matches, lastDocumentID int64
	err := r.tx.QueryRowContext(r.ctx, "SELECT COALESCE((SELECT doc FROM "+vocab+
		" WHERE term=?),0), COALESCE((SELECT max(id) FROM "+documents+"),0)", term).Scan(&matches, &lastDocumentID)
	if err != nil {
		return false, dbError(err)
	}
	hits := float64(matches)
	return hits*hits > float64(limit(q.Limit)+1)*float64(lastDocumentID), nil
}

func shortSearchGram(first, second rune) uint64 {
	return uint64(first+1)<<21 | uint64(second+1)
}

func shortSearchToken(gram uint64) string {
	var buf [16]byte
	return string(strconv.AppendUint(append(buf[:0], 'g'), gram, 16))
}

func shortSearchTerms(parts ...string) string {
	terms := make(map[uint64]struct{})
	for _, part := range parts {
		previous := rune(-1)
		for _, r := range part {
			r = searchLower(r)
			terms[shortSearchGram(r, -1)] = struct{}{}
			if previous >= 0 {
				terms[shortSearchGram(previous, r)] = struct{}{}
			}
			previous = r
		}
	}
	sorted := make([]uint64, 0, len(terms))
	for term := range terms {
		sorted = append(sorted, term)
	}
	slices.Sort(sorted)
	var tokens strings.Builder
	var buf [16]byte
	for _, term := range sorted {
		tokens.WriteString(" g")
		tokens.Write(strconv.AppendUint(buf[:0], term, 16))
	}
	return tokens.String()
}

func shortSearchPhrase(text string) string {
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > 2 {
		return ""
	}
	return shortSearchPrefix(text)
}

func shortSearchPrefix(text string) string {
	if text == "" {
		return ""
	}
	first, width := utf8.DecodeRuneInString(text)
	second := rune(-1)
	if width < len(text) {
		next, _ := utf8.DecodeRuneInString(text[width:])
		second = searchLower(next)
	}
	return shortSearchToken(shortSearchGram(searchLower(first), second))
}

func fuzzySearchMatch(s domain.Scope, terms []string) (table, match string) {
	const maxTokens = 8
	seen := make(map[rune]struct{})
	var wide, ascii []string
	for _, term := range terms {
		if !utf8.ValidString(term) || strings.ContainsRune(term, 0) {
			return "", ""
		}
		for _, r := range term {
			if r <= unicode.MaxASCII {
				r = searchLower(r)
				if _, ok := seen[r]; ok {
					continue
				}
				seen[r] = struct{}{}
				if len(ascii) < maxTokens {
					ascii = append(ascii, shortSearchToken(shortSearchGram(r, -1)))
				}
				continue
			}
			if unicode.ToLower(r) != r || unicode.ToUpper(r) != r {
				continue
			}
			if _, ok := seen[r]; ok {
				continue
			}
			seen[r] = struct{}{}
			if len(wide) < maxTokens {
				wide = append(wide, shortSearchToken(shortSearchGram(r, -1)))
			}
		}
	}
	tokens := wide
	if need := maxTokens - len(tokens); need > 0 {
		tokens = append(tokens, ascii[:min(len(ascii), need)]...)
	}
	if len(tokens) == 0 {
		return "", ""
	}
	return "search_message_short", strings.Join(tokens, " AND ") + " AND " + shortScopeTerm(searchScopeHash(s.ProjectID, s.ChannelID))
}

func matchesFuzzyTerms(content string, terms []string) bool {
	haystack := strings.ToLower(publicHistory(content))
	var hRunes []rune
	for _, term := range terms {
		needle := strings.ToLower(term)
		if strings.Contains(haystack, needle) {
			continue
		}
		tRunes := []rune(needle)
		if len(tRunes) < 2 || len(tRunes) > 32 {
			return false
		}
		if hRunes == nil {
			if utf8.RuneCountInString(haystack) > 16384 {
				return false
			}
			hRunes = []rune(haystack)
		}
		if !matchesTightSubsequence(hRunes, tRunes) {
			return false
		}
	}
	return true
}

func matchesTightSubsequence(haystack, needle []rune) bool {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return false
	}
	const maxGap = 6
	maxSpan := len(needle) * 4
	for start := 0; start <= len(haystack)-len(needle); start++ {
		if haystack[start] != needle[0] {
			continue
		}
		prev := start
		ok := true
		for ni := 1; ni < len(needle); ni++ {
			end := min(len(haystack)-1, prev+1+maxGap)
			found := -1
			for pos := prev + 1; pos <= end; pos++ {
				if haystack[pos] == needle[ni] {
					found = pos
					break
				}
			}
			if found < 0 {
				ok = false
				break
			}
			prev = found
		}
		if ok && prev-start+1 <= maxSpan {
			return true
		}
	}
	return false
}
