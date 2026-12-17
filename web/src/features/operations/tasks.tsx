import { lazy, Suspense, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { DecisionCard } from "../inbox/Inbox";
import type {
  Attempt, AttemptInput, Decision, Scope,
  Task, TaskDetails, TaskInput, TaskWorkInput, WorkInput,
} from "../../api/types";
import {
  badgeTone, channelPath, Data, Facts, Field, Form, id, memberOptions, optional, PickList,
  projectPath, RecordView, Select, Submit, TechnicalFacts, timestamp, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { ChannelTodos } from "../chat/ChannelTodos";
import { taskStates, taskStatusLabel, taskStatusState } from "./task-status";
import { useTaskDrafts, type TaskDraft, type TaskDrafts } from "./task-draft";
import { TaskSourceLink, TaskSourcePicker } from "./TaskSources";
import { TaskCollaboration } from "./task-collaboration";
import { TaskChanges } from "../changes/ChangeHistory";

export const runStates = {
  starting: "正在启动",
  running: "运行中",
  cancel_requested: "已请求取消",
  unknown: "结果未知",
  not_started: "未启动",
  succeeded: "已完成",
  failed: "失败",
  aborted: "已终止",
  truncated: "输出截断",
  failed_reconciled: "对账后确认失败",
  aborted_after_crash: "崩溃后确认终止",
} as const;

type ViewProps = { context: PanelContext; write: Write };
type TaskProps = ViewProps & { path: string; task: TaskDetails };

export function Tasks({ context, write }: ViewProps) {
  const channel = channelPath(context.scope as Scope);
  const path = channel + "/tasks";
  const createPath = channel + "/subareas";
  const page = usePage<Task>(context, path);
  const localDrafts = useTaskDrafts();
  const drafts = context.taskDrafts ?? localDrafts;
  const [selected, setSelected] = useState<string | null | undefined>(context.focusedTask ?? (drafts.items.has(createPath) ? null : undefined));
  const taskPath = selected ? path + "/" + id(selected) : undefined;
  const detail = useRead<TaskDetails>(context, taskPath);
  return <RecordView listLabel="任务列表" detailLabel={selected ? "任务详情" : "新建任务"} createLabel="新建任务"
    selected={selected} onSelect={setSelected} list={<Data {...page}>
      <ChannelTodos key={path} path={channelPath(context.scope as Scope)} revision={context.revision} onOpenTask={setSelected} />
      <PickList items={page.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)}
        render={item => {
          const state = taskStatusState(item);
          return <>
            <span className="ops-pick-icon">{item.assignee_member_id ? <Avatar id={item.assignee_member_id} size={32} /> : <Icon name="tasks" size={24} />}</span>
            <span className="ops-pick-text">
              <span className="ops-pick-title">{item.title}</span>{" "}
              <span className="sr-only">·</span>{" "}
              <small className="ui-badge" data-state={state} data-tone={badgeTone(state)}>{taskStatusLabel(item)}</small>
            </span>
          </>;
        }} empty="当前频道没有任务。" />
      {page.controls}
    </Data>}>
    {taskPath ? <Data {...detail}>
      {detail.data && <TaskDetailsView key={detail.data.id} context={context} write={write} path={taskPath} task={detail.data} />}
    </Data> : <CreateTaskForm context={context} write={write} path={createPath} drafts={drafts} onSelect={setSelected} />}
  </RecordView>;
}

function CreateTaskForm({ context, write, path, drafts, onSelect }: ViewProps & {
  path: string; drafts: TaskDrafts; onSelect: (id?: string) => void;
}) {
  const draft = useSyncExternalStore(drafts.subscribe, () => drafts.items.get(path)) ?? { title: "" };
  const form = useRef<HTMLFormElement>(null);
  const discard = useRef<HTMLDialogElement>(null);
  const { assignee_member_id: assignee } = draft;
  const people = context.members.filter(member => !member.task_id && member.status === "active");
  const members = memberOptions(people);
  const missingMember = assignee && !members.some(([key]) => key === assignee);
  const canSubmit = !!draft.title.trim() && !missingMember;

  useLayoutEffect(() => {
    const panel = form.current?.closest<HTMLElement>("#channel-context");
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
    if (write.busy || !canSubmit) return;
    const body: TaskInput = {
      title: draft.title.trim(), description: draft.description?.trim() || undefined,
      kind: draft.kind ?? "general", assignee_member_id: assignee || undefined,
    };
    drafts.save(path, { ...draft, submitted: JSON.stringify(body) });
    const result = await write.send<Task>(path, "POST", body, "子区已创建。");
    if (result && drafts.clear(path, body) && form.current) onSelect(result.id);
  }

  const taskOptions = <details open={!!draft.showOptions}>
    <summary onClick={event => {
      event.preventDefault();
      change({ showOptions: !draft.showOptions, submitted: draft.submitted });
    }}>说明、类型和负责人</summary>
    <label>说明与约束<textarea name="description" value={draft.description ?? ""} onChange={event => change({ description: event.target.value })} /></label>
    <Select name="kind" label="任务类型" options={[["general", "通用"], ["coding", "编码"]]} selected={draft.kind ?? "general"}
      onChange={kind => change({ kind: kind === "coding" ? "coding" : "general" })} />
    <small>独立工作树用于分开编辑。文件和命令权限由 CLI 管理。</small>
    <Select people={people} name="assignee_member_id" label="负责成员" selected={assignee ?? ""} placeholder="频道默认接话人"
      options={missingMember ? [[assignee, context.loadingMembers ? "正在核对成员…" : "原成员不可用"], ...members] : members}
      onChange={id => change({ assignee_member_id: id })} />
  </details>;

  return <form className="task-create" ref={form} onBlur={event => {
    const field = event.target;
    const entry = drafts.items.get(path);
    if (entry && (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) && field.name &&
      field.selectionStart !== null && field.selectionEnd !== null) {
      entry.cursor = { field: field.name, start: field.selectionStart, end: field.selectionEnd };
    }
  }} onSubmit={event => {
    event.preventDefault();
    void submit();
  }}>
    <TaskSourcePicker context={context} onPick={({ id, sequence, content }) => {
      change({ title: content.replace(/[\r\n]+/g, " "), source: { id, sequence } });
      form.current?.querySelector<HTMLInputElement>('input[name="title"]')?.focus();
    }} />
    <label>任务目标<input name="title" value={draft.title} required placeholder="要完成什么？" onChange={event => change({ title: event.target.value })} /></label>
    <TaskSourceLink context={context} source={draft.source} />
    {taskOptions}
    <small>创建后将在子区开始工作。未指定负责人时由频道默认接话人负责。</small>
    {missingMember && !context.loadingMembers && <p role="alert">负责成员已不可用，请重新选择或改用频道默认接话人。</p>}
    <div className="button-row task-create-actions">
      <button type="button" className="button-secondary" disabled={write.busy} onClick={() => discard.current?.showModal()}>丢弃草稿</button>
      <Submit busy={write.busy || !canSubmit} label="创建任务" primary />
    </div>
    <dialog ref={discard} className="ui-dialog task-discard-dialog" aria-label="丢弃任务草稿"
      onClick={event => { if (event.target === event.currentTarget) discard.current?.close(); }}>
      <header className="ui-dialog-header">
        <h3>丢弃任务草稿？</h3>
        <button type="button" className="icon-button" aria-label="关闭丢弃草稿" onClick={() => discard.current?.close()}>
          <Icon name="close" size={16} />
        </button>
      </header>
      <div className="ui-dialog-body">
        <p>丢弃后无法恢复。聊天草稿将保留。</p>
      </div>
      <footer className="ui-dialog-footer">
        <button type="button" className="button-secondary" onClick={() => discard.current?.close()}>继续编辑</button>
        <button type="button" className="danger-solid" onClick={() => {
          discard.current?.close();
          drafts.clear(path);
          onSelect();
        }}>确认丢弃</button>
      </footer>
    </dialog>
  </form>;
}

function TaskDetailsView(props: TaskProps) {
  const { task, path, write, context } = props;
  const done = task.status === "completed" || task.status === "stopped";
  const assigned = !done && !task.handover_pending && task.mandate?.status === "active" &&
    task.assignment?.status === "active" && task.assignment.mandate_id === task.mandate.id;
  const decisions = new Map<string, Decision>();
  for (const item of context.taskDecisions ?? []) {
    if (done && item.status !== "answered") continue;
    if (item.task_id === task.id && item.task_revision === task.revision &&
        item.project_id === task.project_id && item.channel_id === task.channel_id) decisions.set(item.id, item);
  }
  const originMessage = task.mandate?.origin_message_id;
  const state = taskStatusState(task);
  return <>
    <div className="ops-subject">
      {task.assignee_member_id ? <Avatar id={task.assignee_member_id} /> : <Icon name="tasks" size={32} />}
      <div>
        <h3>{task.title}</h3>
        <div className="ops-subject-meta">
          <span className="ui-badge" data-state={state} data-tone={badgeTone(state)}>{taskStatusLabel(task)}</span>
          <span className="muted">任务版本 {task.revision}</span>
        </div>
      </div>
    </div>
    {task.description && <p className="ops-prose">{task.description}</p>}
    {[...decisions.values()].map(item => <DecisionCard key={`${item.id}:${item.version}`} decision={item} members={context.members}
      request={context.request} onAnswer={() => context.onDecisionChange?.()} />)}
    <Facts rows={[
      ["补充要求", task.requirement],
      ["负责成员", task.assignee_member_id && <MemberName id={task.assignee_member_id} distinguish>
        {context.members.find(member => member.id === task.assignee_member_id)?.name || "成员不可见"}
      </MemberName>],
      ["完成时间", timestamp(task.completed_at)],
      ["交接", !done && task.handover_pending ? "等待指定接手成员" : undefined],
      ["停止原因", task.cancel_reason],
    ]} />
    {(context.onDiscussTask || (originMessage && context.onMessageJump)) && <div className="button-row">
      {context.onDiscussTask && <button type="button" onClick={() => context.onDiscussTask?.({ id: task.id, title: task.title })}>
        <Icon name="reply" size={16} /> 在频道引用任务
      </button>}
      {originMessage && context.onMessageJump &&
        <button type="button" onClick={() => context.onMessageJump?.({
          project_id: task.project_id, channel_id: task.channel_id, message_id: originMessage,
        })}>查看开工原话</button>}
    </div>}
    <TechnicalFacts rows={[
      ["任务 ID", task.id], ["当前执行", task.active_attempt_id], ["完成执行", task.completed_attempt_id],
      ["分派 ID", task.assignment?.id],
    ]} />
    <div className="ops-disclosures">
      <TaskChanges context={context} taskId={task.id} />
      <TaskCollaboration {...props} assigned={assigned} />
      <Attempts {...props} />
      <Inputs {...props} assigned={assigned} />
      {!done && <details><summary className="danger"><Icon name="stop" />停止任务</summary>
        <Form onSubmit={data => write.send<Task>(path + "/cancel", "POST", { reason: optional(data, "reason") },
          result => `任务状态：${taskStates[result.status]}。执行资源以终态回执为准。`)}>
          <Field name="reason" label="停止原因" />
          <Submit busy={write.busy} label="确认停止任务" tone="danger-solid" />
        </Form>
      </details>}
    </div>
  </>;
}

const activeAttemptStates = ["starting", "running", "cancel_requested", "unknown"];
const WorktreeReviewDialog = lazy(() => import("./WorktreeReviewDialog"));
const WorktreeDiscardDialog = lazy(() => import("./WorktreeDiscardDialog"));

type OpenWorktreeDialog = { attempt: string; kind: "review" | "discard" };

function Attempts({ context, write, path, task }: TaskProps) {
  const endpoint = path + "/attempts";
  const attempts = usePage<Attempt>(context, endpoint);
  const [worktreeDialog, setWorktreeDialog] = useState<OpenWorktreeDialog>();
  const canStart = task.startable && !task.handover_pending && (task.status === "queued" || task.status === "failed");
  return <details><summary><Icon name="runs" />执行记录与工作树</summary>
    <section>
      <Data {...attempts}>
        {attempts.data?.items.length ? attempts.data.items.map(attempt => <article key={attempt.id}>
          <Facts rows={[
            ["状态", <span className="ui-badge" data-state={attempt.state} data-tone={badgeTone(attempt.state)}>{runStates[attempt.state]}</span>],
            ["任务版本", attempt.task_revision],
            ["工作树状态", attempt.worktree && (attempt.worktree.state === "released" ? "已释放" : activeAttemptStates.includes(attempt.state) ? "使用中" : "已保留")],
            ["取消请求时间", timestamp(attempt.cancel_requested_at)], ["更新时间", timestamp(attempt.updated_at)],
          ]} />
          {(attempt.state === "starting" || attempt.state === "running") && <Form onSubmit={() =>
            write.send(projectPath(context.scope as Scope) + "/attempts/" + id(attempt.id) + "/cancel", "POST", null,
              "取消请求已提交，等待执行终态回执。")}>
            <Submit busy={write.busy} label="请求取消执行" tone="danger" />
          </Form>}
          {attempt.worktree?.state === "active" && <div className="button-row">
            <button type="button" onClick={() => setWorktreeDialog({ attempt: attempt.id, kind: "review" })}>查看变更</button>
            {!activeAttemptStates.includes(attempt.state) && <>
              <Form onSubmit={() =>
                write.send(projectPath(attempt) + "/attempts/" + id(attempt.id) + "/release-worktree", "POST", null,
                  "工作树已释放。")}>
                <Submit busy={write.busy} label="安全释放工作树" />
              </Form>
              <button type="button" className="danger" disabled={write.busy}
                onClick={() => setWorktreeDialog({ attempt: attempt.id, kind: "discard" })}>丢弃工作树</button>
            </>}
          </div>}
          {attempt.worktree?.state === "active" && worktreeDialog?.attempt === attempt.id && worktreeDialog.kind === "review" &&
            <Suspense fallback={<p role="status">正在打开差异…</p>}>
              <WorktreeReviewDialog endpoint={projectPath(attempt) + "/attempts/" + id(attempt.id)}
                running={activeAttemptStates.includes(attempt.state)} context={context} write={write}
                onClose={() => setWorktreeDialog(undefined)} />
            </Suspense>}
          {attempt.worktree?.state === "active" && !activeAttemptStates.includes(attempt.state) &&
            worktreeDialog?.attempt === attempt.id && worktreeDialog.kind === "discard" &&
            <Suspense fallback={<p role="status">正在打开丢弃确认…</p>}>
              <WorktreeDiscardDialog endpoint={projectPath(attempt) + "/attempts/" + id(attempt.id) + "/worktree/discard"}
                context={context} write={write} onClose={() => setWorktreeDialog(undefined)} />
            </Suspense>}
        </article>) : <p>没有执行记录。</p>}
        {attempts.controls}
      </Data>
      {canStart && <Form onSubmit={() => {
        const body: AttemptInput = {};
        return write.send<Attempt>(endpoint, "POST", body, result => `执行状态：${runStates[result.state]}。`);
      }}>
        <Submit busy={write.busy} label={task.status === "failed" ? "重试执行" : "启动任务执行"} primary />
      </Form>}
    </section>
  </details>;
}

function Inputs({ context, write, path, task, assigned }: TaskProps & { assigned: boolean }) {
  const endpoint = path + "/work-inputs";
  const [constraint, setConstraint] = useState("");
  const inputs = usePage<TaskWorkInput>(context, endpoint);
  return <details><summary><Icon name="edit" />工作输入与约束版本</summary>
    <section>
      <Data {...inputs}>
        {inputs.data?.items.length ? inputs.data.items.map(input => <article key={input.id}>
          <p>{input.content}</p>
          <Facts rows={[
            ["原约束", input.before_constraint], ["新约束", input.constraint],
            ["原版本", input.before_revision], ["新版本", input.after_revision], ["任务版本", input.task_revision],
            ["记录时间", timestamp(input.created_at)],
          ]} />
          {input.source_message_id && context.onMessageJump &&
            <button type="button" onClick={() => context.onMessageJump?.({
              project_id: task.project_id, channel_id: task.channel_id, message_id: input.source_message_id!,
            })}>查看补充原话</button>}
          <TechnicalFacts rows={[["输入 ID", input.id], ["来源消息 ID", input.source_message_id]]} />
        </article>) : <p>尚无补充输入。</p>}
        {inputs.controls}
      </Data>
      {task.impacts?.map(impact => <article key={impact.id}><h4>约束变更影响</h4>
        <Facts rows={[["受影响版本", impact.task_revision]]} />
        <TechnicalFacts rows={[
          ["受影响任务", impact.task_id], ["通知消息", impact.notice_message_id],
        ]} />
      </article>)}
      {assigned && <Form onSubmit={data => {
        const body: WorkInput = { content: value(data, "content") };
        if (constraint.trim()) {
          body.constraint = constraint.trim();
          body.constraint_mode = value(data, "constraint_mode") === "replace" ? "replace" : "append";
        }
        return write.send(endpoint, "POST", body, "工作输入已记录。");
      }}>
        <Field name="content" label="补充输入" multiline required />
        <label>任务约束<textarea value={constraint} onChange={event => setConstraint(event.currentTarget.value)} /></label>
        {constraint.trim() && <Select name="constraint_mode" label="约束处理" options={[["append", "追加约束"], ["replace", "替换当前约束"]]} />}
        <Submit busy={write.busy} label="提交工作输入" primary />
      </Form>}
    </section>
  </details>;
}
