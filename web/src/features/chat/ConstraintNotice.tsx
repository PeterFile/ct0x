import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../Icon";
import { channelPath, errorText, query, request } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { ConstraintImpact, Message, Page, TaskDetails, TaskWorkInput } from "../../api/types";
import { Button } from "../../ui/Button";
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

function ConstraintDetails({ match: { impact, title }, message, close }: {
  match: Match; message: Message; close: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ input?: TaskWorkInput; error?: string }>();
  const path = channelPath(message);
  useLayoutEffect(() => {
    if (!dialog.current?.open) dialog.current?.showModal();
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    findInput(path, impact, controller.signal).then(input => {
      if (!controller.signal.aborted) setResult({ input });
    }, error => {
      if (!controller.signal.aborted) setResult({ error: errorText(error) });
    });
    return () => controller.abort();
  }, [path, impact, attempt]);
  const input = result?.input;
  return createPortal(<dialog className="ui-dialog constraint-details" ref={dialog} aria-label="任务约束变更"
    onClose={close} onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}>
    <header className="ui-dialog-header">
      <h2>任务约束变更</h2>
      <Button variant="icon" aria-label="关闭" type="button" onClick={() => dialog.current?.close()}><Icon name="close" /></Button>
    </header>
    <div className="ui-dialog-body">
      <p>{title} <span className="muted">任务版本 {impact.task_revision}</span></p>
      {!result ? <p role="status">正在查找对应的工作输入…</p> : input ? <>
        <section><h3>补充原话</h3><p>{input.content}</p></section>
        <div className="constraint-pair">
          <section>
            <h3>原约束{input.before_revision != null && ` 版本 ${input.before_revision}`}</h3>
            {input.before_constraint ? <p>{input.before_constraint}</p> : <p className="muted">记录未提供原约束。</p>}
          </section>
          <section>
            <h3>新约束{input.after_revision != null && ` 版本 ${input.after_revision}`}</h3>
            <p>{input.constraint}</p>
          </section>
        </div>
      </> : <div>
        <p>{message.content}</p>
        <p role="alert">{result.error ? "读取工作输入失败，" + result.error : "没有找到可核实的工作输入。"}</p>
        <Button variant="link" type="button" onClick={() => {
          dialog.current?.querySelector("button")?.focus();
          setResult(undefined);
          setAttempt(previous => previous + 1);
        }}>重新查找</Button>
      </div>}
      <TechnicalFacts rows={[
        ["任务 ID", impact.task_id], ["影响 ID", impact.id], ["输入 ID", impact.input_id],
        ["来源消息 ID", input?.source_message_id], ["通知消息 ID", message.id],
        ["通知原文", input && <span>{message.content}</span>],
      ]} />
    </div>
  </dialog>, document.body);
}

export function ConstraintNotice({ match, message }: { match: Match; message: Message }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return <div className="constraint-notice">
    <span>任务约束已更新</span>
    <Button ref={trigger} type="button" variant="link" aria-haspopup="dialog" onClick={() => setOpen(true)}>查看变更</Button>
    {open && <ConstraintDetails key={match.impact.id} match={match} message={message} close={() => {
      setOpen(false);
      trigger.current?.focus({ preventScroll: true });
    }} />}
  </div>;
}
