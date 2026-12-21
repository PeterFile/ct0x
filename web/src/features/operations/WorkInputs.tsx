import { useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import { Icon } from "../../Icon";
import { pendingWrites } from "../../api/client";
import type { Task, TaskDetails, TaskWorkInput, WorkInput } from "../../api/types";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { channelPath, Data, id, TechnicalFacts, usePage, type PanelContext, type Write } from "./shared";
import type { TaskDrafts, WorkDraft } from "./task-draft";
import "./work-inputs.css";

type Props = {
  context: PanelContext;
  task: TaskDetails;
  tasks: Task[];
  drafts: TaskDrafts;
  write: Write;
  path: string;
  assigned: boolean;
  refreshing: boolean;
};

function InputTime({ at }: { at: string }) {
  const date = new Date(at);
  if (!at || !(date.getUTCFullYear() > 1)) return <span>时间未检测</span>;
  const stamp = formatDateTime(at) + " · " + at;
  return <button type="button" className="button-link" aria-label={`记录于 ${stamp}`} data-tip={stamp} data-tip-on-click>
    <time dateTime={at}>{formatShortDateTime(at)}</time>
  </button>;
}

function Constraint({ label, text, revision }: { label: string; text?: string; revision?: number }) {
  if (!text && revision == null) return null;
  return <div className="input-constraint">
    <span>{label}{revision != null && ` · 版本 ${revision}`}</span>
    {text && <p className="ops-prose">{text}</p>}
  </div>;
}

function Impacts({ task, tasks }: Pick<Props, "task" | "tasks">) {
  const impacts = task.impacts;
  if (!impacts?.length) return null;
  const known = new Map(tasks.filter(t => t.project_id === task.project_id && t.channel_id === task.channel_id).map(t => [t.id, t.title]));
  known.set(task.id, task.title);
  function affected(target: string) {
    if (!target) return "受影响任务待核实";
    const title = known.get(target);
    if (title && !impacts.some(i => i.task_id !== target && known.get(i.task_id) === title)) return title;
    let count = 8;
    while (count < target.length && impacts.some(i => i.task_id !== target && i.task_id?.startsWith(target.slice(0, count)))) count++;
    return `${title || "任务"} · ${target.slice(0, count)}${target.length > count ? "…" : ""}`;
  }
  return <section className="input-impacts">
    <h4>约束变更影响</h4>
    {impacts.map(impact => <div key={impact.id}>
      <p>{affected(impact.task_id)} <span className="muted">· 任务版本 {impact.task_revision ?? "待核实"}</span></p>
      <TechnicalFacts label="影响标识" rows={[
        ["影响 ID", impact.id], ["输入 ID", impact.input_id], ["受影响任务 ID", impact.task_id], ["通知消息 ID", impact.notice_message_id],
      ]} />
    </div>)}
  </section>;
}

function subscribeJournal(update: () => void) {
  window.addEventListener("aw:writes", update);
  window.addEventListener("storage", update);
  return () => {
    window.removeEventListener("aw:writes", update);
    window.removeEventListener("storage", update);
  };
}

const encoder = new TextEncoder();

function InputEditor({ drafts, path, task, write, saved, refreshing, onSent, onReview }: Pick<Props, "drafts" | "path" | "task" | "write" | "refreshing"> & {
  saved?: WorkDraft; onSent: () => void; onReview: () => void;
}) {
  const [editing, setEditing] = useState(!!saved);
  const [expanded, setExpanded] = useState(!!saved?.constraint);
  const [composing, setComposing] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const contentField = useRef<HTMLTextAreaElement>(null);
  const authority = JSON.stringify([task.revision, task.mandate?.id, task.assignment?.id, task.assignment?.member_id]);
  const draft: WorkDraft = saved ?? { content: "", authority };
  const content = draft.content.trim();
  const constraint = draft.constraint?.trim();
  const mode = draft.constraint_mode ?? "append";
  const stale = draft.authority !== authority;
  const pending = () => pendingWrites().some(w => w.path === path && w.method === "POST");
  const unknown = useSyncExternalStore(subscribeJournal, pending);
  const issue = !content ? "请先填写补充输入" : encoder.encode(content).length > 8192 ? "补充输入超过 8192 字节" :
    constraint && encoder.encode(constraint).length > 1024 ? "任务约束超过 1024 字节" : "";
  function change(fields: Partial<WorkDraft>) {
    drafts.saveInput(path, { ...draft, submitted: undefined, ...fields });
  }
  async function submit() {
    if (issue || composing || stale || refreshing || write.busy || pending()) return;
    const body: WorkInput = { content };
    if (constraint) {
      body.constraint = constraint;
      body.constraint_mode = mode;
    }
    change({ submitted: JSON.stringify(body) });
    const result = await write.send<TaskWorkInput>(path, "POST", body, "工作输入已记录。");
    if (!result || drafts.inputs.get(path)?.submitted !== JSON.stringify(body)) return;
    const returnFocus = contentField.current?.form?.contains(document.activeElement);
    drafts.clearInput(path, body);
    setEditing(false);
    setExpanded(false);
    onSent();
    if (returnFocus) requestAnimationFrame(() => trigger.current?.focus());
  }
  const pendingNotice = unknown && !write.busy && <p role="status">工作输入待确认。请在设置的「写入待确认」核对原请求。</p>;
  return <>
    {!editing && !saved && pendingNotice}
    {!editing && !saved ? <button type="button" className="button-link" ref={trigger} onClick={() => {
      setEditing(true);
      requestAnimationFrame(() => contentField.current?.focus());
    }}><Icon name="plus" size={14} />补充输入</button> :
      <form aria-label="提交工作输入" onSubmit={event => { event.preventDefault(); void submit(); }}
        onCompositionStart={() => setComposing(true)} onCompositionEnd={() => setComposing(false)}>
        <label>补充输入 · 必填<textarea name="content" ref={contentField} value={draft.content} required
          onChange={event => change({ content: event.currentTarget.value })} /></label>
        {expanded || draft.constraint ? <label>任务约束 · 选填<textarea name="constraint" value={draft.constraint ?? ""}
          onChange={event => change({ constraint: event.currentTarget.value, constraint_mode: event.currentTarget.value.trim() ? mode : undefined })} /></label> :
          <button type="button" className="button-link" onClick={() => {
            setExpanded(true);
            requestAnimationFrame(() => contentField.current?.form?.querySelector<HTMLTextAreaElement>("textarea[name=constraint]")?.focus());
          }}>添加或修改约束</button>}
        {constraint && <label>约束处理<select name="constraint_mode" value={mode}
          onChange={event => change({ constraint_mode: event.currentTarget.value === "replace" ? "replace" : "append" })}>
          <option value="append">追加约束</option>
          <option value="replace">替换当前约束</option>
        </select></label>}
        {constraint && mode === "replace" && <div className="input-replace">
          <p>将覆盖现行约束。无法核实完整内容，提交时仍可能有其他修改。</p>
          <button type="button" className="button-link" onClick={onReview}>回看输入记录</button>
        </div>}
        <p className="input-effect">正文记入子区，排队交给负责人。{constraint && "修改约束会更新任务版本、重新分派给原负责人并发送变更通知。"}</p>
        {stale && <div role="alert">
          <p>任务版本或分派已变化，草稿已保留。请核对当前任务版本 {task.revision} 和负责人。</p>
          <button type="button" className="button-link" disabled={refreshing} onClick={() => change({ authority })}>已核对当前任务</button>
        </div>}
        {pendingNotice}
        <div className="button-row">
          <button type="submit" className="primary" disabled={!!issue || composing || stale || unknown || refreshing || write.busy}>提交工作输入</button>
          {issue && <span role="status" className="muted">{issue}</span>}
        </div>
      </form>}
  </>;
}

export function WorkInputs({ context, task, tasks, drafts, write, path, assigned, refreshing }: Props) {
  const endpoint = path + "/work-inputs";
  const restore = context.returnInput?.task === task.id ? context.returnInput : undefined;
  const inputs = usePage<TaskWorkInput>(context, endpoint, restore?.before, false, "下一页输入", "回到输入首页");
  const saved = useSyncExternalStore(drafts.subscribe, () => drafts.inputs.get(endpoint));
  const history = useRef<HTMLDivElement>(null);
  const original = useRef<HTMLButtonElement>(null);
  const restored = useRef(false);
  useLayoutEffect(() => {
    if (!restore || restored.current || inputs.loading) return;
    restored.current = true;
    const target = original.current ?? history.current;
    target?.focus({ preventScroll: true });
    target?.scrollIntoView?.({ block: "center" });
  }, [restore, inputs.loading]);
  const matches = (record: { project_id: string; channel_id?: string; task_id: string }) =>
    record.task_id === task.id && record.project_id === task.project_id && record.channel_id === task.channel_id;
  const { mandate, assignment } = task;
  const canEdit = !context.readOnly && assigned && !task.handover_pending && path === channelPath(task) + "/tasks/" + id(task.id) &&
    mandate?.id && matches(mandate) && mandate.task_revision === task.revision &&
    assignment?.id && matches(assignment) && assignment.member_id && assignment.member_id === task.assignee_member_id &&
    (!mandate.assignee_member_id || mandate.assignee_member_id === assignment.member_id);
  return <details open={!!restore}>
    <summary><Icon name="edit" size={16} />工作输入与约束版本{saved && <span className="muted">草稿</span>}</summary>
    <section className="work-inputs">
      <div ref={history} role="region" aria-label="输入记录" tabIndex={-1}>
        <Data {...inputs} label="工作输入">
          {inputs.data?.items.length ? inputs.data.items.map(input => <article key={input.id}>
            <header><span>任务版本 {input.task_revision ?? "待核实"}</span><InputTime at={input.created_at} /></header>
            <p className="ops-prose task-item-prose">{input.content}</p>
            <Constraint label="原约束" text={input.before_constraint} revision={input.before_revision} />
            <Constraint label="新约束" text={input.constraint} revision={input.after_revision} />
            <div className="input-links">
              {input.source_message_id && matches(input) && context.onMessageJump && <button type="button" className="button-link"
                ref={restore?.input === input.id ? original : undefined}
                onClick={() => context.onMessageJump?.({
                  project_id: task.project_id, channel_id: task.channel_id, message_id: input.source_message_id!,
                  workInput: { task: task.id, input: input.id, before: inputs.before },
                })}>查看补充原话</button>}
              <TechnicalFacts label="输入标识" rows={[["输入 ID", input.id], ["来源消息 ID", input.source_message_id]]} />
            </div>
          </article>) : <p className="muted">本页尚无补充输入</p>}
        </Data>
        {inputs.controls}
      </div>
      <Impacts task={task} tasks={tasks} />
      {canEdit ? <InputEditor drafts={drafts} path={endpoint} task={task} write={write} refreshing={refreshing}
        saved={saved} onSent={inputs.first} onReview={() => { history.current?.focus(); history.current?.scrollIntoView?.({ block: "start" }); }} /> :
        <>
          {task.handover_pending && <p className="muted">交接中，暂不能补充输入。</p>}
          {saved && <details><summary>查看未提交的输入</summary>
            <p className="ops-prose">{saved.content}</p>
            <Constraint label={saved.constraint_mode === "replace" ? "替换约束" : "追加约束"} text={saved.constraint} />
          </details>}
        </>}
    </section>
  </details>;
}
