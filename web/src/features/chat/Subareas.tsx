import { t } from "../../i18n/chat";
import { TaskMark } from "../operations/StatusMark";
import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { ApiError, pendingWrites, readLocal, readStored, removeLocal, request, writeLocal } from "../../api/client";
import type { Decision, InboxChannel, Member, Task, SubareaInput } from "../../api/types";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { DialogSurface } from "../../ui/Dialog";
import { DropdownMenu, type DropdownMenuGroup } from "../../ui/DropdownMenu";
import { Input } from "../../ui/Input";
import { Select } from "../../ui/Select";
import { Textarea } from "../../ui/Textarea";
import { activityAt, SubareaEntry } from "./SubareaEntry";
import { taskStatusLabel, taskStatusState } from "../operations/task-status";
import { TaskBudgetField, taskBudgetUSD } from "../operations/TaskBudgetField";
import { TaskDependencyField } from "../operations/TaskDependencyField";
import { TaskRepositoryField, useTaskRepositories, type TaskProject } from "../operations/TaskRepositoryField";
import { useWrite } from "../operations/shared";
import { ReferenceList, ReferencePicker } from "./References";
import { recipientNames } from "./mentions";
import "./subareas.css";

export { SubareaEntry };

export type SubareaView = "full" | "split";

export type SubareaContext = {
  path: string;
  taskProject?: TaskProject;
  channelName?: string;
  tasks?: Task[];
  onDetails?: (id: string) => void;
  error?: string;
  current?: string;
  members: Member[];
  readOnly: boolean;
  unread: ReadonlyMap<string, InboxChannel>;
  questions: Decision[];
  waiting?: ReadonlySet<string>;
  questionError?: string;
  receipts: Decision[];
  view?: SubareaView;
  executorSwitch?: ReactNode;
  onViewChange?: (view: SubareaView) => void;
  onAnswer: (receipt?: Decision, issue?: string) => void;
  onOpen: (id?: string) => void;
  onRefresh: () => void;
};

function canTogglePause(task: Task, context: SubareaContext) {
  return !context.readOnly && !!task.assignee_member_id && task.pause_state !== "requested" &&
    !["failed", "completed", "stopped"].includes(task.status);
}

function subareaFallback(context: SubareaContext) {
  return context.error || (context.tasks ? t("无法找到子区") : t("正在读取子区…"));
}

type SubareaDraft = Omit<SubareaInput, "initial_budget_usd"> & { budgetUSD?: string };

function creationBody({ budgetUSD, ...draft }: SubareaDraft) {
  return { ...draft, title: draft.title.trim(), description: draft.description?.trim() || undefined,
    initial_budget_usd: taskBudgetUSD(budgetUSD) ?? undefined };
}

export function clearSentSubarea(path: string, body: unknown) {
  const key = "aw:v1:create:" + path.slice(0, -"/subareas".length);
  const draft = readLocal<SubareaDraft | null>(key, null);
  if (draft && typeof draft.title === "string" && taskBudgetUSD(draft.budgetUSD) !== null &&
      JSON.stringify(creationBody(draft)) === JSON.stringify(body)) removeLocal(key);
}

