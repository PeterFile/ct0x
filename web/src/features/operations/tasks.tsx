import { byLocale } from "../../i18n";
import { t } from "../../i18n/tasks";
import { StatusMark } from "./StatusMark";
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent, type MouseEvent } from "react";
import { DelegationProgress, delegationState } from "./DelegationProgress";
import { BudgetDialog } from "../usage/BudgetAction";
import { StopTaskDialog } from "./StopTask";
import { ChangeHistory } from "../changes/ChangeHistory";
import { TaskOverview, TaskRequirements, type TaskMoreActions } from "./TaskOverview";
import { Disclosure } from "../../ui/Accordion";
import { AgentTodos, type CompactTodo } from "../../ui/AgentTodos";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { Avatar } from "../../Avatar";
import { recipientNames } from "../chat/mentions";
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
  Attempt, AttemptInput, ChannelTodo, Decision, Scope,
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

const TeachSkill = deferredDialog(() => t("示教为技能"), () => import("./TeachSkill"));
const TaskWorktrees = deferredDialog(() => t("任务工作树"), () => import("./TaskWorktrees"));

export const runStates = {
  get starting() { return t("正在启动"); },
  get running() { return t("运行中"); },
  get cancel_requested() { return t("已请求取消"); },
  get unknown() { return t("结果未知"); },
  get not_started() { return t("未启动"); },
  get succeeded() { return t("已完成"); },
  get failed() { return t("失败"); },
  get aborted() { return t("已终止"); },
  get truncated() { return t("输出截断"); },
  get failed_reconciled() { return t("执行中断"); },
  get aborted_after_crash() { return t("已终止"); },
} as const;

type ViewProps = { context: PanelContext; write: Write };
type TaskProps = ViewProps & { path: string; task: TaskDetails; refreshing: boolean; reload: () => void };
type TaskMenu = { task: Task; x: number; y: number; trigger: HTMLButtonElement | null };

function quoteLabel(context: PanelContext) {
  return context.taskDraftTarget ? t("引用到“{0}”草稿", context.taskDraftTarget) : t("在频道引用任务");
}

