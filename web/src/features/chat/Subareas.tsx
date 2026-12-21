import { StatusMark, TaskMark } from "../operations/StatusMark";
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { ApiError, pendingWrites, readLocal, request, writeLocal } from "../../api/client";
import type { Decision, InboxChannel, Member, Task, SubareaInput } from "../../api/types";
import { Icon } from "../../Icon";
import { ContextMenu, type ContextMenuGroup } from "../../ui/ContextMenu";
import { activityAt, owner, SubareaEntry } from "./SubareaEntry";
import { taskStatusLabel, taskStatusState } from "../operations/task-status";
import { useWrite } from "../operations/shared";
import { ReferenceList, ReferencePicker } from "./References";
import { recipientNames } from "./mentions";
import "./subareas.css";

export { SubareaEntry };

export type SubareaView = "full" | "split";

export type SubareaContext = {
  path: string;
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
  return context.error || (context.tasks ? "无法找到子区" : "正在读取子区…");
}

function creationBody(draft: SubareaInput) {
  return { ...draft, title: draft.title.trim(), description: draft.description?.trim() || undefined };
}

export function clearSentSubarea(path: string, body: unknown) {
  const key = "aw:v1:create:" + path.slice(0, -"/subareas".length);
  const draft = readLocal<SubareaInput | null>(key, null);
  if (draft && typeof draft.title === "string" && JSON.stringify(creationBody(draft)) === JSON.stringify(body)) localStorage.removeItem(key);
}

function CreateSubarea({ context, onBack }: { context: SubareaContext; onBack: () => void }) {
  const key = "aw:v1:create:" + context.path;
  const path = context.path + "/subareas";
  const field = useId();
  const [draft, setDraft] = useState(() => readLocal<SubareaInput>(key, { title: "" }));
  const [restored] = useState(() => !!(draft.title.trim() || draft.description?.trim() || draft.assignee_member_id || draft.references?.length));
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
  const previous = pendingWrites().filter(write => write.path === path && write.method === "POST");
  const same = previous.some(write => JSON.stringify(write.body) === JSON.stringify(body));
  const changed = write.busy && JSON.stringify(submitted.current) !== JSON.stringify(body);
  function change(fields: Partial<SubareaInput>) {
    const next = { ...draft, ...fields };
    setDraft(next);
    writeLocal(key, next);
  }

  async function create() {
    if (context.readOnly || missing || !draft.title.trim() || write.busy) return;
    submitted.current = body;
    setUnknown(false);
    const task = await write.send<Task>(path, "POST", body, "", error => setUnknown(error instanceof ApiError && error.status === 0));
    if (!task) return;
    if (localStorage.getItem(key) === JSON.stringify(draft)) localStorage.removeItem(key);
    if (form.current?.closest("dialog")?.open) context.onOpen(task.id);
  }

  return <form className="ws-form subarea-create" ref={form} aria-label="创建子区" onSubmit={event => {
    event.preventDefault();
    void create();
  }}>
    <p className="subarea-destination">
      {context.channelName ? "#" + context.channelName : "当前频道"}
      {restored && !write.busy && !same && <span>未提交草稿</span>}
    </p>
    <div className="ws-field">
      <div><label htmlFor={field}>子区名称</label> <small>必填</small></div>
      <input id={field} required autoFocus value={draft.title} disabled={write.busy} placeholder="要完成什么？"
        onChange={event => change({ title: event.target.value })} />
    </div>
    <div className="ws-field">
      <div><label htmlFor={field + "-goal"}>需求</label> <small>选填</small></div>
      <textarea id={field + "-goal"} rows={3} value={draft.description ?? ""} disabled={write.busy} placeholder="补充目标、背景或约束"
        onChange={event => change({ description: event.target.value })} />
    </div>
    <label>负责人<select value={draft.assignee_member_id ?? ""} disabled={write.busy} aria-invalid={!!missing}
      aria-describedby={missing ? field + "-missing" : undefined}
      onChange={event => change({ assignee_member_id: event.target.value || undefined })}>
      <option value="">频道默认接话人</option>
      {missing && <option disabled value={draft.assignee_member_id}>原负责人不可用</option>}
      {members.map(item => <option key={item.id} value={item.id}>{names.get(item.id)?.recipient}</option>)}
    </select></label>
    {missing && <p role="alert" id={field + "-missing"}>请改选频道默认接话人或其他可用成员。</p>}
    <ReferenceList items={draft.references} onRemove={item => change({ references: draft.references?.filter(other => other !== item) })} />
    <ReferencePicker path={context.path} selected={draft.references} label="引用文件或任务"
      onSelect={item => change({ references: [...draft.references ?? [], item] })} />
    {(draft.references?.length ?? 0) >= 16 && <p role="status">已选满 16 项引用。移除一项后可继续添加。</p>}
    {write.busy ? <p role="status">正在等待创建回执。关闭不会撤回请求。{changed && "后改的引用只保留在草稿中。"}</p> :
      <>
        {(!unknown || !previous.length) && write.feedback}
        {previous.length > 0 && <p className="subarea-pending" role={unknown ? "alert" : "status"}>
          {same ? "原请求尚未确认。再次提交将原样重试。" : "本频道另有未确认的创建请求。提交当前草稿会另建子区。"}
          可在工作区设置的「写入待确认」里核对。
        </p>}
      </>}
    <div className="button-row" ref={actions}>
      {!draft.title.trim() && <small>填写名称后可创建</small>}
      <button type="button" disabled={write.busy} onClick={onBack}>返回列表</button>
      <button className="primary" disabled={write.busy || !draft.title.trim() || !!missing}>
        {write.busy ? "正在创建…" : same ? "重试创建并开始" : "创建并开始"}
      </button>
    </div>
  </form>;
}