function CreateSubarea({ context, onBack }: { context: SubareaContext; onBack: () => void }) {
  const key = "aw:v1:create:" + context.path;
  const path = context.path + "/subareas";
  const field = useId();
  const [draft, setDraft] = useState(() => readLocal<SubareaDraft>(key, { title: "" }));
  const [restored] = useState(() => !!(draft.title.trim() || draft.description?.trim() || draft.assignee_member_id ||
    draft.references?.length || draft.depends_on?.length || draft.repository_ids?.length || draft.budgetUSD));
  const [unknown, setUnknown] = useState(false);
  const write = useWrite(request, context.onRefresh);
  const names = recipientNames(context.members);
  const members = context.members.filter(item => !item.task_id && item.status === "active");
  const missing = draft.assignee_member_id && !members.some(item => item.id === draft.assignee_member_id);
  const form = useRef<HTMLFormElement>(null);
  const submitted = useRef<SubareaInput | null>(null);
  const actions = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (submitted.current) actions.current?.scrollIntoView?.({ block: "nearest" });
  }, [write.busy, unknown]);
  const body = creationBody(draft);
  const repositories = useTaskRepositories(context.taskProject, path, request, draft);
  const canSubmit = !context.readOnly && !missing && !!draft.title.trim() && !write.busy && !repositories.blocked && taskBudgetUSD(draft.budgetUSD) !== null;
  const previous = pendingWrites().filter(write => write.path === path && write.method === "POST");
  const same = previous.some(write => JSON.stringify(write.body) === JSON.stringify(body));
  const changed = write.busy && JSON.stringify(submitted.current) !== JSON.stringify(body);
  function change(fields: Partial<SubareaDraft>) {
    const next = { ...draft, ...fields };
    setDraft(next);
    writeLocal(key, next);
  }

  async function create() {
    if (!canSubmit) return;
    submitted.current = body;
    setUnknown(false);
    const task = await write.send<Task>(path, "POST", body, "", error => setUnknown(error instanceof ApiError && error.status === 0));
    if (!task) return;
    if (readStored(key) === JSON.stringify(draft)) removeLocal(key);
    if (form.current?.closest("dialog")?.open) context.onOpen(task.id);
  }

  return <form className="ws-form subarea-create" ref={form} aria-label={t("创建子区")} onSubmit={event => {
    event.preventDefault();
    void create();
  }}>
    <p className="subarea-destination">
      {context.channelName ? "#" + context.channelName : t("当前频道")}
      {restored && !write.busy && !same && <span>{t("未创建的草稿")}</span>}
    </p>
    <div className="ws-field">
      <div><label htmlFor={field}>{t("子区名称")}</label> <small>{t("必填")}</small></div>
      <Input id={field} required autoFocus value={draft.title} disabled={write.busy} placeholder={t("要完成什么？")}
        onChange={event => change({ title: event.target.value })} />
    </div>
    <div className="ws-field">
      <div><label htmlFor={field + "-goal"}>{t("需求")}</label> <small>{t("选填")}</small></div>
      <Textarea autoGrow={false} id={field + "-goal"} rows={3} value={draft.description ?? ""} disabled={write.busy} placeholder={t("补充目标、背景或约束")}
        onChange={event => change({ description: event.target.value })} />
    </div>
    <label>{t("负责人")}<Select value={draft.assignee_member_id ?? ""} disabled={write.busy} aria-invalid={!!missing}
      aria-describedby={missing ? field + "-missing" : undefined}
      onChange={event => change({ assignee_member_id: event.target.value || undefined })}>
      <option value="">{t("频道默认接话人")}</option>
      {missing && <option disabled value={draft.assignee_member_id}>{t("原负责人不可用")}</option>}
      {members.map(item => <option key={item.id} value={item.id}>{names.get(item.id)?.recipient}</option>)}
    </Select></label>
    {missing && <p role="alert" id={field + "-missing"}>{t("请改选频道默认接话人或其他可用成员。")}</p>}
    <TaskRepositoryField choices={repositories} disabled={write.busy} onChange={repository_ids => change({ repository_ids })} />
    <TaskDependencyField path={context.path} request={request} selected={draft.depends_on ?? []}
      disabled={write.busy} onChange={ids => change({ depends_on: ids.length ? ids : undefined })} />
    {!context.readOnly && <TaskBudgetField value={draft.budgetUSD} disabled={write.busy} onChange={budgetUSD => change({ budgetUSD })} />}
    <ReferenceList items={draft.references} onRemove={item => change({ references: draft.references?.filter(other => other !== item) })} />
    <ReferencePicker path={context.path} selected={draft.references} label={t("引用文件或任务")}
      onSelect={item => change({ references: [...draft.references ?? [], item] })} />
    {(draft.references?.length ?? 0) >= 16 && <p role="status">{t("已选满 16 项引用。移除一项后可继续添加。")}</p>}
    {write.busy ? <p role="status">{t("正在等待创建回执。关闭不会撤回请求。")}{changed && t("后改的引用只保留在草稿中。")}</p> :
      <>
        {(!unknown || !previous.length) && write.feedback}
        {previous.length > 0 && <p className="subarea-pending" role={unknown ? "alert" : "status"}>
          {same ? t("原请求尚未确认。再次创建将原样重试。") : t("本频道另有未确认的创建请求。使用当前草稿会另建子区。")}
          {t("可在工作区设置的「写入待确认」里核对。")}
        </p>}
      </>}
    <div className="button-row" ref={actions}>
      {!draft.title.trim() && <small>{t("填写名称后可创建")}</small>}
      <Button variant="secondary" type="button" disabled={write.busy} onClick={onBack}>{t("返回列表")}</Button>
      <Button type="submit" variant="primary" disabled={!canSubmit}>
        {write.busy ? t("正在创建…") : draft.depends_on?.length
          ? same ? t("重试创建并等待前置") : t("创建并等待前置")
          : same ? t("重试创建并开始") : t("创建并开始")}
      </Button>
    </div>
  </form>;
}

