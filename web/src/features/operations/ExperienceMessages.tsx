import { t } from "../../i18n/ops";
import { useLayoutEffect, useRef, useState } from "react";
import { useCatalog } from "../../api/queries";
import type { Decision, Message, Scope, Task } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { formatDateTime } from "../../ui/format";
import { Select } from "../../ui/Select";
import { Data } from "../../ui/ReadState";
import { channelPath, query, usePage, type PanelContext } from "./shared";
import type { MessageSelection } from "./experience-draft";
import "./experience-messages.css";

type Candidate = { message: Message; location: string; author: string };

function MessageChoice({ name, label, items, selected, onPick, location, error, required, focus }: {
  name: string; label: string; items: Candidate[]; selected?: Candidate; onPick: (item?: Candidate) => void;
  location: string; error?: string; required?: boolean; focus?: boolean;
}) {
  const select = useRef<HTMLSelectElement>(null);
  const options = selected && !items.some(item => item.message.id === selected.message.id) ? [selected, ...items] : items;
  useLayoutEffect(() => { select.current?.setCustomValidity(error || ""); }, [error]);
  return <div className="experience-choice">
    <label><span>{label}{required && <span className="ws-required" aria-hidden="true"> *</span>}</span>
      <Select ref={select} name={name} aria-label={label} required={required} autoFocus={focus} aria-invalid={!!error || undefined}
        value={selected?.message.id ?? ""} onChange={event => onPick(options.find(item => item.message.id === event.currentTarget.value))}>
        <option value="">{required ? t("请选择") : t("不添加")}</option>
        {options.map(({ message, location: origin, author }) => {
          const prefix = (message.subarea_id || "") !== location ? origin + " " : "";
          const text = Array.from(message.content.trim().replace(/\s+/g, " ") || t("无文字内容"));
          const limit = selected?.message.id === message.id ? 24 : 120;
          return <option key={message.id} value={message.id}>
            {prefix}{author} {text.slice(0, limit).join("")}{text.length > limit && "…"}
          </option>;
        })}
      </Select>
    </label>
    {selected && <Disclosure key={selected.message.id} label={t("{0} 核对原文", selected.location)}>
      <p>{selected.author} <time dateTime={selected.message.created_at}>{formatDateTime(selected.message.created_at)}</time></p>
      <p className="experience-source-text">{selected.message.content || t("无文字内容")}</p>
    </Disclosure>}
    {error && <p role="alert">{error}</p>}
  </div>;
}

function useSourceCatalog<T>(path: string, context: PanelContext) {
  const [attempt, setAttempt] = useState(0);
  const revision = context.revision + attempt;
  const result = useCatalog<T>(path, revision, context.request);
  const current = result.revision === revision;
  return { loading: !!path && !current, data: current && !result.error ? result.data : undefined,
    error: current ? result.error : undefined, retry: () => setAttempt(count => count + 1) };
}