export function Subareas({ context, onBrowse }: { context: SubareaContext; onBrowse: () => void }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const [showForm, setCreating] = useState(false);
  const creating = showForm && !context.readOnly;
  useEffect(() => { if (context.readOnly) setCreating(false); }, [context.readOnly]);
  const [query, setQuery] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  const questions = context.readOnly ? [] : context.questions.filter(item => item.subarea_id);
  const count = questions.length;
  const waiting = questions.filter(item => context.waiting?.has(item.id)).length;
  const active = context.tasks?.filter(task => task.status !== "completed" || task.pause_state);
  const issue = context.error ? "读取失败" : context.questionError ? "待答读取失败" : undefined;
  const summary = issue || (count ? count + " 项待答" + (waiting ? `，其中 ${waiting} 项待确认` : "") :
    active?.length === 1 ? taskStatusLabel(active[0]) : active?.length ? active.length + " 个活跃" :
    context.tasks?.length ? "全部完成" : "");
  const hint = !issue && !count && active && active.length > 1 ? "（含暂停、停止和失败）" : "";
  useLayoutEffect(() => {
    if (!open) return;
    const position = () => {
      if (!dialog.current || !trigger.current) return;
      const { left, bottom, width } = trigger.current.getBoundingClientRect();
      dialog.current.style.setProperty("--trigger-x", left + width / 2 + "px");
      dialog.current.style.setProperty("--trigger-y", bottom + 8 + "px");
    };
    position();
    window.addEventListener("resize", position);
    dialog.current?.showModal();
    dialog.current?.querySelector<HTMLInputElement>('input[type="search"]')?.focus();
    return () => window.removeEventListener("resize", position);
  }, [open]);
  const keyword = query.trim().toLocaleLowerCase();
  const results = open ? context.tasks?.filter(task => task.title.toLocaleLowerCase().includes(keyword))
    .sort((a, b) => Date.parse(activityAt(b)) - Date.parse(activityAt(a))) : undefined;
  const groups = [
    { label: "活跃", tasks: results?.filter(task => task.status !== "completed" || !!task.pause_state) },
    { label: "已完成", tasks: results?.filter(task => task.status === "completed" && !task.pause_state) },
  ];
  const inDialog = { ...context, onOpen: (id?: string) => {
    dialog.current?.close();
    context.onOpen(id);
  } };
  return <>
    <button ref={trigger} type="button" className="icon-button subarea-trigger" aria-label="子区" data-tip={summary ? "子区 · " + summary + hint : "子区"} aria-haspopup="dialog" aria-expanded={open}
      aria-description={summary || undefined} onClick={() => {
        setCreating(false);
        setQuery("");
        onBrowse();
        setOpen(true);
      }}>
      <Icon name="thread" size={16} />
      {issue ? <StatusMark state="failed" /> :
        count ? <span className="subarea-count" aria-hidden="true">待答 {count}</span> :
        active?.length === 1 ? <TaskMark task={active[0]} /> :
        active?.length ? <span className="notification-count" data-active aria-hidden="true">{active.length}</span> :
        context.tasks?.length ? <StatusMark state="completed" /> : null}
    </button>
    {open && <dialog ref={dialog} className="ui-dialog subarea-dialog" aria-label="子区" aria-description={creating ? "创建子区" : "查找子区并查看最近消息"}
      onClose={event => {
        if (event.currentTarget !== event.target) return;
        setOpen(false);
        trigger.current?.focus();
      }}
      onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}>
      <header className="ui-dialog-header">
        <h2><Icon name="thread" size={20} />{creating ? "创建子区" : "子区"}</h2>
        {!creating && <label className="subarea-search">
          <Icon name="search" size={16} />
          <input type="search" autoFocus aria-label="搜索子区" placeholder="搜索子区名" value={query} onChange={event => setQuery(event.target.value)} />
        </label>}
        {!creating && context.onViewChange && <button type="button" className="subarea-view-switch"
          aria-pressed={context.view === "split"}
          aria-label={context.view === "split" ? "当前右侧分栏打开，点击切换为整页" : "当前整页打开，点击切换为右侧分栏"}
          data-tip={context.view === "split" ? "当前右侧分栏，切换为整页" : "当前整页，切换为右侧分栏"}
          onClick={() => context.onViewChange?.(context.view === "split" ? "full" : "split")}>
          <span>{context.view === "split" ? "当前分栏" : "当前整页"}</span>
          <Icon name={context.view === "split" ? "expand" : "panelRight"} size={15} />
          {context.view === "split" ? "切到整页" : "切到右侧分栏"}
        </button>}
        {!context.readOnly && !creating && <button type="button" className="primary" onClick={() => setCreating(true)}><Icon name="plus" size={15} />创建</button>}
        <button type="button" className="icon-button" aria-label="关闭子区" aria-description={creating ? "关闭创建子区表单" : "关闭子区列表"}
          data-tip={creating ? "关闭创建子区表单" : "关闭子区列表"} onClick={() => dialog.current?.close()}><Icon name="close" /></button>
      </header>
      <div className="ui-dialog-body">
        {creating ? <CreateSubarea context={inDialog} onBack={() => setCreating(false)} /> : <>
          {context.readOnly && <p className="muted">频道已归档，只能查看子区。</p>}
          {context.questionError && <p role="alert">子区待答读取失败　{context.questionError}</p>}
          {!!waiting && <p className="subarea-waiting">本频道子区共 {count} 项待答，其中 {waiting} 项待确认</p>}
          {context.error && <div role="alert" className="button-row">
            <span>{results?.length ? "子区更新失败，显示上次结果" : "子区读取失败"}：{context.error}</span>
            <button type="button" className="button-link" onClick={onBrowse}>重新读取子区</button>
          </div>}
          {!results && !context.error && <p role="status">正在读取子区…</p>}
          {results && !results.length && !context.error && <p className="muted">{keyword ? "没有匹配的子区" : "暂无子区"}</p>}
          {groups.map(group => group.tasks?.length ? <section key={group.label} aria-label={group.label}>
            <h3>{group.label}子区　{group.tasks.length}
              {group.tasks.some(task => task.pause_state || task.status === "failed" || task.status === "stopped") &&
                <small>含暂停、停止或失败的任务</small>}
            </h3>
            {group.tasks.map(task => <SubareaEntry key={task.id} task={task} context={inDialog} preview />)}
          </section> : null)}
        </>}
      </div>
    </dialog>}
  </>;
}

