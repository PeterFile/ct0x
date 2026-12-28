import { StatusMark } from "./StatusMark";
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent, type MouseEvent } from "react";
import { DelegationProgress, delegationState } from "./DelegationProgress";
import { StopTaskDialog } from "./StopTask";
import { TaskOverview, TaskRequirements, type TaskMoreActions } from "./TaskOverview";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { ContextMenu, type ContextMenuGroup } from "../../ui/ContextMenu";
import { Input } from "../../ui/Input";
import { formatDateTime, formatShortDateTime, timestamp } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import { useDialogEntry } from "../../ui/Dialog";
import { deferredDialog } from "../../ui/deferredView";
import { RecordView } from "../../ui/RecordDisplay";
import { DecisionCard } from "../inbox/Inbox";
import { ProfileSummary } from "../members/ProfileSummary";
import { pendingWrites, subscribeJournal } from "../../api/client";
import { validModel } from "../../api/executorSwitch";
import type {
  Attempt, AttemptInput, ChannelTodo, Decision, Member, Scope,
  Task, TaskDetails, WorkDelegation,
} from "../../api/types";
import {
  channelPath, failure, id, usePage, useRead, type PanelContext, type Write,
} from "./shared";
import { useCatalog } from "../../api/queries";
import "../chat/channel-todos.css";
import { taskStates, taskStatusLabel, taskStatusState } from "./task-status";
import { hasTaskContent, useTaskDrafts } from "./task-draft";
import { CreateTaskForm } from "./CreateTaskForm";
import { TaskDependencies } from "./TaskDependencies";
import { buildTimelineEntries, taskActivity, TaskTimeline } from "./TaskTimeline";