export function Subareas({ context, onBrowse }: { context: SubareaContext; onBrowse: () => void }) {
  const [trigger, setTrigger] = useState<HTMLButtonElement>();
  const search = useRef<HTMLInputElement>(null);
  const open = !!trigger;
  const [showForm, setCreating] = useState(false);
  const creating = showForm && !context.readOnly;
  useEffect(() => { if (context.readOnly) setCreating(false); }, [context.readOnly]);
  const [query, setQuery] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  const questions = context.readOnly ? [] : context.questions.filter(item => item.subarea_id);
  const count = questions.length;
  const waiting = questions.filter(item => context.waiting?.has(item.id)).length;
  const active = context.tasks?.filter(task => task.status !== "completed" || task.pause_state);
  const issue = context.error ? t("读取失败") : context.questionError ? t("待答读取失败") : undefined;
  const summary = issue || (count ? t("{0} 项待答", count) + (waiting ? t("，其中 {0} 项待确认", waiting) : "") :
    active?.length === 1 ? taskStatusLabel(active[0]) : active?.length ? t("{0} 个活跃", active.length) :
    context.tasks?.length ? t("全部完成") : "");
  useLayoutEffect(() => {
    if (!trigger) return;
    const position = () => {
      if (!dialog.current) return;
      const { left, bottom, width } = trigger.getBoundingClientRect();
      dialog.current.style.setProperty("--trigger-x", left + width / 2 + "px");
      dialog.current.style.setProperty("--trigger-y", bottom + 8 + "px");
    };
    position();
    window.addEventListener("resize", position);
    return () => window.removeEventListener("resize", position);
  }, [trigger]);
  const keyword = query.trim().toLocaleLowerCase();
  const results = open ? context.tasks?.filter(task => task.title.toLocaleLowerCase().includes(keyword))
    .sort((a, b) => Date.parse(activityAt(b)) - Date.parse(activityAt(a))) : undefined;
  const groups = [
    { id: "active", label: t("活跃"), tasks: results?.filter(task => task.status !== "completed" || !!task.pause_state) },
    { id: "completed", label: t("已完成"), tasks: results?.filter(task => task.status === "completed" && !task.pause_state) },
  ];
  const inDialog = { ...context, onOpen: (id?: string) => {
    dialog.current?.close();
    context.onOpen(id);
  } };
  return <>
    <Button type="button" variant="icon" className="subarea-trigger" aria-label={t("子区")} data-tip={t("子区")} aria-haspopup="dialog" aria-expanded={open}
      aria-description={summary || undefined} onClick={event => {
        setCreating(false);
        setQuery("");
        onBrowse();
        setTrigger(event.currentTarget);
      }}>
      <Icon name="thread" size={16} />
    </Button>
    {open && <DialogSurface open ref={dialog} trigger={trigger} initialFocus={search}
      className="ui-dialog subarea-dialog" aria-label={t("子区")} aria-description={creating ? t("创建子区") : t("查找子区并查看最近消息")}
      onDismiss={() => dialog.current?.close()} onClose={() => setTrigger(undefined)}>
      <header className="ui-dialog-header">
        <h2><Icon name="thread" size={20} />{creating ? t("创建子区") : t("子区")}</h2>
        {!creating && <Input ref={search} className="subarea-search" size="sm" type="search" autoFocus aria-label={t("搜索子区")} placeholder={t("搜索子区名")}
          leadingIcon={<Icon name="search" size={16} />} value={query} onValueChange={setQuery} />}
        {!creating && context.onViewChange && <Button type="button" variant="icon" className="subarea-view-switch"
          aria-pressed={context.view === "split"}
          aria-label={context.view === "split" ? t("当前右侧分栏打开，点击切换为整页") : t("当前整页打开，点击切换为右侧分栏")}
          data-tip={context.view === "split" ? t("整页") : t("分栏")}
          onClick={() => context.onViewChange?.(context.view === "split" ? "full" : "split")}>
          <Icon name={context.view === "split" ? "expand" : "panelRight"} size={16} />
        </Button>}
        {!context.readOnly && !creating && <Button type="button" variant="icon" className="subarea-create-trigger"
          aria-label={t("创建")} data-tip={t("创建")} onClick={() => setCreating(true)}>
          <Icon name="plus" size={16} />
        </Button>}
        <Button type="button" variant="icon" aria-label={t("关闭子区")} aria-description={creating ? t("关闭创建子区表单") : t("关闭子区列表")}
          onClick={() => dialog.current?.close()}><Icon name="close" /></Button>
      </header>
      <div className="ui-dialog-body">
        {creating ? <CreateSubarea context={inDialog} onBack={() => setCreating(false)} /> : <>
          {context.readOnly && <p className="muted">{t("频道已归档，只能查看子区。")}</p>}
          {context.questionError && <AlertBanner size="sm" variant="danger" title={<>{t("子区待答读取失败")}　{context.questionError}</>} />}
          {!!waiting && <p className="subarea-waiting">{t("本频道子区共 {0} 项待答，其中 {1} 项待确认", count, waiting)}</p>}
          {context.error && <AlertBanner size="sm" variant="danger" title={<>{results?.length ? t("子区更新失败，显示上次结果") : t("子区读取失败")}{t("：")}{context.error}</>} action={{ label: t("重新读取子区"), onClick: onBrowse }} />}
          {!results && !context.error && <p role="status">{t("正在读取子区…")}</p>}
          {results && !results.length && !context.error && <EmptyState compact announce={false} variant={keyword ? "no-results" : "first-use"} title={keyword ? t("没有匹配的子区") : t("暂无子区")} />}
          {groups.map(group => group.tasks?.length ? <section key={group.id} aria-label={group.label}>
            <h3>{t("{0}子区　{1}", group.label, group.tasks.length)}
              {group.tasks.some(task => task.pause_state || ["failed", "dependency_failed", "stopped"].includes(task.status)) &&
                <small>{t("含暂停、停止或失败的任务")}</small>}
            </h3>
            {group.tasks.map(task => <SubareaEntry key={task.id} task={task} context={inDialog} preview />)}
          </section> : null)}
        </>}
      </div>
    </DialogSurface>}
  </>;
}

