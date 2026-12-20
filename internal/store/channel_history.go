package store

import (
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

const historyCredentialValue = `(?:"[^"\n]*"|'[^'\n]*'|[^\s,，。;；]+)`
const historyCookiePair = `[^"'\s=,，。;；]+[ \t]*=[ \t]*` + historyCredentialValue + `?`

var sensitiveHistory = regexp.MustCompile(`(?i)-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)` +
	`|(?:bearer|basic)\s+[a-z0-9._~+/=-]+` +
	`|[a-z_]*cookie["']?\s*[:=：]\s*` + historyCookiePair + `(?:[ \t]*[;；][ \t]*` + historyCookiePair + `)*` +
	`|(?:[a-z_]*(?:token|password|api[_-]?key|secret|authorization|cookie)|密钥|口令|密码|访问令牌)["']?\s*[:=：]\s*(?:(?:bearer|basic|token)\s+)?` + historyCredentialValue +
	`|(?:https?|ssh)://[^\s/]+@[^\s]+|https?://[^\s?#]+[?#][^\s]+` +
	`|(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-|AKIA)[a-z0-9_-]{12,}|eyJ[a-z0-9_-]+\.[a-z0-9_-]+\.[a-z0-9_-]+`)

func publicHistory(text string) string {
	if !sensitiveHistory.MatchString(text) {
		return text
	}
	return sensitiveHistory.ReplaceAllString(text, "[已隐藏凭据]")
}

const historyMessages = `SELECT 'message' AS kind,m.id,m.created_at,m.sender_id AS author,COALESCE(m.task_id,'') AS task,
    COALESCE(m.subarea_id,'') AS subarea,'' AS turn,COALESCE(m.reply_to_message_id,'') AS origin,'' AS report,m.content,0 AS incomplete,m.sequence AS pos,NULL
    FROM messages m WHERE m.project_id=?1 AND m.channel_id=?2 AND m.background=0`

const historyTasks = `SELECT 'task',id,created_at,COALESCE(assignee_member_id,''),id,id,'','','',
    title||char(10)||description||char(10)||requirement,0,0,NULL
    FROM tasks WHERE project_id=?1 AND channel_id=?2`

const historyExperiences = `SELECT 'experience',e.id,e.confirmed_at,'user',COALESCE(e.task_id,''),COALESCE(m.subarea_id,''),
    '',e.original_message_id,COALESCE(e.report_id,''),
    e.problem||char(10)||e.decision||char(10)||e.component||char(10)||e.applicable_version||char(10)||e.conditions||
    CASE WHEN e.retired_at IS NOT NULL THEN char(10)||'已停用 '||e.retired_at||' '||e.replacement_version ELSE '' END,0,0,
    json_object('confirmation_message_id',e.confirmation_message_id,'retired_at',e.retired_at,
        'retirement_message_id',e.retirement_message_id,'retirement_task_id',e.retirement_task_id,'retirement_report_id',e.retirement_report_id)
    FROM project_experiences e JOIN messages m ON m.id=e.original_message_id AND m.project_id=e.project_id AND m.channel_id=e.channel_id
    WHERE e.project_id=?1 AND e.channel_id=?2`

const historyReports = `SELECT 'report',id,created_at,worker_member_id,task_id,task_id,source_turn_id,'',id,summary,0,0,NULL
    FROM task_work_reports WHERE project_id=?1 AND channel_id=?2
    UNION ALL
    SELECT 'report',id,created_at,owner_member_id,task_id,task_id,author_turn_id,notice_message_id,id,summary,0,0,NULL
    FROM task_work_handbacks WHERE project_id=?1 AND channel_id=?2
 UNION ALL
 SELECT 'report',id,created_at,owner_member_id,task_id,task_id,author_turn_id,notice_message_id,id,summary,0,0,NULL
 FROM task_owner_reports WHERE project_id=?1 AND channel_id=?2`

const executionSubarea = `COALESCE(t.task_id,(
    SELECT m.subarea_id FROM deliveries d JOIN messages m ON m.id=d.message_id
    WHERE d.id=t.delivery_id
),'')`

const historyExecutions = `SELECT 'execution',t.id||':'||printf('%06d',COALESCE(step.key,-1)+1),t.created_at,t.member_id,
    COALESCE(t.task_id,''),` + executionSubarea + `,t.id,'','',
    trim(t.state||' '||COALESCE(step.value->>'source','')||' '||COALESCE(step.value->>'kind','')||' '||
    COALESCE(step.value->>'operation','')||' '||COALESCE(step.value->>'name','')||' '||COALESCE(step.value->>'state','')||' '||
    COALESCE(step.value->>'summary','')||' '||COALESCE(step.value->>'started_at','')||' '||COALESCE(step.value->>'finished_at','')),
    t.receipt_json='' OR NULLIF(t.receipt_json,'')->>'finished_at' IS NULL OR COALESCE(NULLIF(t.receipt_json,'')->>'tools_cropped',0) OR COALESCE(step.value->>'uncertain',0),COALESCE(step.key,0),NULL
    FROM turns t LEFT JOIN json_each(NULLIF(t.receipt_json,''),'$.tools') AS step ON true
    WHERE t.project_id=?1 AND t.channel_id=?2
    UNION ALL
    SELECT 'execution',t.id||':explanation',e.created_at,e.member_id,COALESCE(t.task_id,''),` + executionSubarea + `,t.id,'','',e.text,0,2147483647,NULL
    FROM run_explanations e JOIN turns t ON t.id=e.turn_id WHERE e.project_id=?1 AND e.channel_id=?2`

type historyRow struct {
	domain.HistoryRecord
	position int64
}

func scanHistoryRow(row scanner) (h historyRow, err error) {
	err = row.Scan(&h.Kind, &h.ID, when(&h.CreatedAt), &h.SenderID, &h.TaskID, &h.SubareaID, &h.TurnID, &h.OriginalMessageID,
		&h.ReportID, &h.Content, &h.Incomplete, &h.position, jsonInto(&h.ExperienceSources))
	h.SourceID = h.Kind + ":" + string(h.ID)
	clean := publicHistory(h.Content)
	h.Redacted = clean != h.Content
	h.Content = clean
	return
}

func historyKey(h historyRow) []string {
	return []string{stamp(h.CreatedAt), h.Kind, string(h.ID)}
}

func (r repository) ChannelHistory(scope domain.Scope, in domain.ToolReadHistoryInput) (domain.Page[domain.HistoryRecord], error) {
	out := domain.Page[domain.HistoryRecord]{Items: []domain.HistoryRecord{}}
	if in.MessageID != "" {
		if in.SourceID != "" {
			return out, domain.Invalid
		}
		in.SourceID = "message:" + string(in.MessageID)
	}
	if in.AfterSequence != 0 {
		if in.AfterSequence < 0 || in.SourceID != "" || in.Kind != "" && in.Kind != "message" {
			return out, domain.Invalid
		}
		in.Kind = "message"
	}
	kind, id, exact := strings.Cut(in.SourceID, ":")
	if in.Offset < 0 || in.Offset > 0 && !exact || len(in.Query) > 2048 || in.Around < 0 || in.Around > 10 || (in.Around > 0 && !exact) ||
		(in.SourceID != "" && (!exact || id == "" || kind == "" || in.Before != "" || in.Query != "" || in.Kind != "" && kind != in.Kind)) {
		return out, domain.Invalid
	}
	if exact {
		in.Kind = kind
	}
	args := []any{scope.ProjectID, scope.ChannelID}
	terms := strings.Fields(strings.ToLower(in.Query))
	if !exact && in.Kind == "" && len(terms) == 0 {
		in.Kind = "message"
	}
	if len(terms) > 16 {
		return out, domain.Invalid
	}
	var sources []string
	if in.Kind == "" || in.Kind == "message" {
		messages := historyMessages
		if len(terms) > 0 {
			if err := r.syncSearchIndex(); err != nil {
				return out, err
			}
			table, match := historySearchMatch(scope, domain.HistoryQuery{Text: terms[0]})
			if table != "" {
				messages += " AND m.sequence IN (SELECT rowid FROM " + table + " WHERE " + table + " MATCH ?3)"
				args = append(args, match)
			}
		}
		if in.AfterSequence > 0 {
			messages += " AND m.sequence>?"
			args = append(args, in.AfterSequence)
		}
		sources = append(sources, messages)
	}
	if in.Kind == "" || in.Kind == "task" {
		sources = append(sources, historyTasks)
	}
	if in.Kind == "" || in.Kind == "report" {
		sources = append(sources, historyReports)
	}
	if in.Kind == "" || in.Kind == "experience" {
		sources = append(sources, historyExperiences)
	}
	if in.Kind == "" || in.Kind == "execution" {
		sources = append(sources, historyExecutions)
	}
	if len(sources) == 0 {
		return out, domain.Invalid
	}
	records := `WITH records(kind,id,created_at,author,task,subarea,turn,origin,report,content,incomplete,pos,experience_sources) AS (` + strings.Join(sources, " UNION ALL ") + ") "
	query := records + "SELECT * FROM records WHERE 1=1"
	if exact {
		anchor, err := readOne(r, scanHistoryRow, query+" AND id=?", scope.ProjectID, scope.ChannelID, id)
		if err != nil {
			return out, err
		}
		if !anchor.window(in.Offset, 32768) {
			return out, domain.Invalid
		}
		out.Items = append(out.Items, anchor.HistoryRecord)
		if in.Around == 0 {
			return out, nil
		}
		if kind != "execution" && kind != "message" {
			return out, domain.Invalid
		}
		for side, order := range []string{"pos < ? ORDER BY pos DESC", "pos > ? ORDER BY pos ASC"} {
			rows, err := readList(r, scanHistoryRow, query+" AND subarea=? AND turn=? AND "+order+" LIMIT ?", scope.ProjectID, scope.ChannelID, anchor.SubareaID, anchor.TurnID, anchor.position, in.Around)
			if err != nil {
				return out, err
			}
			for _, row := range rows {
				row.window(0, 2048)
				out.Items = append(out.Items, row.HistoryRecord)
			}
			if side == 0 {
				slices.Reverse(out.Items)
			}
		}
		return out, nil
	}
	for _, term := range terms {
		query += " AND instr(lower(content),?)>0"
		args = append(args, term)
	}
	n := in.Limit
	if n <= 0 {
		n = 12
	}
	n = min(n, 50)
	page := domain.PageQuery{Limit: n, Before: in.Before}
	for {
		rows, err := readPage(r, scanHistoryRow, page, historyKey, query, "created_at, kind, id", args...)
		if err != nil {
			return out, err
		}
		for _, row := range rows.Items {
			if row.Redacted && !containsHistoryTerms(row.Content, terms) {
				continue
			}
			row.window(0, 2048)
			out.Items = append(out.Items, row.HistoryRecord)
		}
		out.NextCursor = rows.NextCursor
		if rows.NextCursor == "" || len(out.Items) == n {
			return out, nil
		}
		page.Before = rows.NextCursor
		page.Limit = n - len(out.Items)
	}
}

func containsHistoryTerms(body string, terms []string) bool {
	body = strings.ToLower(body)
	for _, term := range terms {
		if !strings.Contains(body, term) {
			return false
		}
	}
	return true
}

func (h *historyRow) window(offset, size int) bool {
	if offset == 0 && len(h.Content) <= size {
		return true
	}
	text := []rune(h.Content)
	if offset > len(text) {
		return false
	}
	end := min(len(text), offset+size)
	h.Content = string(text[offset:end])
	h.Truncated = offset > 0 || end < len(text)
	if end < len(text) {
		h.NextOffset = end
	}
	return true
}