export function SubareaBar({ task, context, channelName, onDetails }: {
  task?: Task; channelName?: string; context: SubareaContext; onDetails: (id: string) => void;
}) {
  const write = useWrite(request, context.onRefresh);
  const action = task?.pause_state === "paused" ? "resume" : "pause";
  return <section aria-label="当前子区" className="subarea-bar">
    <button type="button" className="subarea-parent" aria-label="返回主频道" data-tip={channelName ? "返回主频道 · " + channelName : "返回主频道"} onClick={() => context.onOpen()}>
      <Icon name="back" size={16} /><Icon name="hash" size={16} /><span>{channelName ?? "主频道"}</span>
    </button>
    {task ? <>
      <strong tabIndex={0} data-tip={task.title}>{task.title}</strong>
      <SubareaStatus task={task} context={context} />
      {canTogglePause(task, context) &&
        <button type="button" disabled={write.busy} onClick={() => void write.send<Task>(
          context.path + "/tasks/" + encodeURIComponent(task.id) + "/" + action, "POST", {}, "",
        )}><Icon name={action} size={14} />{action === "resume" ? "继续工作" : "请求暂停"}</button>}
      <button type="button" className="icon-button" aria-label="详情" data-tip="任务详情" onClick={() => onDetails(task.id)}>
        <Icon name="tasks" size={16} />
      </button>
    </> : <span role={context.error ? "alert" : "status"}>{subareaFallback(context)}</span>}
    {context.onViewChange && <button type="button" className="icon-button subarea-view-toggle"
      aria-label="切换为右侧分栏" data-tip="切换为右侧分栏"
      onClick={() => context.onViewChange?.("split")}>
      <Icon name="panelRight" size={16} />
    </button>}
    {write.feedback}
  </section>;
}

