package store

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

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

func invalidHistory(format string, args ...any) error {
	return domain.Problem{Code: domain.Invalid, Message: fmt.Sprintf(format, args...)}
}

func (r repository) ChannelHistory(scope domain.Scope, in domain.ToolReadHistoryInput) (domain.Page[domain.HistoryRecord], error) {
	out := domain.Page[domain.HistoryRecord]{Items: []domain.HistoryRecord{}}
	if in.MessageID != "" && in.SourceID != "" {
		return out, invalidHistory("参数 message_id 与 source_id 不能同时提供，请只保留其中一个（读取消息推荐直接传 message_id）")
	}
	if in.AfterSequence < 0 {
		return out, invalidHistory("参数 after_sequence 不能为负数，当前值为 %d", in.AfterSequence)
	}
	if in.AfterSequence > 0 {
		if in.MessageID != "" {
			return out, invalidHistory("参数 after_sequence 不能与 message_id 同时使用；按序号增量拉取公开消息时请省略 message_id")
		}
		if in.SourceID != "" {
			return out, invalidHistory("参数 after_sequence 不能与 source_id 同时使用；按序号增量拉取公开消息时请省略 source_id")
		}
		if in.Kind != "" && in.Kind != "message" {
			return out, invalidHistory("参数 after_sequence 仅支持读取公开消息，不能与 kind=%q 同时使用；请将 kind 设为 message 或省略 kind", in.Kind)
		}
		in.Kind = "message"
	}
	if in.Offset < 0 {
		return out, invalidHistory("参数 offset 不能为负数，当前值为 %d", in.Offset)
	}
	if in.Around < 0 || in.Around > 10 {
		return out, invalidHistory("参数 around 超出允许范围：当前值为 %d，允许范围为 0 到 10", in.Around)
	}
	if len(in.Query) > 2048 {
		return out, invalidHistory("参数 query 超过 2048 UTF-8 字节上限（当前 %d 字节），请缩短检索词", len(in.Query))
	}
	if in.Limit < 0 || in.Limit > 50 {
		return out, invalidHistory("参数 limit 超出允许范围：当前值为 %d，允许范围为 1 到 50", in.Limit)
	}
	fromMessageID := in.MessageID != ""
	if fromMessageID {
		in.SourceID = "message:" + string(in.MessageID)
	}
	kind, id, exact := strings.Cut(in.SourceID, ":")
	if in.SourceID != "" {
		if !exact || kind == "" || id == "" {
			return out, invalidHistory("参数 source_id=%q 格式无效，必须使用 <kind>:<id> 格式（如 message:<id>、task:<id>、report:<id>、execution:<id>、experience:<id>）", in.SourceID)
		}
		if in.Before != "" {
			return out, invalidHistory("精确读取单条记录时（已提供 source_id 或 message_id），不能同时传入分页参数 before，请移除 before")
		}
		if in.Query != "" {
			return out, invalidHistory("精确读取单条记录时（已提供 source_id 或 message_id），不能同时传入检索参数 query；全文检索请省略 source_id 和 message_id")
		}
		if in.Kind != "" && kind != in.Kind {
			return out, invalidHistory("参数 source_id 的类型 %q 与 kind=%q 不一致，请省略 kind 或保持二者一致", kind, in.Kind)
		}
		in.Kind = kind
	}
	if in.Offset > 0 && !exact {
		return out, invalidHistory("参数 offset 仅用于精确读取单条长记录，必须同时提供 source_id 或 message_id")
	}
	if in.Around > 0 && !exact {
		return out, invalidHistory("参数 around 仅用于查看指定记录的上下文，必须同时提供 source_id 或 message_id")
	}
	args := []any{scope.ProjectID, scope.ChannelID}
	terms := strings.Fields(strings.ToLower(in.Query))
	if !exact && in.Kind == "" && len(terms) == 0 {
		in.Kind = "message"
	}
	if len(terms) > 16 {
		return out, invalidHistory("参数 query 包含 %d 个检索词，超过最多 16 个词的限制，请精简关键词", len(terms))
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
		if exact && !fromMessageID {
			return out, invalidHistory("参数 source_id 的类型前缀 %q 无效，允许前缀为：message、task、report、execution、experience", kind)
		}
		return out, invalidHistory("参数 kind=%q 无效，允许值为：message、task、report、execution、experience", in.Kind)
	}
	records := `WITH records(kind,id,created_at,author,task,subarea,turn,origin,report,content,incomplete,pos,experience_sources) AS (` + strings.Join(sources, " UNION ALL ") + ") "
	query := records + "SELECT * FROM records WHERE 1=1"
	if exact {
		anchor, err := readOne(r, scanHistoryRow, query+" AND id=?", scope.ProjectID, scope.ChannelID, id)
		if err != nil {
			return out, err
		}
		totalRunes := utf8.RuneCountInString(anchor.Content)
		if !anchor.window(in.Offset, 32768) {
			return out, invalidHistory("参数 offset=%d 超出记录字符长度（共 %d 个字符），请使用不超过记录长度的 offset 或上一次返回的 next_offset", in.Offset, totalRunes)
		}
		out.Items = append(out.Items, anchor.HistoryRecord)
		if in.Around == 0 {
			return out, nil
		}
		if kind != "execution" && kind != "message" {
			return out, invalidHistory("参数 around 仅支持 message 和 execution 类型记录，当前记录类型为 %q，请移除 around 参数", kind)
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
			if errors.Is(err, domain.Invalid) && page.Before != "" {
				return out, invalidHistory("参数 before 分页游标无效，请直接传入上一次返回的 next_cursor 或省略 before")
			}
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
