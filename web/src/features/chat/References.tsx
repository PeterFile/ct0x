import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { errorText, pendingWrites, query, request } from "../../api/client";
import { useCatalog, useQuery } from "../../api/queries";
import type { MessageReference, Task } from "../../api/types";
import { Icon } from "../../Icon";
import { taskStatusLabel } from "../operations/task-status";
import type { RecipientNames } from "./mentions";
import "./references.css";

function refKey(item: MessageReference) {
  return item.kind === "file" ? item.copy_id + "/" + item.path : item.task_id;
}

function label(item: MessageReference) {
  return item.kind === "file" ? item.copy_name + " · " + item.path : "任务 · " + item.title;
}

export function ReferenceList({ items, onRemove, onOpenTask }: {
  items?: MessageReference[];
  onRemove?: (item: MessageReference) => void;
  onOpenTask?: (id: string) => void;
}) {
  if (!items?.length) return null;
  return <ul className="chat-references" aria-label="引用来源">{items.map(item => <li key={refKey(item)}>
    <Icon size={15} name={item.kind === "file" ? "file" : "tasks"} />
    {item.kind === "task" && onOpenTask ?
      <button type="button" onClick={() => onOpenTask(item.task_id)}>{label(item)}</button> :
      <span>{label(item)}</span>}
    {onRemove && <button type="button" className="icon-button" aria-label={"移除引用 " + label(item)} onClick={() => onRemove(item)}>
      <Icon name="close" size={15} />
    </button>}
  </li>)}</ul>;
}

function PickerDialog({ title, children, close }: { title: string; children: ReactNode; close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (!dialog.current?.open) dialog.current?.showModal();
  }, []);
  return createPortal(<dialog className="ui-dialog reference-picker" ref={dialog} aria-label={title} onClose={close}
    onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}>
    <header className="ui-dialog-header"><h2>{title}</h2>
      <button className="icon-button" type="button" aria-label="关闭" onClick={() => dialog.current?.close()}><Icon name="close" /></button>
    </header>
    <div className="ui-dialog-body">
      {children}
    </div>
  </dialog>, document.body);
}

function TaskChoices({ path, names, selected, choose }: {
  path: string;
  names?: RecipientNames;
  selected?: MessageReference[];
  choose: (task: Task) => void;
}) {
  const [search, setSearch] = useState("");
  const { data, error } = useCatalog<Task>(path + "/tasks", 0);
  const activeOnly = !!names;
  const matches = data?.filter(task => (!activeOnly || (task.assignee_member_id && ["queued", "running", "waiting_answer", "partial", "awaiting_review", "blocked"].includes(task.status))) &&
    task.title.toLowerCase().includes(search.trim().toLowerCase()));
  const title = activeOnly ? "搜索活跃子区" : "搜索历史任务";
  return <>
    <label className="reference-search">
      <Icon name="search" size={16} />
      <input autoFocus type="search" aria-label={title} placeholder={title} value={search} onChange={event => setSearch(event.target.value)} />
    </label>
    <div className="reference-choices">
      {error ? <p role="alert">{error}</p> : !matches ? <p role="status">正在读取…</p> :
        !matches.length ? <p>{activeOnly ? "没有匹配的活跃子区" : "没有匹配的任务"}</p> :
        matches.map(task => <button key={task.id} type="button" onClick={() => choose(task)}
          disabled={selected?.some(item => item.kind === "task" && item.task_id === task.id)}>
          {task.title}<small>{names && task.assignee_member_id &&
            (names.get(task.assignee_member_id)?.recipient ?? "负责人") + " · " + taskStatusLabel(task) + " · "}{task.id.slice(0, 8)}</small>
        </button>)}
    </div>
  </>;
}

type PickerProps = {
  path: string;
  subareaId?: string;
  selected?: MessageReference[];
  onSelect: (item: MessageReference) => void;
  label?: string;
};

