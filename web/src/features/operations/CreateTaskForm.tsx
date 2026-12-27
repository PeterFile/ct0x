import { useId, useLayoutEffect, useRef, useSyncExternalStore } from "react";
import { Icon } from "../../Icon";
import { pendingWrites } from "../../api/client";
import type { Task, TaskInput } from "../../api/types";
import { recipientNames } from "../chat/mentions";
import { Select, Submit } from "../../ui/FormControls";
import { Input } from "../../ui/Input";
import { Textarea } from "../../ui/Textarea";
import { PeoplePicker } from "./PeoplePicker";
import { channelPath, memberOptions, type PanelContext, type Write } from "./shared";
import { TaskDependencyField } from "./TaskDependencyField";
import { TaskRepositoryField, useTaskRepositories } from "./TaskRepositoryField";
import { summarizeTaskSourceTitle, TaskSourceLink, TaskSourcePicker } from "./TaskSources";
import { hasTaskContent, type TaskDraft, type TaskDrafts } from "./task-draft";

export function CreateTaskForm({ context, write, path, drafts, onSelect }: {
  context: PanelContext; write: Write; path: string; drafts: TaskDrafts; onSelect: (id?: string) => void;
}) {
  const draft = useSyncExternalStore(drafts.subscribe, () => drafts.items.get(path)) ?? { title: "" };
  const form = useRef<HTMLFormElement>(null);
  const discard = useRef<HTMLDialogElement>(null);
  const discardTrigger = useRef<HTMLButtonElement>(null);
  const keep = useRef<HTMLButtonElement>(null);
  const goal = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const target = useId();
  const discardSummaryId = useId();
  const assignee = draft.assignee_member_id;
  const people = context.members.filter(member => !member.task_id && member.status === "active");
  const members = memberOptions(people);
  const person = assignee && recipientNames(people).get(assignee);
  const missing = !!assignee && !person;
  const unavailable = context.loadingMembers ? "正在核对成员…" : "原成员不可用";
  const owner = person ? person.recipient : missing ? unavailable : "频道默认接话人";
  const repositories = useTaskRepositories(context.taskProject, path, context.request, draft);
  const canSubmit = !!draft.title.trim() && !missing && !context.readOnly && !repositories.blocked;
  const waiting = !!draft.depends_on?.length;
  const body: TaskInput = {
    title: draft.title.trim(), description: draft.description?.trim() || undefined,
    kind: draft.kind ?? "general", assignee_member_id: assignee || undefined,
    depends_on: waiting ? draft.depends_on : undefined,
    repository_ids: draft.repository_ids,
  };
  const sent = JSON.stringify(body);
  const pending = pendingWrites().filter(item => item.path === path && item.method === "POST");
  const same = pending.some(item => JSON.stringify(item.body) === sent);
  const summary = [draft.description?.trim() && "已填说明", draft.kind === "coding" && "编码", missing && unavailable].filter(Boolean).join(" ");

  useLayoutEffect(() => {
    const panel = form.current?.closest<HTMLElement>(".task-panel > .ops, #channel-context");
    if (!panel) return;
    const saved = drafts.items.get(path);
    const cursor = saved?.cursor;
    if (cursor) {
      const field = form.current?.elements.namedItem(cursor.field);
      if (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) field.setSelectionRange(cursor.start, cursor.end);
    }
    panel.scrollTop = saved?.scrollTop ?? 0;
    const remember = () => {
      const entry = drafts.items.get(path);
      if (entry) entry.scrollTop = panel.scrollTop;
    };
    panel.addEventListener("scroll", remember);
    return () => panel.removeEventListener("scroll", remember);
  }, [drafts.items, path]);

  function change(values: Partial<TaskDraft>) {
    drafts.save(path, { ...draft, submitted: undefined, ...values });
  }

  async function submit() {
    if (write.busy || !canSubmit || composing.current || discard.current?.open) return;
    change({ submitted: sent });
    const result = await write.send<Task>(path, "POST", body, task => `子区已创建 ${task.title}`);
    if (result && drafts.clear(path, body) && form.current) onSelect(result.id);
  }

  return <form className="task-create" ref={form} onBlur={event => {
    const field = event.target;
    const entry = drafts.items.get(path);
    if (entry && (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) && field.name &&
      field.selectionStart !== null && field.selectionEnd !== null) {
      entry.cursor = { field: field.name, start: field.selectionStart, end: field.selectionEnd };
    }
  }} onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}
    onSubmit={event => { event.preventDefault(); void submit(); }}>
    <div className="task-create-goal">
      <div className="ws-field">
        <div><label htmlFor={target}>任务目标</label> <small>必填</small></div>
        <Input id={target} ref={goal} name="title" value={draft.title} required placeholder="要完成什么？"
          onChange={event => change({ title: event.target.value })} />
      </div>
      <TaskSourceLink context={context} source={draft.source} />
      <TaskSourcePicker context={context} draft={draft} change={change} onPick={({ id, sequence, content }) => {
        const next: Partial<TaskDraft> = {
          title: summarizeTaskSourceTitle(content), source: { id, sequence }, sourceOpen: false, preview: undefined, before: undefined,
        };
        if (!draft.description?.trim()) next.description = content.trim();
        change(next);
        goal.current?.focus();
      }} />
      <div className="task-create-hint">
        <span>负责人 {owner}</span>
        <span>{waiting ? "前置任务全部完成后自动开始" : "创建后在子区开始工作"}</span>
      </div>
    </div>
    <details className="task-create-options" open={!!draft.showOptions}>
      <summary onClick={event => {
        event.preventDefault();
        change({ showOptions: !draft.showOptions, submitted: draft.submitted });
      }}><span>说明、类型和负责人</span>{!draft.showOptions && summary && <small>{summary}</small>}</summary>
      <div className="task-create-options-body">
        <Textarea label="说明与约束" name="description" value={draft.description ?? ""} onChange={event => change({ description: event.target.value })} />
        <Select name="kind" label="任务类型" options={[["general", "通用"], ["coding", "编码"]]} selected={draft.kind ?? "general"}
          onChange={kind => change({ kind: kind === "coding" ? "coding" : "general" })} />
        <small>{draft.repository_ids?.length ? "选仓任务需要支持系统沙箱的执行器。可逐仓审阅和合回改动。" :
          "独立工作树用于分开编辑。文件和命令权限由 CLI 管理。"}</small>
        <PeoplePicker people={people} name="assignee_member_id" label="负责成员" selected={assignee ?? ""} placeholder="频道默认接话人"
          options={missing ? [[assignee!, unavailable], ...members] : members}
          onChange={id => change({ assignee_member_id: id })} />
      </div>
    </details>
    <TaskRepositoryField choices={repositories} disabled={write.busy} onChange={repository_ids =>
      change({ repository_ids, showOptions: draft.showOptions || (!!repository_ids && !assignee && !context.taskProject?.defaultMemberID) })} />
    <TaskDependencyField path={channelPath(context.scope!)} request={context.request} revision={context.revision}
      selected={draft.depends_on ?? []} disabled={write.busy} onChange={depends_on => change({ depends_on })} />
    {missing && !context.loadingMembers && <p className="ui-callout" data-tone="danger" role="alert">
      负责成员已不可用，请在「说明、类型和负责人」中重新选择或改用频道默认接话人。
    </p>}
    {!write.busy && pending.length > 0 && <p role="status" className="task-create-pending">
      {same ? "原请求尚未确认，可原样重试。" : "本频道有待确认的创建请求。使用当前草稿将另建子区。"}可在「写入待确认」中核对。
    </p>}
    <div className="button-row task-create-actions">
      {hasTaskContent(draft) && <button ref={discardTrigger} type="button" className="button-ghost" disabled={write.busy} onClick={() => {
        discard.current?.showModal();
        keep.current?.focus();
      }}>丢弃草稿</button>}
      {!draft.title.trim() && <small>请填写任务目标</small>}
      <Submit busy={write.busy || !canSubmit} label={(same && !write.busy ? "重试" : "") + (waiting ? "创建并等待前置" : "创建并开始")} primary />
    </div>
    <dialog ref={discard} className="ui-dialog task-discard-dialog" aria-label="丢弃任务草稿" aria-describedby={discardSummaryId}
      onCancel={event => {
        if (composing.current) event.preventDefault();
      }}
      onClose={() => { discardTrigger.current?.focus({ preventScroll: true }); }}
      onKeyDown={event => {
        if (event.key !== "Escape") return;
        event.stopPropagation();
        if (event.nativeEvent.isComposing || composing.current || event.nativeEvent.keyCode === 229) event.preventDefault();
      }}
      onClick={event => { if (event.target === event.currentTarget) discard.current?.close(); }}>
      <header className="ui-dialog-header">
        <h3>丢弃任务草稿？</h3>
        <button type="button" className="icon-button" aria-label="关闭丢弃草稿" onClick={() => discard.current?.close()}>
          <Icon name="close" size={16} />
        </button>
      </header>
      <div className="ui-dialog-body">
        <p id={discardSummaryId}>只清除{context.taskChannelName ? `「${context.taskChannelName}」频道` : "本频道"}的任务草稿。丢弃后无法恢复。聊天草稿将保留。</p>
      </div>
      <footer className="ui-dialog-footer">
        <button type="button" className="button-secondary" ref={keep} onClick={() => discard.current?.close()}>继续编辑</button>
        <button type="button" className="danger-solid" onClick={() => {
          discard.current?.close();
          drafts.clear(path);
          onSelect();
        }}>确认丢弃</button>
      </footer>
    </dialog>
  </form>;
}