function buildTaskMenuGroups(task: Task, originMessage: string | undefined, context: PanelContext, onOpen: () => void): ContextMenuGroup[] {
  return [
    [{ id: "open", label: t("查看任务详情"), icon: "tasks", onSelect: onOpen }],
    [
      ...(context.onDiscussTask ? [{
        id: "quote",
        label: quoteLabel(context),
        icon: "reply" as const,
        onSelect: () => context.onDiscussTask?.({ id: task.id, title: task.title }),
      }] : []),
      ...(context.onMessageJump ? [{
        id: "origin",
        label: t("定位任务原话"),
        icon: "search" as const,
        disabled: !originMessage,
        hint: originMessage ? undefined : t("无原话"),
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

const monthDay = byLocale(locale => new Intl.DateTimeFormat(locale, { month: "2-digit", day: "2-digit" }));

function compactTime(iso: string) {
  const minutes = Math.floor((Date.now() - Date.parse(iso)) / 60000);
  if (minutes < 0 || minutes >= 30 * 1440) return monthDay().format(new Date(iso));
  if (minutes < 1) return t("刚刚");
  if (minutes < 60) return t("{0}分", minutes);
  if (minutes < 1440) return t("{0}时", Math.floor(minutes / 60));
  return t("{0}天", Math.floor(minutes / 1440));
}

export function Tasks({ context, write }: ViewProps) {
  const channel = channelPath(context.scope as Scope);
  const path = channel + "/tasks";
  const createPath = channel + "/subareas";
  const page = usePage<Task>(context, path, undefined, false, t("下一页任务"));
  const [retryTodos, setRetryTodos] = useState(0);
  const todoRevision = context.revision + retryTodos;
  const todos = useCatalog<ChannelTodo>(channel + "/todos", todoRevision, context.request);
  const localDrafts = useTaskDrafts();
  const drafts = context.taskDrafts ?? localDrafts;
  const pendingDraft = useSyncExternalStore(drafts.subscribe, () => hasTaskContent(drafts.items.get(createPath)));
  const [selected, setSelected] = useState<string | null | undefined>(context.focusedTask ?? (!context.readOnly && !context.focusedDecision && pendingDraft ? null : undefined));
  const [keyword, setKeyword] = useState("");
  const search = useRef<HTMLInputElement>(null);
  const openFilter = useRef<HTMLButtonElement>(null);
  const [filtering, setFiltering] = useState(false);
  const composing = useRef(false);

  useLayoutEffect(() => {
    if (filtering) search.current?.focus({ preventScroll: true });
  }, [filtering]);

  function closeFilter() {
    setKeyword("");
    setFiltering(false);
    openFilter.current?.focus({ preventScroll: true });
  }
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

  const membersById = recipientNames(context.members);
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
    const owner = task?.assignee_member_id && membersById.get(task.assignee_member_id)?.recipient;
    const titles = taskId ? linkedTitles.get(taskId) : undefined;
    return [item.title, taskId && "#" + taskId, task?.description, owner, item.label, "todo" in item || titles ? t("待办") : "", ...(titles ?? [])]
      .filter(Boolean).join(" ").toLocaleLowerCase().includes(q);
  }) : rows;
  const groups = new Map<"待你处理" | "进行中" | "待开始" | "已结束", typeof rows>([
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
    const entries = [];
    const todoRows: CompactTodo[] = [];
    for (const item of items) {
      const task = "task" in item ? item.task : undefined;
      const taskId = "task" in item ? item.task.id : item.todo.task_id;
      const created = shortTimestamp(item.created);
      const time = created && <time dateTime={item.created}>{"todo" in item ? compactTime(item.created!) : created}</time>;
      const owner = task?.assignee_member_id && membersById.get(task.assignee_member_id)?.recipient;
      const label = `${item.title} ${item.label}`;
      const linked = taskId && linkedTitles.get(taskId)?.filter(title => title !== item.title);
      const ownerLabel = task?.assignee_member_id && (owner ? t("负责人 {0}", owner) : t("负责人不可见"));
      const info = [label, ownerLabel, ...(linked || []), created && t("创建于 {0}", formatDateTime(item.created)),
        taskId && t("任务编号 {0}", taskId)].filter(Boolean).join(" ");
      const status = ["running", "queued", "completed", "stopped"].includes(item.state) ? "" :
        item.state === "waiting_answer" ? t("需答") : item.label;
      if ("todo" in item) {
        const kind = taskId ? t("关联任务") : t("待办");
        todoRows.push({
          id: item.todo.id, title: item.title, time, label, description: `${kind} ${info}`, note: [kind, status].filter(Boolean).join(" "),
          ...(taskId ? { icon: <StatusMark state={item.state} />, selected: selected === taskId, onSelect: () => setSelected(taskId) }
            : { state: item.status === "completed" ? "done" : "pending" }),
        });
        continue;
      }
      const current = item.task;
      entries.push(<li className="task-row" key={current.id}>
        <button type="button" aria-label={label} aria-description={info} title={info}
          aria-pressed={selected === current.id} data-menu-open={taskMenu?.task.id === current.id || undefined}
          onClick={() => setSelected(current.id)}
          onContextMenu={event => openTaskContextMenu(current, event)}
          onKeyDown={event => handleTaskRowKeyDown(current, event)}>
          <span>
            <span className="ops-pick-title">{item.title}</span>
            <span className="task-row-note">
              {status}<StatusMark state={item.state} />
            </span>
          </span>
          <span className="task-row-meta">
            {time}
            <code>#{current.id.length > 12 ? current.id.slice(0, 8) : current.id}</code>
            {current.assignee_member_id && <span>
              <Avatar id={current.assignee_member_id} size={20} kind={owner ? "member" : "system"} />
            </span>}
          </span>
        </button>
        <Button type="button" variant="icon" className="task-row-menu" aria-label={t("任务操作 {0}", current.title)}
          data-tip={t("更多")} aria-haspopup="menu" aria-expanded={taskMenu?.task.id === current.id}
          onClick={event => showTaskMenu(current, event.currentTarget)}><Icon name="more" size={15} /></Button>
      </li>);
    }
    return <>
      {!!entries.length && <ul className="ops-pick">{entries}</ul>}
      {!!todoRows.length && <AgentTodos variant="compact" items={todoRows} />}
    </>;
  }

  const menuOrigin = taskMenu
    ? (taskMenu.task.origin_message_id || undefined) ?? (detail.data?.id === taskMenu.task.id ? detail.data.mandate?.origin_message_id : undefined)
    : undefined;

  return <><RecordView listLabel={t("任务列表")} detailLabel={selected ? t("任务详情") : t("新建任务")} createLabel={context.readOnly ? undefined : t("新建任务")}
    createStatus={pendingDraft ? t("未保存") : undefined} selected={selected} onSelect={setSelected} toolbar={<>
      {!filtering && <h3 className="channel-tasks-title">{t("任务")}</h3>}
      {filtering && <Input className="task-list-search" size="sm" leadingIcon={<Icon name="search" size={14} />}
        ref={search} type="search" aria-label={t("筛选任务")} aria-description={t("本页任务与待办")} placeholder={t("筛选本页任务与待办")} value={keyword}
        onValueChange={setKeyword}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        onKeyDown={event => {
          if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          if (event.key !== "Escape") return;
          event.preventDefault();
          event.stopPropagation();
          if (keyword) setKeyword("");
          else closeFilter();
        }}
        trailing={keyword && <>
          <span className="task-filter-scope" aria-hidden="true">{t("本页")}</span>
          <Button type="button" variant="icon" aria-label={t("清空筛选")}
            onClick={() => { setKeyword(""); search.current?.focus(); }}><Icon name="close" size={14} /></Button>
        </>} />}
      <Button type="button" ref={openFilter} variant="icon" aria-expanded={filtering}
        aria-label={filtering ? t("关闭任务筛选") : t("筛选任务")} data-tip={filtering ? t("关闭") : t("筛选")}
        onClick={() => filtering ? closeFilter() : setFiltering(true)}>
        <Icon name={filtering ? "close" : "search"} size={15} />
      </Button>
    </>} list={<>
      {context.readOnly && <p className="muted">{t("已归档，任务只读。")}</p>}
      {initialLoading ? <Data data={undefined} label={t("任务与待办")} skeleton="rows">{null}</Data> : <>
        <Data data={todos.data} error={todos.error} label={t("待办")} retry={() => setRetryTodos(n => n + 1)} loading={todos.revision !== todoRevision}>{null}</Data>
        <Data {...page} label={t("任务")}>{null}</Data>
      </>}
      {loaded && q && !filteredItems.length && <EmptyState compact variant="no-results" announce={false}
        title={<span role="status">{t("本页任务与待办无匹配")}</span>}
        secondaryAction={rows.length ? { label: t("查看全部"), onClick: () => {
          setKeyword("");
          search.current?.focus();
        }} : undefined} />}
      {Array.from(groups, ([label, items]) => {
        const questions = label === "待你处理" ? context.decisionGroup : null;
        if (!items.length && !questions) return null;
        const limit = label === "已结束" && !q && !showClosed ? 3 : items.length;
        const groupKey = q ? "filter:" + label : label;
        const open = !collapsed.has(groupKey);
        return <section key={label} aria-label={t(label)}>
          <Disclosure variant="plain" className="task-group" open={open} key={questions && context.focusedDecision || label}
            onOpenChange={expanded => {
              const next = new Set(collapsed);
              if (expanded) next.delete(groupKey);
              else next.add(groupKey);
              setCollapsed(next);
            }} label={<>{t(label)}{!open && !!questions && <span>{context.decisionSummary}</span>}</>}>
            {questions}
            {!!items.length && taskRows(items.slice(0, limit))}
            {items.length > limit && <Button type="button" variant="link" className="task-show-more"
              onClick={() => setShowClosed(true)}>{t("再显示 {0} 项", items.length - limit)}</Button>}
          </Disclosure>
        </section>;
      })}
      {empty && !q && <EmptyState compact align="center" announce={false} title={t("本频道暂无任务或待办")} />}
      {page.controls}
      {context.receiptGroup}
    </>}>
    {taskPath ? mismatch ? <AlertBanner variant="danger" size="sm"
      title={t("任务详情与当前选择不符，请重新读取。")}
      action={{ label: t("重新读取任务详情"), disabled: detail.loading, onClick: detail.retry }}
    /> : <Data {...detail} label={selectedTitle ? t("「{0}」任务详情", selectedTitle) : t("任务详情")}>
      {detail.data && <TaskDetailsView key={detail.data.id} context={context} write={write} path={taskPath} task={detail.data}
        refreshing={detail.loading || !!detail.error} reload={detail.retry} />}
    </Data> : context.readOnly ? <p>{t("已归档，任务草稿只读。")}</p> :
      <CreateTaskForm context={context} write={write} path={createPath} drafts={drafts} onSelect={setSelected} />}
  </RecordView>
  {taskMenu && <ContextMenu
    key={taskMenu.task.id}
    x={taskMenu.x}
    y={taskMenu.y}
    label={t("任务 {0} 操作", taskMenu.task.title)}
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
    if (question) return;
    if (timelineCount === 0 || !panel) {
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
      if (stickToBottom.current && !editing(panel)) panel.scrollTop = 0;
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
  return <section aria-label={t("切换未启动")}>
    <AlertBanner id={description} variant="warning" size="sm" announce={false} title={t("切换未启动")}>
      <p>{t("目标 Agent 未接收本轮工作。解决启动问题后，可按原选择重试。")}</p>
      <ProfileSummary profile={retry.target} providers={[]} />
    </AlertBanner>
    {unknown && !write.busy && <p role="status">{t("请在「收件箱」核对原重试请求。")}</p>}
    <div className="button-row">
      <Button type="button" variant="secondary" aria-describedby={description}
        disabled={refreshing || write.busy || unknown} onClick={() => {
          if (pending()) return;
          void write.send<Attempt>(endpoint, "POST", body, t("已请求重试切换，请查看任务活动。"),
            error => { if (failure(error).status === 409) reload(); });
        }}>{t("重试切换")}</Button>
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
  const [history, setHistory] = useState(false);
  const teachRun = task.status === "completed" && task.completed_attempt_id && !context.readOnly ?
    task.activity?.filter(row => row.kind === "delivery").at(-1)?.run : undefined;
  const [dialog, setDialog, dialogKey] = useDialogEntry<"stop" | "worktrees" | "teach" | "budget">();
  const moreTriggerRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if ((!canStop && dialog === "stop") || (!teachRun && dialog === "teach")) setDialog(undefined);
  }, [canStop, dialog, teachRun]);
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
    changes: { onSelect: () => setHistory(true) },
    worktrees: { onSelect: () => setDialog("worktrees") },
    teach: teachRun && !refreshing ? { onSelect: () => setDialog("teach") } : undefined,
    ...(context.onDiscussTask ? {
      quote: {
        label: quoteLabel(context),
        onSelect: () => context.onDiscussTask?.({ id: task.id, title: task.title }),
      },
    } : {}),
    ...(canStop ? {
      budget: { onSelect: () => setDialog("budget") },
      stop: {
        onSelect: () => setDialog("stop"),
      },
    } : {}),
  };
  return <>
    <TaskOverview task={task} activity={activity} context={context} moreActions={moreActions} moreTriggerRef={moreTriggerRef}
      dependencies={<TaskDependencies task={task} context={context} write={write} />}
      showLatest={!history && behind && !question ? showLatest : undefined} />
    {history && <div className="task-body">
      <Button size="sm" variant="ghost" autoFocus onClick={() => {
        setHistory(false);
        moreTriggerRef.current?.focus();
      }}>{t("返回任务活动")}</Button>
      <ChangeHistory key={context.changesAccessRevision} context={context} taskId={task.id} />
    </div>}
    <div className="task-body" hidden={history} ref={body} onScroll={onScroll}>
      {!done && task.handover_pending && <p role="status">{t("等待指定接手成员")}</p>}
      {(task.completed_at || task.status === "completed") && !activity.rows.some(row => row.kind === "completed") &&
        <div className="task-byline"><span>{t("完成时间")}</span>{shortTimestamp(task.completed_at) ? timestamp(task.completed_at) : t("未检测")}</div>}
      {task.cancel_reason && !activity.rows.some(row => row.kind === "stopped") && <p className="ops-prose">{task.cancel_reason}</p>}
      {[...decisions.values()].map(item => <DecisionCard key={`${item.id}:${item.version}`} decision={item} task={task} members={context.members}
        place="task" request={context.request} onAnswer={() => context.onDecisionChange?.()} />)}
      <TaskRequirements task={task} />
      {delegations.error && <AlertBanner size="sm" variant="danger" title={t("委派进度读取失败")}
        action={{ label: t("重新读取委派"), onClick: () => refreshDelegations(value => value + 1) }} />}
      {!!current.length && <DelegationProgress task={task} members={context.members} items={current} />}
      <TaskTimeline activity={activity} context={context} task={task} />
      {!context.readOnly && task.retry_executor_switch && <RetrySwitch task={task} path={path} write={write}
        refreshing={refreshing} reload={reload} />}
    </div>
    {dialog === "budget" && !done && !context.readOnly && <BudgetDialog key={task.id}
      target={{ scope: "task", target_id: task.id, target_name: task.title }}
      trigger={moreTriggerRef.current} request={context.request} onClose={() => setDialog(undefined)} />}
    {dialog === "teach" && teachRun && <TeachSkill key={teachRun} task={task} runId={teachRun} context={context} write={write}
      refreshing={refreshing} trigger={moreTriggerRef} onClose={() => setDialog(undefined)} />}
    {dialog === "worktrees" && <TaskWorktrees key={dialogKey} task={task} path={path} context={context} write={write} refreshing={refreshing}
      trigger={moreTriggerRef} onClose={() => setDialog(undefined)} />}
    <StopTaskDialog open={dialog === "stop" && canStop} task={task} path={path} write={write} refreshing={refreshing}
      feedbackSlot={context.feedbackSlot} returnFocusRef={moreTriggerRef} onClose={() => setDialog(undefined)} />
  </>;
}
