import { TaskMark } from "./StatusMark";
import { lazy, Suspense, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent, type MouseEvent } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { ContextMenu, type ContextMenuGroup } from "../../ui/ContextMenu";
import { formatShortDateTime } from "../../ui/format";
import { DecisionCard } from "../inbox/Inbox";
import type {
  Attempt, AttemptInput, Decision, Member, Scope,
  Task, TaskDetails, TaskInput, TaskWorkInput, WorkInput,
} from "../../api/types";
import {
  badgeTone, channelPath, Data, Facts, Field, Form, id, memberOptions, optional, PickList,
  projectPath, RecordView, Select, Submit, TechnicalFacts, timestamp, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { ChannelTodos } from "../chat/ChannelTodos";
import { taskStates, taskStatusLabel, taskStatusState } from "./task-status";
import { useTaskDrafts, type TaskDraft, type TaskDrafts } from "./task-draft";
import { summarizeTaskSourceTitle, TaskSourceLink, TaskSourcePicker } from "./TaskSources";
import { taskActivity, TaskParticipants, TaskTimeline } from "./TaskTimeline";
import { TaskCollaboration } from "./task-collaboration";
import { MemberWork } from "../members/MemberWork";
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
type TaskFilter = "all" | "active" | "done";
type TaskMenu = { task: Task; x: number; y: number; trigger: HTMLButtonElement | null };

function buildTaskMenuGroups(task: Task, originMessage: string | undefined, context: PanelContext, onOpen: () => void): ContextMenuGroup[] {
  return [
    [{ id: "open", label: "查看任务详情", icon: "tasks", onSelect: onOpen }],
    [
      ...(context.onDiscussTask ? [{
        id: "quote",
        label: "在频道引用任务",
        icon: "reply" as const,
        onSelect: () => context.onDiscussTask?.({ id: task.id, title: task.title }),
      }] : []),
      ...(context.onMessageJump ? [{
        id: "origin",
        label: "定位任务原话",
        icon: "search" as const,
        disabled: !originMessage,
        hint: originMessage ? undefined : "无原话",
        onSelect: () => {
          if (originMessage) {
            context.onMessageJump?.({ project_id: task.project_id, channel_id: task.channel_id, message_id: originMessage });
          }
        },
      }] : []),
    ],
  ];
}

const taskFilters: ReadonlyArray<readonly [TaskFilter, string]> = [
  ["all", "全部"],
  ["active", "进行中"],
  ["done", "已完成"],
];

function isTaskDone(task: Pick<Task, "status">) {
  return task.status === "completed" || task.status === "stopped";
}

function shortTimestamp(iso?: string | null) {
  if (!iso) return undefined;
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed) || new Date(parsed).getUTCFullYear() <= 1) return undefined;
  return formatShortDateTime(iso) || undefined;
}