export function SubareaBar({ task, context, channelName, onDetails }: {
  task?: Task; channelName?: string; context: SubareaContext; onDetails: (id: string) => void;
}) {
  const write = useWrite(request, context.onRefresh);
  const action = task?.pause_state === "paused" ? "resume" : "pause";
  return <section aria-label={t("当前子区")} className="subarea-bar">
    <Button type="button" variant="link" className="subarea-parent" aria-label={t("返回主频道")} onClick={() => context.onOpen()}>
      <Icon name="back" size={16} /><span>{channelName ?? t("主频道")}</span>
    </Button>
    {task ? <>
      <SubareaStatusIcon task={task} members={context.members} />
      <strong tabIndex={0}>{task.title}</strong>
      {context.executorSwitch}
      {canTogglePause(task, context) &&
        <Button type="button" variant="ghost" size="xs" disabled={write.busy} onClick={() => void write.send<Task>(
          context.path + "/tasks/" + encodeURIComponent(task.id) + "/" + action, "POST", {}, "",
        )}><Icon name={action} size={14} />{action === "resume" ? t("继续工作") : t("请求暂停")}</Button>}
      <Button type="button" variant="icon" aria-label={t("详情")} data-tip={t("详情")} onClick={() => onDetails(task.id)}>
        <Icon name="tasks" size={16} />
      </Button>
    </> : <span role={context.error ? "alert" : "status"}>{subareaFallback(context)}</span>}
    {context.onViewChange && <Button type="button" variant="icon" className="subarea-view-toggle"
      aria-label={t("切换为右侧分栏")} data-tip={t("分栏")}
      onClick={() => context.onViewChange?.("split")}>
      <Icon name="panelRight" size={16} />
    </Button>}
    {write.feedback}
  </section>;
}