function FileChoices({ path, subareaId, selected, onSelect }: PickerProps) {
  const [search, setSearch] = useState("");
  const [term, setTerm] = useState("");
  useEffect(() => {
    const timer = window.setTimeout(() => setTerm(search), 180);
    return () => window.clearTimeout(timer);
  }, [search]);
  const { data, error } = useQuery<{ items: MessageReference[]; partial?: boolean }>(
    query(path + "/references", { q: term, task_id: subareaId }), 0);
  return <>
    <label className="reference-search">
      <Icon name="search" size={16} />
      <input autoFocus type="search" aria-label="搜索项目文件" placeholder="搜索项目文件" value={search} onChange={event => setSearch(event.target.value)} />
    </label>
    <div className="reference-choices">
      {error ? <p role="alert">{error}</p> : !data || term !== search ? <p role="status">正在查找…</p> :
        data.items.length ? data.items.map(item => <button type="button" key={refKey(item)} onClick={() => onSelect(item)}
          disabled={selected?.some(ref => refKey(ref) === refKey(item))}>{label(item)}</button>) : <p>没有匹配的文件</p>}
      {data?.partial && <p>只列出了部分文件，请细化搜索。</p>}
    </div>
  </>;
}

export function ReferenceDialog(props: Omit<PickerProps, "label"> & { onClose: () => void }) {
  const [kind, setKind] = useState<"file" | "task">("file");
  function choose(item: MessageReference) {
    props.onSelect(item);
    props.onClose();
  }
  return <PickerDialog title="引用文件或任务" close={props.onClose}>
    <div className="button-row reference-tabs">
      <button type="button" aria-pressed={kind === "file"} onClick={() => setKind("file")}>项目文件</button>
      <button type="button" aria-pressed={kind === "task"} onClick={() => setKind("task")}>历史任务</button>
    </div>
    {kind === "file" ? <FileChoices {...props} onSelect={choose} /> :
      <TaskChoices path={props.path} selected={props.selected} choose={task =>
        choose({ kind: "task", task_id: task.id, title: task.title, revision: task.revision })} />}
  </PickerDialog>;
}

export function ReferencePicker(props: PickerProps) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const returning = useRef(false);
  useLayoutEffect(() => {
    if (open || !returning.current) return;
    returning.current = false;
    const button = trigger.current;
    if (button?.disabled) button.form?.querySelector<HTMLButtonElement>(".chat-references li:last-child button")?.focus();
    else button?.focus();
  }, [open]);
  const title = "引用文件或任务";
  return <>
    <button ref={trigger} type="button" className={props.label ? "button-secondary" : "icon-button"} aria-label={title} data-tip={props.label ? undefined : title}
      disabled={(props.selected?.length ?? 0) >= 16} onClick={() => setOpen(true)}>
      <Icon name="file" size={props.label ? 16 : 18} />{props.label}
    </button>
    {open && <ReferenceDialog {...props} onClose={() => { returning.current = true; setOpen(false); }} />}
  </>;
}

export function SyncMessage({ path, names, messageId, close }: { path: string; names: RecipientNames; messageId: string; close: () => void }) {
  const [target, setTarget] = useState<Task>();
  const [status, setStatus] = useState("");
  const [failure, setFailure] = useState("");
  const url = path + "/messages/" + encodeURIComponent(messageId) + "/sync";
  const pending = pendingWrites().find(item => item.path === url);
  const retryId = (pending?.body as { task_id?: string })?.task_id;
  async function submit(id: string, title: string) {
    setFailure("");
    setStatus("正在同步…");
    try {
      await request(url, { method: "POST", body: { task_id: id }, key: pending?.key });
      setStatus("已同步到" + title);
    } catch (error) {
      setStatus("");
      setFailure(errorText(error));
    }
  }
  return <PickerDialog title="同步到子区" close={close}>
    {failure && <p role="alert">{failure}</p>}
    {status ? <p role="status">{status}</p> : retryId ?
      <button type="button" onClick={() => void submit(retryId, target?.title ?? "原子区")}>重试同步</button> :
      <><p>选择一个活跃子区，直接将原话发送给负责人。</p>
        <TaskChoices path={path} names={names} choose={task => { setTarget(task); void submit(task.id, task.title); }} /></>}
  </PickerDialog>;
}