function SubareaStatus({ task, context }: { task: Task; context: SubareaContext }) {
  const name = owner(task, context);
  const label = taskStatusLabel(task);
  return <span className="subarea-current" tabIndex={0} data-state={taskStatusState(task)}
    data-tip={`负责人 ${name} · ${label}`}>
    <span className="subarea-current-owner"><span className="sr-only">负责人 </span>{name}</span>
    <TaskMark task={task} />{label}
  </span>;
}

export function SubareaSplitHeader({ task, context, onDetails, onClose }: {
  task?: Task; context: SubareaContext; onDetails: (id: string) => void; onClose: () => void;
}) {
  const write = useWrite(request, context.onRefresh);
  const more = useRef<HTMLButtonElement>(null);
  const closingMenu = useRef(false);
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null);
  const action = task?.pause_state === "paused" ? "resume" : "pause";
  useEffect(() => {
    const onPointerDown = (event: PointerEvent) => {
      closingMenu.current = !!more.current && event.target instanceof Node && more.current.contains(event.target) &&
        more.current.getAttribute("aria-expanded") === "true";
    };
    window.addEventListener("pointerdown", onPointerDown, true);
    return () => window.removeEventListener("pointerdown", onPointerDown, true);
  }, []);
  const groups: ContextMenuGroup[] = task ? [[
    { id: "details", label: "查看任务详情", icon: "tasks", onSelect: () => onDetails(task.id) },
    ...(canTogglePause(task, context) ? [{
      id: action,
      label: action === "resume" ? "继续工作" : "请求暂停",
      icon: action === "resume" ? "resume" as const : "pause" as const,
      disabled: write.busy,
      onSelect: () => void write.send<Task>(
        context.path + "/tasks/" + encodeURIComponent(task.id) + "/" + action, "POST", {}, "",
      ),
    }] : []),
  ]] : [];

  function toggleMenu() {
    if (closingMenu.current) {
      closingMenu.current = false;
      return;
    }
    if (menu) {
      setMenu(null);
      return;
    }
    const rect = more.current?.getBoundingClientRect();
    setMenu(rect ? { x: rect.right, y: rect.bottom + 4 } : { x: 0, y: 0 });
  }

  return <>
    <header className="im-subarea-split-header">
      <div className="subarea-split-heading">
        {task ? <>
          <strong tabIndex={0} data-tip={task.title}><span>子区 · </span>{task.title}</strong>
          <SubareaStatus task={task} context={context} />
        </> : <strong role={context.error ? "alert" : "status"}>{subareaFallback(context)}</strong>}
      </div>
      <div className="subarea-split-actions">
        {context.onViewChange && <button type="button" className="icon-button subarea-view-toggle"
          aria-label="切换为整页浏览" data-tip="切换为整页浏览"
          onClick={() => context.onViewChange?.("full")}>
          <Icon name="expand" size={16} />
        </button>}
        {task && <button ref={more} type="button" className="icon-button"
          aria-label="更多子区操作" data-tip="更多子区操作" aria-haspopup="menu" aria-expanded={!!menu}
          onClick={toggleMenu}>
          <Icon name="more" size={18} />
        </button>}
        <button type="button" className="icon-button" aria-label="关闭子区" aria-keyshortcuts="Escape" data-tip="关闭子区 · Esc" onClick={onClose}>
          <Icon name="close" size={18} />
        </button>
      </div>
    </header>
    {write.feedback && <div className="subarea-split-feedback">{write.feedback}</div>}
    {menu && <ContextMenu x={menu.x} y={menu.y} label="子区操作" groups={groups} onClose={reason => {
      setMenu(null);
      if (reason === "escape") more.current?.focus({ preventScroll: true });
    }} />}
  </>;
}
