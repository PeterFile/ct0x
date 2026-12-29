import { t } from "../../i18n/chat";
import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { channelPath, errorText, query, request } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { ConstraintImpact, Message, Page, TaskDetails, TaskWorkInput } from "../../api/types";
import { Button } from "../../ui/Button";
import { Dialog, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { TechnicalFacts } from "../../ui/RecordDisplay";
import "./constraint-notice.css";

type Match = { impact: ConstraintImpact; title: string };

export function useConstraintNotices(path: string, area: string | undefined, messages: Message[]) {
  const candidates = useMemo(() => area ? messages.filter(message =>
    message.source_kind === "platform" && message.sender_id === "platform" &&
    message.content === "任务约束已更新，请按最新要求继续工作" && !message.subarea_entry &&
    !message.reply_to_message_id && !message.references?.length && !message.recipient_member_ids?.length &&
    message.subarea_id === area && message.task_id === area && channelPath(message) === path) : [], [area, messages, path]);
  const latest = candidates.at(-1);
  const detail = useQuery<TaskDetails>(latest && area ? path + "/tasks/" + encodeURIComponent(area) : "", latest?.sequence ?? 0);
  return useMemo(() => {
    const matches = new Map<string, Match>();
    const task = detail.data;
    if (!area || !task || detail.error || task.id !== area || channelPath(task) !== path) return matches;
    const ids = new Set(candidates.map(message => message.id));
    const seen = new Set<string>();
    for (const impact of task.impacts ?? []) {
      const id = impact.notice_message_id;
      if (!id || !ids.has(id)) continue;
      if (seen.has(id)) {
        matches.delete(id);
        continue;
      }
      seen.add(id);
      if (impact.kind === "constraint_confirmed" && impact.id && impact.task_id === area && impact.input_id &&
          impact.ref_id === impact.input_id && impact.task_revision > 0 && impact.task_revision <= task.revision) {
        matches.set(id, { impact, title: task.title });
      }
    }
    return matches;
  }, [area, path, candidates, detail.data, detail.error]);
}

async function findInput(path: string, impact: ConstraintImpact, signal: AbortSignal) {
  const endpoint = path + "/tasks/" + encodeURIComponent(impact.task_id) + "/work-inputs";
  const seen = new Set<string>();
  let before = "";
  while (!signal.aborted && !seen.has(before)) {
    seen.add(before);
    const page = await request<Page<TaskWorkInput>>(query(endpoint, { limit: 100, before }), { signal });
    const records = page.items?.filter(item => item.id === impact.input_id) ?? [];
    if (records.length) {
      const input = records[0];
      if (records.length === 1 && channelPath(input) === path && input.task_id === impact.task_id &&
          input.task_revision === impact.task_revision && input.constraint?.trim()) return input;
      return;
    }
    if (!page.next_cursor) return;
    before = page.next_cursor;
  }
}

function ConstraintDetails({ match: { impact, title }, message, trigger, close }: {
  match: Match; message: Message; trigger: HTMLElement | null; close: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const layer = useDialogExit(close);
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ input?: TaskWorkInput; error?: string }>();
  const path = channelPath(message);
  useEffect(() => {
    if (!layer.open) return;
    const controller = new AbortController();
    findInput(path, impact, controller.signal).then(input => {
      if (!controller.signal.aborted) setResult({ input });
    }, error => {
      if (!controller.signal.aborted) setResult({ error: errorText(error) });
    });
    return () => controller.abort();
  }, [path, impact, attempt, layer.open]);
  const input = result?.input;
  return createPortal(<Dialog {...layer} ref={dialog} trigger={trigger} className="constraint-details" title={t("任务约束变更")}>
    <p>{title} <span className="muted">{t("任务版本")} {impact.task_revision}</span></p>
    {!result ? <p role="status">{t("正在查找对应的工作输入…")}</p> : input ? <>
      <section><h3>{t("补充原话")}</h3><p>{input.content}</p></section>
      <div className="constraint-pair">
        <section>
          <h3>{t("原约束")}{input.before_revision != null && t(" 版本 {0}", input.before_revision)}</h3>
          {input.before_constraint ? <p>{input.before_constraint}</p> : <p className="muted">{t("记录未提供原约束。")}</p>}
        </section>
        <section>
          <h3>{t("新约束")}{input.after_revision != null && t(" 版本 {0}", input.after_revision)}</h3>
          <p>{input.constraint}</p>
        </section>
      </div>
    </> : <div>
      <p>{message.content}</p>
      <p role="alert">{result.error ? t("读取工作输入失败，") + result.error : t("没有找到可核实的工作输入。")}</p>
      <Button variant="link" type="button" onClick={() => {
        dialog.current?.querySelector("button")?.focus();
        setResult(undefined);
        setAttempt(previous => previous + 1);
      }}>{t("重新查找")}</Button>
    </div>}
    <TechnicalFacts rows={[
      [t("任务 ID"), impact.task_id], [t("影响 ID"), impact.id], [t("输入 ID"), impact.input_id],
      [t("来源消息 ID"), input?.source_message_id], [t("通知消息 ID"), message.id],
      [t("通知原文"), input && <span>{message.content}</span>],
    ]} />
  </Dialog>, document.body);
}

export function ConstraintNotice({ match, message }: { match: Match; message: Message }) {
  const [open, setOpen, key] = useDialogEntry<true>();
  const trigger = useRef<HTMLButtonElement>(null);
  return <div className="constraint-notice">
    <span>{t("任务约束已更新")}</span>
    <Button ref={trigger} type="button" variant="link" aria-haspopup="dialog" onClick={() => setOpen(true)}>{t("查看变更")}</Button>
    {open && <ConstraintDetails key={match.impact.id + ":" + key} match={match} message={message} trigger={trigger.current}
      close={() => setOpen(undefined)} />}
  </div>;
}
