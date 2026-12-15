import { useEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { query } from "../../api/client";
import { useCatalog, useQuery } from "../../api/queries";
import type { MessageReference, Task } from "../../api/types";
import { Icon } from "../../Icon";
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
  return createPortal(<dialog className="reference-picker" ref={dialog} aria-label={title} onClose={close}>
    <header><h2>{title}</h2>
      <button className="icon-button" type="button" aria-label="关闭" onClick={() => dialog.current?.close()}><Icon name="close" /></button>
    </header>
    {children}
  </dialog>, document.body);
}

function TaskChoices({ path, selected, choose }: {
  path: string;
  selected?: MessageReference[];
  choose: (task: Task) => void;
}) {
  const [search, setSearch] = useState("");
  const { data, error } = useCatalog<Task>(path + "/tasks", 0);
  const matches = data?.filter(task => task.title.toLowerCase().includes(search.trim().toLowerCase()));
  const title = "搜索历史任务";
  return <>
    <input autoFocus type="search" aria-label={title} placeholder={title} value={search} onChange={event => setSearch(event.target.value)} />
    <div className="reference-choices">
      {error ? <p role="alert">{error}</p> : !matches ? <p role="status">正在读取…</p> :
        !matches.length ? <p>没有匹配的任务</p> :
        matches.map(task => <button key={task.id} type="button" onClick={() => choose(task)}
          disabled={selected?.some(item => item.kind === "task" && item.task_id === task.id)}>
          {task.title}<small>{task.id.slice(0, 8)}</small>
        </button>)}
    </div>
  </>;
}

type PickerProps = {
  path: string;
  subareaId?: string;
  selected?: MessageReference[];
  onSelect: (item: MessageReference) => void;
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
    <input autoFocus type="search" aria-label="搜索项目文件" placeholder="搜索项目文件" value={search} onChange={event => setSearch(event.target.value)} />
    <div className="reference-choices">
      {error ? <p role="alert">{error}</p> : !data || term !== search ? <p role="status">正在查找…</p> :
        data.items.length ? data.items.map(item => <button type="button" key={refKey(item)} onClick={() => onSelect(item)}
          disabled={selected?.some(ref => refKey(ref) === refKey(item))}>{label(item)}</button>) : <p>没有匹配的文件</p>}
      {data?.partial && <p>只列出了部分文件，请细化搜索。</p>}
    </div>
  </>;
}

export function ReferencePicker(props: PickerProps) {
  const [kind, setKind] = useState<"file" | "task">();
  function choose(item: MessageReference) {
    props.onSelect(item);
    setKind(undefined);
  }
  const title = "引用文件或任务";
  return <>
    <button type="button" className="icon-button" aria-label={title} title={title}
      disabled={(props.selected?.length ?? 0) >= 16} onClick={() => setKind("file")}><Icon name="folder" /></button>
    {kind && <PickerDialog title={title} close={() => setKind(undefined)}>
      <div className="button-row">
        <button type="button" aria-pressed={kind === "file"} onClick={() => setKind("file")}>项目文件</button>
        <button type="button" aria-pressed={kind === "task"} onClick={() => setKind("task")}>历史任务</button>
      </div>
      {kind === "file" ? <FileChoices {...props} onSelect={choose} /> :
        <TaskChoices path={props.path} selected={props.selected} choose={task =>
          choose({ kind: "task", task_id: task.id, title: task.title, revision: task.revision })} />}
    </PickerDialog>}
  </>;
}
