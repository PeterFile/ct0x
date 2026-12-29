import { t } from "../../i18n/tasks";
import type { TaskDraft } from "./task-draft";
import { Icon } from "../../Icon";
import type { Message, Scope } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { SelectField } from "../../ui/FormControls";
import { Data } from "../../ui/ReadState";
import { channelPath, usePage, type PanelContext } from "./shared";

export type TaskSource = Pick<Message, "id" | "sequence">;

const MAX_SOURCE_TITLE_CHARS = 24;
const TRAILING_PUNCTUATION = /[\s。！？；，、：:,.!?;…~～\-–—/]+$/u;
const LEADING_DECORATION = /^(?:#{1,6}\s+|>\s+|[-*•]\s+)/u;
const LEADING_LABEL = /^(?:(?:目标|任务|需求|问题|背景|说明|备注|待办|注意|提示|标题|主题|结论|建议|计划|缺陷)\s*[:：]\s*|[A-Za-z][A-Za-z0-9_-]{1,11}(?:\([^)\s]{1,16}\))?!?(?::\s+|\s*：\s*))/u;
const SENTENCE_SEPARATOR = /[。！？；!?;]|(?:\.(?=\s|$))/u;
const CLAUSE_SEPARATOR = /[，；：]|(?:[,:](?=\s|$))|(?:\s+[—–-]\s+)/u;

function trimTrailingPunctuation(text: string): string {
  return text.trim().replace(TRAILING_PUNCTUATION, "").trim();
}

function clampTitle(text: string): string {
  const chars = Array.from(text);
  if (chars.length <= MAX_SOURCE_TITLE_CHARS) return trimTrailingPunctuation(text);
  const sliced = chars.slice(0, MAX_SOURCE_TITLE_CHARS).join("");
  const lastSpace = sliced.lastIndexOf(" ");
  const bounded = lastSpace >= Math.floor(MAX_SOURCE_TITLE_CHARS / 2) ? sliced.slice(0, lastSpace) : sliced;
  return trimTrailingPunctuation(bounded);
}

export function summarizeTaskSourceTitle(content: string): string {
  const firstLine = content
    .split(/\r?\n/)
    .map(line => line.trim())
    .find(Boolean);
  if (!firstLine) return "";
  const normalized = firstLine.replace(/\s+/g, " ").replace(LEADING_DECORATION, "").trim();
  if (!normalized) return "";
  const unlabeled = normalized.replace(LEADING_LABEL, "").trim();
  const base = unlabeled || normalized;
  const sentence = base.split(SENTENCE_SEPARATOR)[0] ?? base;
  const cleanSentence = trimTrailingPunctuation(sentence);
  if (!cleanSentence) return clampTitle(base);
  if (Array.from(cleanSentence).length <= MAX_SOURCE_TITLE_CHARS) return cleanSentence;
  const clauses = cleanSentence.split(CLAUSE_SEPARATOR).map(trimTrailingPunctuation).filter(Boolean);
  if (clauses.length > 1) {
    const firstClause = clauses[0];
    const firstLen = Array.from(firstClause).length;
    if (firstLen >= 4 && firstLen <= MAX_SOURCE_TITLE_CHARS) return firstClause;
    if (firstLen < 4) return clampTitle(clauses[1]);
    return clampTitle(firstClause);
  }
  return clampTitle(cleanSentence);
}

export function TaskSourceLink({ context, source }: {
  context: PanelContext;
  source?: TaskSource;
}) {
  const scope = context.scope;
  if (!source || !scope?.channel_id) return null;
  const origin = { project_id: scope.project_id, channel_id: scope.channel_id, message_id: source.id };
  return <small className="task-source-link">
    {t("草稿来源")} {context.onMessageJump ? <Button type="button" variant="link" onClick={() => context.onMessageJump?.(origin)}>
      {t("回看原话 #{0}", source.sequence)}
    </Button> : t("原话 #{0}", source.sequence)}
  </small>;
}

function excerpt(content: string) {
  const text = Array.from(content.trim().replace(/\s+/g, " "));
  return text.length > 40 ? text.slice(0, 40).join("") + "…" : text.join("");
}

export function TaskSourcePicker({ context, draft, change, onPick }: {
  context: PanelContext;
  draft: TaskDraft;
  change: (values: Partial<TaskDraft>) => void;
  onPick: (message: Message) => void;
}) {
  const scope = context.scope as Scope;
  const open = !!draft.sourceOpen;
  const page = usePage<Message>({ ...context, revision: context.messageRevision ?? context.revision },
    open ? channelPath(scope) + "/history?limit=20" : "", draft.before, true, t("下一页消息"), t("回到最新一页"));
  const messages = page.data?.items.filter(message => message.sender_id === "user" && message.source_kind === "local_user_chat" &&
    message.channel_id === scope.channel_id && message.project_id === scope.project_id && message.content.trim()) ?? [];
  const source = messages.find(message => message.id === draft.preview);
  const updated = draft.title.trim() ? t("替换已有目标") : t("填入目标");
  const description = draft.description?.trim() ? t("保留现有说明") : t("同时将原文填入说明");
  return <Disclosure variant="plain" className="task-source" open={open}
    onOpenChange={sourceOpen => change({ sourceOpen, submitted: draft.submitted })}
    label={<><Icon name="thread" size={14} /><span>{t("从频道原话填写")}</span></>}>
    {open && <div className="task-source-body">
      <Data {...page} label={t("频道原话")}>
        {messages.length ? <div className="ws-stack">
          <SelectField label={t("本频道中你发过的消息")} name="source" selected={source?.id ?? ""}
            onChange={preview => change({ preview, before: page.before })}
            options={messages.map(message => [message.id, `#${message.sequence} ${excerpt(message.content)}`])}
            placeholder={t("选择一条消息")} />
          {source && source.content !== excerpt(source.content) && <p tabIndex={0} className="ops-prose task-source-preview">{source.content}</p>}
          {source && <small>{t("{0}，{1}。", updated, description)}</small>}
          <div className="button-row">
            <Button type="button" variant="secondary" disabled={!source || page.loading}
              onClick={() => source && onPick(source)}>{t("填入任务目标")}</Button>
          </div>
        </div> : <EmptyState compact announce={false} variant="no-results" title={t("本页没有你发过的文字消息。")} />}
      </Data>
      {page.controls}
    </div>}
  </Disclosure>;
}