export function ExperienceMessages({ scope, context, retiring, selection, onChange }: {
  scope: Scope; context: PanelContext; retiring?: boolean; selection?: MessageSelection; onChange?: (next: MessageSelection) => void;
}) {
  const channel = channelPath(scope);
  const [local, setLocal] = useState<MessageSelection>({});
  const { subarea = "", original: savedOriginal, confirmed: savedConfirmation } = selection ?? local;
  const change = onChange ?? ((patch: MessageSelection) => setLocal(current => ({ ...current, ...patch })));
  const [adding, setAdding] = useState(!!savedConfirmation);
  const tasks = useSourceCatalog<Task>(channel + "/tasks", context);
  const locations = new Map([["", t("主频道")]]);
  for (const task of tasks.data ?? []) {
    if (task.project_id === scope.project_id && task.channel_id === scope.channel_id) {
      locations.set(task.id, `${task.title} ${task.id.slice(0, 8)}`);
    }
  }
  if (subarea && !locations.has(subarea)) locations.set(subarea, t("子区 {0}", subarea.slice(0, 8)));
  function localized(item?: Candidate) {
    if (!item) return;
    const { message } = item;
    const location = message.subarea_id ? item.location : t("主频道");
    const author = message.sender_id === "user" ? t("你") : item.author;
    return { message, location, author };
  }
  const original = localized(savedOriginal);
  const confirmed = localized(savedConfirmation);
  const history = usePage<Message>(context, query(channel + "/history", { subarea_id: subarea }), undefined, true,
    t("下一页消息"), t("回到消息首页"));
  const messages = (history.data?.items ?? []).filter(message => message.project_id === scope.project_id &&
    message.channel_id === scope.channel_id && (message.subarea_id || "") === subarea);
  const policy = (message: Message) => message.source_kind === "local_user_policy";
  const checking = [...messages, ...[original, confirmed].flatMap(item => item ? [item.message] : [])]
    .some(message => policy(message) && message.sender_id === "user" && message.reply_to_message_id);
  const receipts = useSourceCatalog<Decision>(scope.channel_id && checking ? query("/api/v1/me/pending-decisions", {
    status: "answered", project_id: scope.project_id, channel_id: scope.channel_id,
  }) : "", context);
  const answers = new Map<string, Decision>();
  for (const receipt of receipts.data ?? []) {
    if (receipt.answer_message_id && receipt.status === "answered" && receipt.project_id === scope.project_id &&
      receipt.channel_id === scope.channel_id) answers.set(receipt.answer_message_id, receipt);
  }
  function verified(message: Message) {
    if (!policy(message)) return true;
    const answer = answers.get(message.id);
    return message.sender_id === "user" && !!message.reply_to_message_id && !!answer &&
      answer.source_message_id === message.reply_to_message_id && answer.answer_text === message.content;
  }
  const originals = messages.filter(verified).map(message => ({
    message, location: locations.get(subarea)!,
    author: message.sender_id === "user" ? t("你") : context.members.find(member => member.id === message.sender_id)?.name || t("系统或成员"),
  }));
  const confirmations = originals.filter(({ message }) => message.sender_id === "user" &&
    (message.source_kind === "local_user_chat" || policy(message)));
  function issue(item?: Candidate) {
    if (item && !verified(item.message)) return receipts.loading ? t("正在核验已选答复。") : t("已选答复未通过核验，请重试或改选消息。");
  }
  const early = original && confirmed && confirmed.message.sequence < original.message.sequence;
  const ready = history.data && !history.error && !history.loading && !receipts.loading && !receipts.error;
  return <div className="experience-messages">
    <label>{t("消息位置")}<Select name="subarea_id" value={subarea} onChange={event => change({ subarea: event.currentTarget.value })}>
      {Array.from(locations, ([id, title]) => <option key={id} value={id}>{title}</option>)}
    </Select></label>
    {tasks.error && <AlertBanner size="sm" variant="danger" title={<>{t("子区选项可能不全，")}{tasks.error}</>}
      action={{ label: t("重新读取消息位置"), onClick: tasks.retry }} />}
    {retiring ? <>
      <MessageChoice name="retirement_message_id" label={t("停用决定消息")} items={confirmations} selected={confirmed}
        location={subarea} error={issue(confirmed)} onPick={confirmed => change({ confirmed })} required />
      <p>{t("请选择你发出的决定消息或已核验的答复。")}</p>
    </> : <>
      <MessageChoice name="original_message_id" label={t("原始消息")} items={originals} selected={original}
        location={subarea} error={issue(original)} onPick={original => change({ original })} required />
      {adding ? <MessageChoice name="confirmation_message_id" label={t("确认消息")} items={confirmations} selected={confirmed}
        location={subarea} error={issue(confirmed) || (early ? t("确认消息不能早于原始消息。") : undefined)}
        onPick={confirmed => change({ confirmed })} focus={!confirmed} /> :
        <Button type="button" variant="link" onClick={() => setAdding(true)}>{t("添加确认消息（选填）")}</Button>}
    </>}
    {receipts.loading && <p role="status">{t("正在核验本人答复…")}</p>}
    {receipts.error && <AlertBanner size="sm" variant="danger" title={<>{t("无法核验本人答复，")}{receipts.error}</>}
      action={{ label: t("重新核验本人答复"), onClick: receipts.retry }} />}
    <Data {...history} label={t("来源消息")}>
      {ready && !(retiring ? confirmations : originals).length &&
        <EmptyState compact announce={false} variant="no-results"
          title={retiring ? t("此页没有可选的本人决定消息。") : t("此页没有可选的来源消息。")} />}
    </Data>
    {history.controls}
  </div>;
}
