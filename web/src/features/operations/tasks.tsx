import { StatusMark, TaskMark } from "./StatusMark";
import { lazy, Suspense, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent, type MouseEvent } from "react";
import { MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { ContextMenu, type ContextMenuGroup } from "../../ui/ContextMenu";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { DecisionCard } from "../inbox/Inbox";
import type {
  Attempt, AttemptInput, ChannelTodo, Decision, Member, Scope,
  Task, TaskDetails, TaskInput, TaskWorkInput, WorkInput,
} from "../../api/types";
import {
  badgeTone, channelPath, Data, Facts, Field, Form, id, memberOptions, optional,
  projectPath, RecordView, Select, Submit, TechnicalFacts, timestamp, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { useCatalog } from "../../api/queries";
import "../chat/channel-todos.css";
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
type TaskMenu = { task: Task; x: number; y: number; trigger: HTMLButtonElement | null };

function quoteLabel(context: PanelContext) {
  return context.taskDraftTarget ? `引用到“${context.taskDraftTarget}”草稿` : "在频道引用任务";
}

function buildTaskMenuGroups(task: Task, originMessage: string | undefined, context: PanelContext, onOpen: () => void): ContextMenuGroup[] {
  return [
    [{ id: "open", label: "查看任务详情", icon: "tasks", onSelect: onOpen }],
    [
      ...(context.onDiscussTask ? [{
        id: "quote",
        label: quoteLabel(context),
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

function isTaskDone(task: Pick<Task, "status">) {
  return task.status === "completed" || task.status === "stopped";
}

function shortTimestamp(iso?: string | null) {
  if (!iso) return undefined;
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed) || new Date(parsed).getUTCFullYear() <= 1) return undefined;
  return formatShortDateTime(iso) || undefined;
}

function compactTime(iso: string, fallback: string) {
  const minutes = Math.floor((Date.now() - Date.parse(iso)) / 60000);
  if (minutes < 0 || minutes >= 30 * 1440) return fallback.split(" ")[0];
  if (minutes < 1) return "刚刚";
  if (minutes < 60) return minutes + "分";
  if (minutes < 1440) return Math.floor(minutes / 60) + "时";
  return Math.floor(minutes / 1440) + "天";
}

export function Tasks({ context, write }: ViewProps) {
  const channel = channelPath(context.scope as Scope);
  const path = channel + "/tasks";
  const createPath = channel + "/subareas";
  const page = usePage<Task>(context, path, undefined, false, "下一页任务");
  const [retryTodos, setRetryTodos] = useState(0);
  const todoRevision = context.revision + retryTodos;
  const todos = useCatalog<ChannelTodo>(channel + "/todos", todoRevision, context.request);
  const localDrafts = useTaskDrafts();
  const drafts = context.taskDrafts ?? localDrafts;
  const [selected, setSelected] = useState<string | null | undefined>(context.focusedTask ?? (!context.readOnly && !context.focusedDecision && drafts.items.has(createPath) ? null : undefined));
  const [keyword, setKeyword] = useState("");
  const search = useRef<HTMLInputElement>(null);
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set());
  const [taskMenu, setTaskMenu] = useState<TaskMenu | null>(null);
  const taskPath = selected ? path + "/" + id(selected) : undefined;
  const detail = useRead<TaskDetails>(context, taskPath);

  useEffect(() => {
    setTaskMenu(null);
  }, [path]);

  useEffect(() => {
    if (context.focusedDecision) setCollapsed(current => {
      const next = new Set(current);
      next.delete("待你处理");
      next.delete("filter:待你处理");
      return next;
    });
  }, [context.focusedDecision]);

  function openTaskContextMenu(item: Task, event: MouseEvent<HTMLButtonElement>) {
    event.preventDefault();
    setTaskMenu({ task: item, x: event.clientX, y: event.clientY, trigger: event.currentTarget });
  }

  function showTaskMenu(item: Task, trigger: HTMLButtonElement) {
    const rect = trigger.getBoundingClientRect();
    setTaskMenu({ task: item, x: rect.left + 12, y: rect.bottom - 4, trigger });
  }

  function handleTaskRowKeyDown(item: Task, event: KeyboardEvent<HTMLButtonElement>) {
    if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
    event.preventDefault();
    showTaskMenu(item, event.currentTarget);
  }

  const membersById = new Map<string, Member>(context.members.map(member => [member.id, member]));
  const tasks = page.data?.items ?? [];
  const linkedTitles = new Map<string, string[]>();
  for (const todo of todos.data ?? []) {
    if (todo.task_id) {
      const titles = linkedTitles.get(todo.task_id) ?? [];
      titles.push(todo.title);
      linkedTitles.set(todo.task_id, titles);
    }
  }
  const listed = new Set(tasks.map(task => task.id));
  const extra = (todos.data ?? []).flatMap(todo => {
    if (todo.task_id) {
      if (listed.has(todo.task_id)) return [];
      listed.add(todo.task_id);
    }
    const status = todo.status ?? (todo.done ? "completed" : "queued");
    return [{ todo, title: todo.title, status, created: todo.created_at, label: taskStates[status], state: status } as const];
  });
  const rows = [...tasks.map(task => ({
    task, title: task.title, status: task.status, created: task.created_at, label: taskStatusLabel(task), state: taskStatusState(task),
  } as const)), ...extra];
  const trimmed = keyword.trim();
  const q = trimmed.toLocaleLowerCase();
  const filteredItems = q ? rows.filter(item => {
    const task = "task" in item ? item.task : undefined;
    const taskId = "task" in item ? item.task.id : item.todo.task_id;
    const owner = task?.assignee_member_id && membersById.get(task.assignee_member_id)?.name;
    const titles = taskId ? linkedTitles.get(taskId) : undefined;
    return [item.title, task?.description, owner, item.label, "todo" in item || titles ? "待办" : "", ...(titles ?? [])]
      .filter(Boolean).join(" ").toLocaleLowerCase().includes(q);
  }) : rows;
  const groups = new Map<string, typeof rows>([
    ["待你处理", []], ["进行中", []], ["待开始", []], ["已结束", []],
  ]);
  for (const item of filteredItems) {
    const group = isTaskDone(item) ? "已结束" : item.state === "running" ? "进行中" :
      item.state === "queued" ? "待开始" : "待你处理";
    groups.get(group)?.push(item);
  }
  const [showClosed, setShowClosed] = useState(false);
  const loaded = page.data && todos.data && !page.error && !todos.error;
  const empty = loaded && !rows.length && !context.decisionGroup && !page.before && !page.data?.next_cursor;

  function taskRows(items: typeof rows) {
    return <ul className="ops-pick">
      {items.map(item => {
        const task = "task" in item ? item.task : undefined;
        const taskId = "task" in item ? item.task.id : item.todo.task_id;
        const key = "task" in item ? item.task.id : "todo:" + item.todo.id;
        const created = shortTimestamp(item.created);
        const owner = task?.assignee_member_id && membersById.get(task.assignee_member_id)?.name;
        const label = `${item.title} · ${item.label}`;
        const linked = taskId && linkedTitles.get(taskId)?.filter(title => title !== item.title);
        const info = [label, owner && `负责人 ${owner}`, ...(linked || []), created && `创建于 ${formatDateTime(item.created)}`].filter(Boolean).join(" · ");
        const kind = task ? undefined : taskId ? "关联任务" : "待办";
        const content = <span>
          <StatusMark state={item.state} />
          <span className="ops-pick-title">{item.title}</span>
          {kind && <span className="task-row-note">{kind}</span>}
          {!["running", "queued", "completed", "stopped"].includes(item.state) && <span className="task-row-note">
            {item.state === "waiting_answer" ? "需答" : item.label}
          </span>}
          {created && <time dateTime={item.created}>{compactTime(item.created!, created)}</time>}
        </span>;
        return <li className="task-row" key={key}>{taskId ?
          <button type="button" aria-label={label} aria-description={kind ? `${kind} · ${info}` : info} data-tip={info}
            aria-pressed={selected === taskId} data-menu-open={taskMenu?.task.id === taskId || undefined}
            onClick={() => setSelected(taskId)}
            onContextMenu={task && (event => openTaskContextMenu(task, event))}
            onKeyDown={task && (event => handleTaskRowKeyDown(task, event))}>{content}</button> :
          <div className="todo-row" role="group" tabIndex={0} aria-label={label} aria-description={`待办 · ${info}`} data-tip={info}>{content}</div>}
          {task && <button type="button" className="task-row-menu icon-button" aria-label={`任务操作 ${task.title}`}
            data-tip="任务操作" aria-haspopup="menu" aria-expanded={taskMenu?.task.id === task.id}
            onClick={event => showTaskMenu(task, event.currentTarget)}><Icon name="more" size={15} /></button>}
        </li>;
      })}
    </ul>;
  }

  const menuOrigin = taskMenu
    ? (taskMenu.task.origin_message_id || undefined) ?? (detail.data?.id === taskMenu.task.id ? detail.data.mandate?.origin_message_id : undefined)
    : undefined;

  return <><RecordView listLabel="任务列表" detailLabel={selected ? "任务详情" : "新建任务"} createLabel={context.readOnly ? undefined : "新建任务"} showCreateLabel={!!empty}
    selected={selected} onSelect={setSelected} toolbar={
      <div className="task-list-toolbar">
        <div className="task-list-search">
          <Icon name="search" size={14} />
          <input ref={search} type="search" aria-label="筛选任务" aria-description="本页任务与待办" placeholder="筛选本页任务与待办" value={keyword}
            onChange={event => setKeyword(event.currentTarget.value)} />
          {q && <span className="task-filter-scope">本页</span>}
        </div>
      </div>
    } list={<>
      {context.readOnly && <p className="muted">已归档，任务只读。</p>}
      <Data data={todos.data} error={todos.error} label="待办" retry={() => setRetryTodos(n => n + 1)} loading={todos.revision !== todoRevision}>{null}</Data>
      <Data {...page} label="任务">{null}</Data>
      {loaded && q && !filteredItems.length && <div className="task-empty-filter">
        <p className="muted">本页任务与待办无匹配</p>
        <button type="button" className="button-link" onClick={() => { setKeyword(""); search.current?.focus(); }}>查看全部</button>
      </div>}
      {Array.from(groups, ([label, items]) => {
        const questions = label === "待你处理" ? context.decisionGroup : null;
        if (!items.length && !questions) return null;
        const limit = label === "已结束" && !q && !showClosed ? 3 : items.length;
        const groupKey = q ? "filter:" + label : label;
        const open = !collapsed.has(groupKey);
        return <section key={label} aria-label={label}>
          <details className="task-group" open={open} key={questions && context.focusedDecision || label}>
            <summary onClick={event => {
              event.preventDefault();
              const next = new Set(collapsed);
              if (open) next.add(groupKey);
              else next.delete(groupKey);
              setCollapsed(next);
            }}>{label}{!open && !!questions && <span>{context.decisionSummary}</span>}</summary>
            {questions}
            {!!items.length && taskRows(items.slice(0, limit))}
            {items.length > limit && <button type="button" className="button-link task-show-more"
              onClick={() => setShowClosed(true)}>再显示 {items.length - limit} 项</button>}
          </details>
        </section>;
      })}
      {empty && !q && <p className="ops-empty">本频道暂无任务或待办</p>}
      {page.controls}
      {context.receiptGroup}
    </>}>
    {taskPath ? <Data {...detail} label="任务详情">
      {detail.data && <TaskDetailsView key={detail.data.id} context={context} write={write} path={taskPath} task={detail.data} />}
    </Data> : context.readOnly ? <p>已归档，任务草稿只读。</p> :
      <CreateTaskForm context={context} write={write} path={createPath} drafts={drafts} onSelect={setSelected} />}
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
        <button type="button" className="icon-button task-tools-toggle" aria-label="任务管理" data-tip="任务管理" aria-expanded={tools} onClick={toggleTools}>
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
            <Icon name="reply" size={14} /> {quoteLabel(context)}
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
      {[...decisions.values()].map(item => <DecisionCard key={`${item.id}:${item.version}`} decision={item} task={task} members={context.members}
        place="task" request={context.request} onAnswer={() => context.onDecisionChange?.()} />)}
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
      <Data {...attempts} label="执行记录">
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
      <Data {...inputs} label="工作输入">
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