const TaskWorktrees = deferredDialog("任务工作树", () => import("./TaskWorktrees"));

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
type TaskProps = ViewProps & { path: string; task: TaskDetails; refreshing: boolean; reload: () => void };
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
  const pendingDraft = useSyncExternalStore(drafts.subscribe, () => hasTaskContent(drafts.items.get(createPath)));
  const [selected, setSelected] = useState<string | null | undefined>(context.focusedTask ?? (!context.readOnly && !context.focusedDecision && pendingDraft ? null : undefined));
  const [keyword, setKeyword] = useState("");
  const search = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set());
  const [taskMenu, setTaskMenu] = useState<TaskMenu | null>(null);
  const taskPath = selected ? path + "/" + id(selected) : undefined;
  const detail = useRead<TaskDetails>(context, taskPath, "retain");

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
  const selectedTitle = tasks.find(item => item.id === selected)?.title;
  const mismatch = detail.data && (detail.data.id !== selected || detail.data.project_id !== context.scope?.project_id ||
    detail.data.channel_id !== context.scope?.channel_id);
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
      item.state === "queued" || item.state === "waiting_dependencies" ? "待开始" : "待你处理";
    groups.get(group)?.push(item);
  }
  const [showClosed, setShowClosed] = useState(false);
  const initialLoading = !todos.error && !page.error && (todos.data === undefined || page.data === undefined);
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
        const label = `${item.title} ${item.label}`;
        const linked = taskId && linkedTitles.get(taskId)?.filter(title => title !== item.title);
        const info = [label, owner && `负责人 ${owner}`, ...(linked || []), created && `创建于 ${formatDateTime(item.created)}`].filter(Boolean).join(" ");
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
          <button type="button" aria-label={label} aria-description={kind ? `${kind} ${info}` : info}
            aria-pressed={selected === taskId} data-menu-open={taskMenu?.task.id === taskId || undefined}
            onClick={() => setSelected(taskId)}
            onContextMenu={task && (event => openTaskContextMenu(task, event))}
            onKeyDown={task && (event => handleTaskRowKeyDown(task, event))}>{content}</button> :
          <div className="todo-row" role="group" tabIndex={0} aria-label={label} aria-description={`待办 ${info}`}>{content}</div>}
          {task && <Button type="button" variant="icon" className="task-row-menu" aria-label={`任务操作 ${task.title}`}
            data-tip="更多" aria-haspopup="menu" aria-expanded={taskMenu?.task.id === task.id}
            onClick={event => showTaskMenu(task, event.currentTarget)}><Icon name="more" size={15} /></Button>}
        </li>;
      })}
    </ul>;
  }

  const menuOrigin = taskMenu
    ? (taskMenu.task.origin_message_id || undefined) ?? (detail.data?.id === taskMenu.task.id ? detail.data.mandate?.origin_message_id : undefined)
    : undefined;

  return <><RecordView listLabel="任务列表" detailLabel={selected ? "任务详情" : "新建任务"} createLabel={context.readOnly ? undefined : "新建任务"} showCreateLabel={!!empty}
    createStatus={pendingDraft ? "未保存" : undefined} selected={selected} onSelect={setSelected} toolbar={
      <Input className="task-list-search" size="sm" leadingIcon={<Icon name="search" size={14} />}
        ref={search} type="search" aria-label="筛选任务" aria-description="本页任务与待办" placeholder="筛选本页任务与待办" value={keyword}
        onValueChange={setKeyword}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        onKeyDown={event => {
          if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          if (event.key !== "Escape") return;
          event.preventDefault();
          event.stopPropagation();
          if (keyword) setKeyword("");
        }}
        trailing={keyword && <>
          <span className="task-filter-scope" aria-hidden="true">本页</span>
          <Button type="button" variant="icon" aria-label="清空筛选"
            onClick={() => { setKeyword(""); search.current?.focus(); }}><Icon name="close" size={14} /></Button>
        </>} />
    } list={<>
      {context.readOnly && <p className="muted">已归档，任务只读。</p>}
      {initialLoading ? <Data data={undefined} label="任务与待办" skeleton="rows">{null}</Data> : <>
        <Data data={todos.data} error={todos.error} label="待办" retry={() => setRetryTodos(n => n + 1)} loading={todos.revision !== todoRevision}>{null}</Data>
        <Data {...page} label="任务">{null}</Data>
      </>}
      {loaded && q && !filteredItems.length && <EmptyState compact variant="no-results" announce={false}
        title={<span role="status">本页任务与待办无匹配</span>}
        secondaryAction={rows.length ? { label: "查看全部", onClick: () => {
          setKeyword("");
          search.current?.focus();
        }} : undefined} />}
      {Array.from(groups, ([label, items]) => {
        const questions = label === "待你处理" ? context.decisionGroup : null;
        if (!items.length && !questions) return null;
        const limit = label === "已结束" && !q && !showClosed ? 3 : items.length;
        const groupKey = q ? "filter:" + label : label;
        const open = !collapsed.has(groupKey);
        return <section key={label} aria-label={label}>
          <Disclosure variant="plain" className="task-group" open={open} key={questions && context.focusedDecision || label}
            onOpenChange={expanded => {
              const next = new Set(collapsed);
              if (expanded) next.delete(groupKey);
              else next.add(groupKey);
              setCollapsed(next);
            }} label={<>{label}{!open && !!questions && <span>{context.decisionSummary}</span>}</>}>
            {questions}
            {!!items.length && taskRows(items.slice(0, limit))}
            {items.length > limit && <Button type="button" variant="link" className="task-show-more"
              onClick={() => setShowClosed(true)}>再显示 {items.length - limit} 项</Button>}
          </Disclosure>
        </section>;
      })}
      {empty && !q && <EmptyState compact align="center" announce={false} title="本频道暂无任务或待办" />}
      {page.controls}
      {context.receiptGroup}
    </>}>
    {taskPath ? mismatch ? <AlertBanner variant="danger" size="sm"
      title="任务详情与当前选择不符，请重新读取。"
      action={{ label: "重新读取任务详情", disabled: detail.loading, onClick: detail.retry }}
    /> : <Data {...detail} label={selectedTitle ? `「${selectedTitle}」任务详情` : "任务详情"}>
      {detail.data && <TaskDetailsView key={detail.data.id} context={context} write={write} path={taskPath} task={detail.data}
        refreshing={detail.loading || !!detail.error} reload={detail.retry} />}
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

function useActivityScroll(timelineCount: number, question: string | undefined, taskId: string) {
  const body = useRef<HTMLDivElement>(null);
  const anchored = useRef<string | null>(null);
  const stickToBottom = useRef(true);
  const lastLayout = useRef({ clientHeight: 0, scrollHeight: 0 });
  const [behind, setBehind] = useState(false);

  function editing(panel: HTMLDivElement) {
    return panel.contains(document.activeElement)
      && !!document.activeElement?.matches("input, textarea, select, button, summary");
  }

  function anchorBottom(panel: HTMLDivElement) {
    panel.scrollTop = panel.scrollHeight;
    lastLayout.current = { clientHeight: panel.clientHeight, scrollHeight: panel.scrollHeight };
    setBehind(false);
  }

  function showLatest() {
    const panel = body.current;
    if (!panel) return;
    stickToBottom.current = true;
    anchorBottom(panel);
  }

  function onScroll() {
    const panel = body.current;
    if (question || timelineCount === 0 || !panel) {
      setBehind(false);
      return;
    }
    const resized = panel.clientHeight !== lastLayout.current.clientHeight
      || panel.scrollHeight !== lastLayout.current.scrollHeight;
    if (stickToBottom.current && resized && !editing(panel)) {
      anchorBottom(panel);
      return;
    }
    lastLayout.current = { clientHeight: panel.clientHeight, scrollHeight: panel.scrollHeight };
    const distanceToBottom = panel.scrollHeight - panel.scrollTop - panel.clientHeight;
    stickToBottom.current = distanceToBottom <= 48;
    setBehind(distanceToBottom > 48);
  }

  useLayoutEffect(() => {
    const panel = body.current;
    if (!panel) return;
    if (question) {
      stickToBottom.current = false;
      if (!editing(panel)) {
        panel.scrollTop = 0;
        setBehind(false);
      }
      return;
    }
    if (timelineCount === 0) {
      setBehind(false);
      return;
    }
    if (anchored.current !== taskId) {
      anchored.current = taskId;
      stickToBottom.current = true;
      if (!editing(panel)) anchorBottom(panel);
    } else if (stickToBottom.current && !editing(panel)) {
      anchorBottom(panel);
    }
    if (typeof ResizeObserver === "undefined") return;
    const resize = new ResizeObserver(() => {
      if (stickToBottom.current && !editing(panel)) anchorBottom(panel);
    });
    resize.observe(panel);
    return () => resize.disconnect();
  }, [question, taskId, timelineCount]);

  return { body, showLatest, onScroll, behind };
}

function RetrySwitch({ task, path, write, refreshing, reload }: Omit<TaskProps, "context">) {
  const description = useId();
  const endpoint = path + "/attempts";
  const pending = () => pendingWrites().some(item => item.method === "POST" && item.path === endpoint);
  const unknown = useSyncExternalStore(subscribeJournal, pending);
  const retry = task.retry_executor_switch;
  if (task.status !== "failed" || task.startable !== true || task.pause_state || !task.active_attempt_id ||
      retry?.status !== "ready" || !retry.id || !retry.turn_id || !validModel(retry.target)) return null;
  const body: AttemptInput = { switch_id: retry.id, active_attempt_id: task.active_attempt_id };
  return <section aria-label="切换未启动">
    <AlertBanner id={description} variant="warning" size="sm" announce={false} title="切换未启动">
      <p>目标 Agent 未接收本轮工作。解决启动问题后，可按原选择重试。</p>
      <ProfileSummary profile={retry.target} providers={[]} />
    </AlertBanner>
    {unknown && !write.busy && <p role="status">请在设置的「写入待确认」核对原重试请求。</p>}
    <div className="button-row">
      <Button type="button" variant="secondary" aria-describedby={description}
        disabled={refreshing || write.busy || unknown} onClick={() => {
          if (pending()) return;
          void write.send<Attempt>(endpoint, "POST", body, "已请求重试切换，请查看任务活动。",
            error => { if (failure(error).status === 409) reload(); });
        }}>重试切换</Button>
    </div>
  </section>;
}

function TaskDetailsView({ task, path, context, write, refreshing, reload }: TaskProps) {
  useLayoutEffect(() => {
    context.onTaskVisible?.(task.id);
    return () => context.onTaskVisible?.();
  }, [task.id, context.onTaskVisible]);
  const done = isTaskDone(task);
  const canStop = !done && !context.readOnly;
  const [dialog, setDialog, dialogKey] = useDialogEntry<"stop" | "worktrees">();
  const moreTriggerRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!canStop && dialog === "stop") setDialog(undefined);
  }, [canStop, dialog]);
  const decisions = new Map<string, Decision>();
  for (const item of context.taskDecisions ?? []) {
    if (done && item.status !== "answered") continue;
    if (item.task_id === task.id && item.task_revision === task.revision &&
        item.project_id === task.project_id && item.channel_id === task.channel_id) decisions.set(item.id, item);
  }
  const hasDelegations = task.activity?.some(event => event.kind === "delegated");
  const [retryDelegations, refreshDelegations] = useState(0);
  const delegations = useCatalog<WorkDelegation>(hasDelegations ? path + "/delegations" : "",
    context.revision + retryDelegations, context.request);
  const current = useMemo(() => delegations.data?.filter(item => item.task_id === task.id &&
    (task.assignment ? item.assignment_id === task.assignment.id : item.task_revision === task.revision)).reverse() ?? [],
    [delegations.data, task.id, task.assignment, task.revision]);
  const activity = useMemo(() => {
    const result = taskActivity(task);
    for (const item of current) result.members.set(item.delegate_member_id, delegationState(item));
    return result;
  }, [task, current]);
  const timelineCount = useMemo(() => buildTimelineEntries(activity.rows).length, [activity.rows]);
  const question = [...decisions.values()].find(item => item.status === "open");
  const { body, showLatest, onScroll, behind } = useActivityScroll(timelineCount, question?.id, task.id);
  const moreActions: TaskMoreActions = {
    worktrees: { onSelect: () => setDialog("worktrees") },
    ...(context.onDiscussTask ? {
      quote: {
        label: quoteLabel(context),
        onSelect: () => context.onDiscussTask?.({ id: task.id, title: task.title }),
      },
    } : {}),
    ...(canStop ? {
      stop: {
        onSelect: () => setDialog("stop"),
      },
    } : {}),
  };
  return <>
    <TaskOverview task={task} activity={activity} context={context} moreActions={moreActions} moreTriggerRef={moreTriggerRef}
      dependencies={<TaskDependencies task={task} context={context} write={write} />}
      showLatest={behind && !question ? showLatest : undefined} />
    <div className="task-body" ref={body} onScroll={onScroll}>
      {!done && task.handover_pending && <p role="status">等待指定接手成员</p>}
      {(task.completed_at || task.status === "completed") && !activity.rows.some(row => row.kind === "completed") &&
        <div className="task-byline"><span>完成时间</span>{shortTimestamp(task.completed_at) ? timestamp(task.completed_at) : "未检测"}</div>}
      {task.cancel_reason && !activity.rows.some(row => row.kind === "stopped") && <p className="ops-prose">{task.cancel_reason}</p>}
      {[...decisions.values()].map(item => <DecisionCard key={`${item.id}:${item.version}`} decision={item} task={task} members={context.members}
        place="task" request={context.request} onAnswer={() => context.onDecisionChange?.()} />)}
      <TaskRequirements task={task} />
      {delegations.error && <div className="button-row" role="alert">
        <span>委派进度读取失败</span>
        <Button type="button" variant="link" onClick={() => refreshDelegations(value => value + 1)}>重新读取委派</Button>
      </div>}
      {!!current.length && <DelegationProgress task={task} members={context.members} items={current} />}
      <TaskTimeline activity={activity} context={context} task={task} />
      {!context.readOnly && task.retry_executor_switch && <RetrySwitch task={task} path={path} write={write}
        refreshing={refreshing} reload={reload} />}
    </div>
    {dialog === "worktrees" && <TaskWorktrees key={dialogKey} task={task} path={path} context={context} write={write} refreshing={refreshing}
      trigger={moreTriggerRef} onClose={() => setDialog(undefined)} />}
    <StopTaskDialog open={dialog === "stop" && canStop} task={task} path={path} write={write} refreshing={refreshing}
      feedbackSlot={context.feedbackSlot} returnFocusRef={moreTriggerRef} onClose={() => setDialog(undefined)} />
  </>;
}