function SubareaStatusIcon({ task, members }: { task: Task; members: Member[] }) {
  const owner = task.assignee_member_id && recipientNames(members).get(task.assignee_member_id);
  const description = owner ? t("负责人 ") + owner.recipient + (owner.active ? "" : t("（不可用）")) :
    task.assignee_member_id ? t("负责人不可用") : t("待分派");
  return <span className="subarea-status-icon" role="img" aria-label={taskStatusLabel(task)} aria-description={description} data-state={taskStatusState(task)}>
    <TaskMark task={task} />
    {!task.pause_state && ["waiting_dependencies", "dependency_failed"].includes(task.status) && taskStatusLabel(task)}
  </span>;
}

export function SubareaSplitHeader({ task, context, onDetails, onClose }: {
  task?: Task; context: SubareaContext; onDetails: (id: string) => void; onClose: () => void;
}) {
  const write = useWrite(request, context.onRefresh);
  const menuScope = `${context.path}\0${task?.id ?? ""}`;
  const [menuOpen, setMenuOpen] = useState(false);
  const [prevMenuScope, setPrevMenuScope] = useState(menuScope);
  if (prevMenuScope !== menuScope) {
    setPrevMenuScope(menuScope);
    if (menuOpen) setMenuOpen(false);
  }
  if (!task && menuOpen) {
    setMenuOpen(false);
  }
  const action = task?.pause_state === "paused" ? "resume" : "pause";
  const groups: DropdownMenuGroup[] = task ? [{
    items: [
      { id: "details", label: t("查看任务详情"), icon: <Icon name="tasks" size={16} />, onSelect: () => onDetails(task.id) },
      ...(canTogglePause(task, context) ? [{
        id: action,
        label: action === "resume" ? t("继续工作") : t("请求暂停"),
        icon: <Icon name={action === "resume" ? "resume" : "pause"} size={16} />,
        disabled: write.busy,
        onSelect: () => void write.send<Task>(
          context.path + "/tasks/" + encodeURIComponent(task.id) + "/" + action, "POST", {}, "",
        ),
      }] : []),
    ],
  }] : [];

  return <>
    <header className="im-subarea-split-header">
      <div className="subarea-split-heading">
        {task ? <>
          <SubareaStatusIcon task={task} members={context.members} />
          <strong tabIndex={0}>{task.title}</strong>
        </> : <strong role={context.error ? "alert" : "status"}>{subareaFallback(context)}</strong>}
      </div>
      <div className="subarea-split-actions">
        {context.executorSwitch}
        {context.onViewChange && <Button type="button" variant="icon" className="subarea-view-toggle"
          aria-label={t("切换为整页浏览")} data-tip={t("整页")}
          onClick={() => context.onViewChange?.("full")}>
          <Icon name="expand" size={16} />
        </Button>}
        {task && <DropdownMenu
          portal
          placement="bottom"
          align="end"
          width={196}
          menuLabel={t("子区操作")}
          open={menuOpen}
          onOpenChange={setMenuOpen}
          trigger={<Button type="button" variant="icon" aria-label={t("更多子区操作")} data-tip={t("更多")}>
            <Icon name="more" size={18} />
          </Button>}
          groups={groups}
        />}
        <Button type="button" variant="icon" aria-label={t("关闭子区")} aria-keyshortcuts="Escape" onClick={onClose}>
          <Icon name="close" size={18} />
        </Button>
      </div>
    </header>
    {write.feedback && <div className="subarea-split-feedback">{write.feedback}</div>}
  </>;
}