export function Tasks({ context, write }: ViewProps) {
  const channel = channelPath(context.scope as Scope);
  const path = channel + "/tasks";
  const createPath = channel + "/subareas";
  const page = usePage<Task>(context, path);
  const localDrafts = useTaskDrafts();
  const drafts = context.taskDrafts ?? localDrafts;
  const [selected, setSelected] = useState<string | null | undefined>(context.focusedTask ?? (drafts.items.has(createPath) ? null : undefined));
  const [keyword, setKeyword] = useState("");
  const [filter, setFilter] = useState<TaskFilter>("all");
  const [taskMenu, setTaskMenu] = useState<TaskMenu | null>(null);
  const taskPath = selected ? path + "/" + id(selected) : undefined;
  const detail = useRead<TaskDetails>(context, taskPath);

  useEffect(() => {
    setTaskMenu(null);
  }, [path]);

  function openTaskContextMenu(item: Task, event: MouseEvent<HTMLButtonElement>) {
    event.preventDefault();
    setTaskMenu({ task: item, x: event.clientX, y: event.clientY, trigger: event.currentTarget });
  }

  function handleTaskRowKeyDown(item: Task, event: KeyboardEvent<HTMLButtonElement>) {
    if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
    event.preventDefault();
    const rect = event.currentTarget.getBoundingClientRect();
    setTaskMenu({ task: item, x: rect.left + 12, y: rect.bottom - 4, trigger: event.currentTarget });
  }

  const membersById = new Map<string, Member>(context.members.map(member => [member.id, member]));
  const allItems = page.data?.items ?? [];
  const trimmed = keyword.trim();
  const q = trimmed.toLocaleLowerCase();
  const matchedByKeyword = q ? allItems.filter(item => {
    const assigneeName = item.assignee_member_id ? membersById.get(item.assignee_member_id)?.name : undefined;
    return [item.title, item.description, assigneeName, taskStatusLabel(item)]
      .filter(Boolean)
      .join(" ")
      .toLocaleLowerCase()
      .includes(q);
  }) : allItems;
  const filteredItems = filter === "all"
    ? matchedByKeyword
    : matchedByKeyword.filter(item => filter === "done" ? isTaskDone(item) : !isTaskDone(item));
  const counts: Record<TaskFilter, number> = {
    all: matchedByKeyword.length,
    active: matchedByKeyword.filter(item => !isTaskDone(item)).length,
    done: matchedByKeyword.filter(isTaskDone).length,
  };

  const menuOrigin = taskMenu
    ? (taskMenu.task.origin_message_id || undefined) ?? (detail.data?.id === taskMenu.task.id ? detail.data.mandate?.origin_message_id : undefined)
    : undefined;

  return <><RecordView listLabel="任务列表" detailLabel={selected ? "任务详情" : "新建任务"} createLabel="新建任务"
    selected={selected} onSelect={setSelected} list={<Data {...page}>
      <ChannelTodos key={path} path={channel} revision={context.revision} onOpenTask={setSelected} />
      <div className="task-list-toolbar">
        <div className="task-list-search">
          <Icon name="search" size={14} />
          <input type="search" aria-label="筛选任务" placeholder="筛选任务…" value={keyword}
            onChange={event => setKeyword(event.currentTarget.value)} />
        </div>
        <div className="task-filter-tabs" role="group" aria-label="任务状态筛选">
          {taskFilters.map(([filterKey, label]) => <button key={filterKey} type="button"
            aria-pressed={filter === filterKey} onClick={() => setFilter(filterKey)}>
            {`${label} ${counts[filterKey]}`}
          </button>)}
        </div>
      </div>
      {allItems.length > 0 && filteredItems.length === 0 ? <div className="task-empty-filter">
        <p className="muted">{trimmed ? `没有匹配“${trimmed}”的任务。` : "当前筛选下没有任务。"}</p>
        <button type="button" className="button-link" onClick={() => { setKeyword(""); setFilter("all"); }}>查看全部</button>
      </div> : <PickList items={filteredItems} selected={selected} menuOpenId={taskMenu?.task.id}
        onPick={item => setSelected(item.id)} onContextMenu={openTaskContextMenu} onKeyDown={handleTaskRowKeyDown}
        render={item => {
          const state = taskStatusState(item);
          const assigneeName = item.assignee_member_id ? membersById.get(item.assignee_member_id)?.name : undefined;
          const created = shortTimestamp(item.created_at);
          const hasExtra = Boolean(assigneeName || item.revision > 0 || created);
          return <>
            <span className="ops-pick-icon" data-assigned={Boolean(item.assignee_member_id)}>
              {item.assignee_member_id ? <Avatar id={item.assignee_member_id} size={26} /> : <Icon name="tasks" size={16} />}
            </span>
            <span className="ops-pick-text">
              <span className="ops-pick-title" title={item.title}>{item.title}</span>{" "}
              <span className="sr-only">·</span>{" "}
              <span className="task-pick-meta">
                <small className="ui-badge" data-state={state} data-tone={badgeTone(state)}><TaskMark task={item} />{taskStatusLabel(item)}</small>
                {hasExtra && <span className="task-pick-extra" aria-hidden="true">
                  {assigneeName && <span className="task-pick-assignee">{assigneeName}</span>}
                  {item.revision > 0 && <span className="task-pick-rev">v{item.revision}</span>}
                  {created && <time dateTime={item.created_at} title={item.created_at}>{created}</time>}
                </span>}
              </span>
            </span>
          </>;
        }} empty="当前频道没有任务。" />}
      {page.controls}
    </Data>}>
    {taskPath ? <Data {...detail}>
      {detail.data && <TaskDetailsView key={detail.data.id} context={context} write={write} path={taskPath} task={detail.data} />}
    </Data> : <CreateTaskForm context={context} write={write} path={createPath} drafts={drafts} onSelect={setSelected} />}
  </RecordView>
  {taskMenu && <ContextMenu
    key={taskMenu.task.id}
    x={taskMenu.x}
    y={taskMenu.y}
    label={`任务 ${taskMenu.task.title} 操作`}
    groups={buildTaskMenuGroups(taskMenu.task, menuOrigin, context, () => setSelected(taskMenu.task.id))}
    onClose={reason => {
      const trigger = taskMenu.trigger;
      setTaskMenu(null);
      if (reason === "escape") trigger?.focus({ preventScroll: true });
    }}
  />}</>;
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

  const taskOptions = <details className="task-create-options" open={!!draft.showOptions}>
    <summary onClick={event => {
      event.preventDefault();
      change({ showOptions: !draft.showOptions, submitted: draft.submitted });
    }}><Icon name="settings" size={15} />说明、类型和负责人</summary>
    <div className="task-create-options-body">
      <label>说明与约束<textarea name="description" value={draft.description ?? ""} onChange={event => change({ description: event.target.value })} /></label>
      <Select name="kind" label="任务类型" options={[["general", "通用"], ["coding", "编码"]]} selected={draft.kind ?? "general"}
        onChange={kind => change({ kind: kind === "coding" ? "coding" : "general" })} />
      <small>独立工作树用于分开编辑。文件和命令权限由 CLI 管理。</small>
      <Select people={people} name="assignee_member_id" label="负责成员" selected={assignee ?? ""} placeholder="频道默认接话人"
        options={missingMember ? [[assignee, context.loadingMembers ? "正在核对成员…" : "原成员不可用"], ...members] : members}
        onChange={id => change({ assignee_member_id: id })} />
    </div>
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
    <div className="task-create-card">
      <TaskSourcePicker context={context} onPick={({ id, sequence, content }) => {
        const next: Partial<TaskDraft> = {
          title: summarizeTaskSourceTitle(content),
          source: { id, sequence },
        };
        if (!draft.description?.trim()) {
          next.description = content.trim();
        }
        change(next);
        form.current?.querySelector<HTMLInputElement>('input[name="title"]')?.focus();
      }} />
      <label>任务目标<input name="title" value={draft.title} required placeholder="要完成什么？" onChange={event => change({ title: event.target.value })} /></label>
      <TaskSourceLink context={context} source={draft.source} />
      <small className="task-create-hint">创建后将在子区开始工作。未指定负责人时由频道默认接话人负责。</small>
    </div>
    {taskOptions}
    {missingMember && !context.loadingMembers && <p className="ui-callout" data-tone="danger" role="alert">负责成员已不可用，请重新选择或改用频道默认接话人。</p>}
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

function useActivityScroll(last: string | undefined, question: string | undefined, tools: boolean) {
  const body = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLOListElement>(null);
  const following = useRef(true);
  const [behind, setBehind] = useState(false);
  const positioned = useRef<number | undefined>(undefined);
  function showLatest() {
    const panel = body.current;
    const event = list.current?.lastElementChild;
    if (!panel || !event) return;
    following.current = true;
    setBehind(false);
    panel.scrollTop += event.getBoundingClientRect().bottom - panel.getBoundingClientRect().bottom;
    positioned.current = panel.scrollTop;
  }
  function onScroll() {
    if (tools || question || !body.current || !list.current || positioned.current === body.current.scrollTop) return;
    positioned.current = undefined;
    const distance = list.current.getBoundingClientRect().bottom - body.current.getBoundingClientRect().bottom;
    setBehind(distance > 24);
    following.current = distance <= 24;
  }
  useLayoutEffect(() => {
    const panel = body.current;
    if (!panel) return;
    const editing = () => panel.contains(document.activeElement) && document.activeElement?.matches("input, textarea, select, button, summary");
    if (tools) return;
    if (question) {
      if (!editing()) {
        following.current = true;
        panel.scrollTop = 0;
        positioned.current = panel.scrollTop;
      }
      return;
    }
    const follow = () => {
      if (following.current && !editing()) showLatest();
    };
    follow();
    if (typeof ResizeObserver === "undefined") return;
    const resize = new ResizeObserver(follow);
    resize.observe(panel);
    for (const child of panel.children) resize.observe(child);
    return () => resize.disconnect();
  }, [last, question, tools]);
  return { body, list, showLatest, onScroll, behind };
}

function TaskDetailsView(props: TaskProps) {
  const { task, path, write, context } = props;
  useLayoutEffect(() => {
    context.onTaskVisible?.(task.id);
    return () => context.onTaskVisible?.();
  }, [task.id, context.onTaskVisible]);
  const done = isTaskDone(task);
  const assigned = !done && !task.handover_pending && task.mandate?.status === "active" &&
    task.assignment?.status === "active" && task.assignment.mandate_id === task.mandate.id;
  const decisions = new Map<string, Decision>();
  for (const item of context.taskDecisions ?? []) {
    if (done && item.status !== "answered") continue;
    if (item.task_id === task.id && item.task_revision === task.revision &&
        item.project_id === task.project_id && item.channel_id === task.channel_id) decisions.set(item.id, item);
  }
  const originMessage = task.origin_message_id || task.mandate?.origin_message_id;
  const state = taskStatusState(task);
  const work = useContext(MemberWork);
  const activity = useMemo(() => taskActivity(task), [task]);
  const owner = context.members.find(member => member.id === task.assignee_member_id);
  const { ownerRun } = activity;
  const attempts = useRef<HTMLDetailsElement>(null);
  const [tools, setTools] = useState(false);
  const question = [...decisions.values()].find(item => item.status === "open");
  const last = activity.rows.at(-1);
  const { body, list, showLatest, onScroll, behind } = useActivityScroll(last && last.at + last.kind, question?.id, tools);
  const savedTop = useRef(0);
  const description = task.description || task.mandate?.description || task.mandate?.objective || "";
  const goal = description.split("\n").filter(line => line.trim() !== `目标摘要：${task.title}`).join("\n").trim();
  const constraint = task.requirement?.trim();
  const requirements = [goal, constraint && !goal.includes(constraint) ? constraint : ""].filter(text => text && text !== task.title);
  function toggleTools() {
    if (body.current) {
      if (!tools) savedTop.current = body.current.scrollTop;
      body.current.scrollTop = tools ? savedTop.current : 0;
    }
    setTools(!tools);
  }
  return <>
    <div className="task-overview">
      <div className="task-activity-title">
        <h3 title={task.title}>{task.title}</h3>
        {behind && !tools && !question && <button type="button" className="button-link" onClick={showLatest}>
          最新活动<Icon name="down" size={14} />
        </button>}
        <button type="button" className="icon-button task-tools-toggle" aria-label="任务管理" title="任务管理" aria-expanded={tools} onClick={toggleTools}>
          <Icon name={tools ? "close" : "more"} size={16} />
        </button>
      </div>
      <div className="task-byline">
        <span className="ui-badge" data-state={state} data-tone={badgeTone(state)}><TaskMark task={task} />{taskStatusLabel(task)}</span>
        <span>负责人 {owner ? <MemberName id={owner.id} distinguish>{owner.name}</MemberName> : task.assignee_member_id ? "成员不可见" : "待分派"}</span>
        {shortTimestamp(task.created_at) && <time dateTime={task.created_at}>创建于 {shortTimestamp(task.created_at)}</time>}
      </div>
      <TaskParticipants activity={activity} context={context} task={task} />
    </div>
    <div className="task-body" ref={body} onScroll={onScroll}>
      <section className="task-tools" hidden={!tools} aria-label="任务管理">
        <div className="button-row task-quick-actions">
          {context.onDiscussTask && <button type="button" className="button-link" onClick={() => context.onDiscussTask?.({ id: task.id, title: task.title })}>
            <Icon name="reply" size={14} /> 在频道引用任务
          </button>}
          {originMessage && context.onMessageJump && <button type="button" className="button-link" onClick={() => context.onMessageJump?.({
            project_id: task.project_id, channel_id: task.channel_id, message_id: originMessage,
          })}><Icon name="thread" size={14} /> 查看开工原话</button>}
        </div>
        {owner && work && <button type="button" className="button-link" onClick={() => {
          if (ownerRun) work.onRun(owner, ownerRun, "timeline");
          else work.onRuns(owner);
        }}><Icon name="runs" size={14} />运行日志</button>}
        <div className="ops-disclosures">
          <TaskChanges context={context} taskId={task.id} />
          <TaskCollaboration {...props} assigned={assigned} />
          <Attempts {...props} ref={attempts} onStarted={() => {
            setTools(false);
            if (attempts.current) attempts.current.open = false;
            if (body.current) body.current.scrollTop = 0;
          }} />
          <Inputs {...props} assigned={assigned} />
          {!done && <details className="task-danger-disclosure"><summary className="danger"><Icon name="stop" size={16} />停止任务</summary>
            <Form onSubmit={data => write.send<Task>(path + "/cancel", "POST", { reason: optional(data, "reason") },
              result => `任务状态：${taskStates[result.status]}。执行资源以终态回执为准。`)}>
              <Field name="reason" label="停止原因" />
              <Submit busy={write.busy} label="确认停止任务" tone="danger-solid" />
            </Form>
          </details>}
        </div>
      </section>
      {!done && task.handover_pending && <p role="status">等待指定接手成员</p>}
      {task.completed_at && !activity.rows.some(row => row.kind === "completed") && <div className="task-byline"><span>完成时间</span>{timestamp(task.completed_at)}</div>}
      {task.cancel_reason && !activity.rows.some(row => row.kind === "stopped") && <p className="ops-prose">{task.cancel_reason}</p>}
      {[...decisions.values()].map(item => <DecisionCard key={`${item.id}:${item.version}`} decision={item} members={context.members}
        request={context.request} onAnswer={() => context.onDecisionChange?.()} />)}
      {requirements.length > 0 && <div className="task-requirements">
        <span>目标</span>
        <div>{requirements.map(text => <p key={text} className="ops-prose">{text}</p>)}</div>
      </div>}
      <TaskTimeline list={list} activity={activity} context={context} task={task} />
    </div>
  </>;
}

const activeAttemptStates = ["starting", "running", "cancel_requested", "unknown"];
const WorktreeReviewDialog = lazy(() => import("./WorktreeReviewDialog"));
const WorktreeDiscardDialog = lazy(() => import("./WorktreeDiscardDialog"));

type OpenWorktreeDialog = { attempt: string; kind: "review" | "discard" };

function Attempts({ context, write, path, task, ref, onStarted }: TaskProps & { ref: React.Ref<HTMLDetailsElement>; onStarted: () => void }) {
  const endpoint = path + "/attempts";
  const attempts = usePage<Attempt>(context, endpoint);
  const [worktreeDialog, setWorktreeDialog] = useState<OpenWorktreeDialog>();
  const canStart = task.startable && !task.handover_pending && (task.status === "queued" || task.status === "failed");
  return <details ref={ref}><summary><Icon name="runs" size={16} />执行记录与工作树</summary>
    <section>
      <Data {...attempts}>
        {attempts.data?.items.length ? attempts.data.items.map(attempt => <article key={attempt.id} className="task-item-card">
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
            <button type="button" className="button-secondary" onClick={() => setWorktreeDialog({ attempt: attempt.id, kind: "review" })}>查看变更</button>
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
        </article>) : <p className="muted">没有执行记录。</p>}
        {attempts.controls}
      </Data>
      {canStart && <Form onSubmit={async () => {
        const body: AttemptInput = {};
        if (await write.send<Attempt>(endpoint, "POST", body, "")) onStarted();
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
  return <details><summary><Icon name="edit" size={16} />工作输入与约束版本</summary>
    <section>
      <Data {...inputs}>
        {inputs.data?.items.length ? inputs.data.items.map(input => <article key={input.id} className="task-item-card">
          <p className="ops-prose task-item-prose">{input.content}</p>
          <Facts rows={[
            ["原约束", input.before_constraint], ["新约束", input.constraint],
            ["原版本", input.before_revision], ["新版本", input.after_revision], ["任务版本", input.task_revision],
            ["记录时间", timestamp(input.created_at)],
          ]} />
          {input.source_message_id && context.onMessageJump &&
            <button type="button" className="button-secondary" onClick={() => context.onMessageJump?.({
              project_id: task.project_id, channel_id: task.channel_id, message_id: input.source_message_id!,
            })}>查看补充原话</button>}
          <TechnicalFacts rows={[["输入 ID", input.id], ["来源消息 ID", input.source_message_id]]} />
        </article>) : <p className="muted">尚无补充输入。</p>}
        {inputs.controls}
      </Data>
      {task.impacts?.map(impact => <article key={impact.id} className="task-item-card"><h4>约束变更影响</h4>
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
