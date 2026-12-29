import { t } from "../../i18n/chat";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { errorText, pendingWrites, query, request } from "../../api/client";
import { useCatalog, useQuery } from "../../api/queries";
import type { Message, MessageReference, Task, TaskWorkInput } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { Dialog, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { Input } from "../../ui/Input";
import { Tabs } from "../../ui/Tabs";
import { Icon } from "../../Icon";
import { TaskMark } from "../operations/StatusMark";
import { taskStatusLabel } from "../operations/task-status";
import { plainMessageExcerpt } from "./MessageContent";
import type { RecipientNames } from "./mentions";
import "./references.css";

function refKey(item: MessageReference) {
  return item.kind === "file" ? JSON.stringify(["file", item.copy_id, item.path]) : JSON.stringify(["task", item.task_id]);
}

function label(item: MessageReference) {
  return item.kind === "file" ? item.copy_name + " " + item.path : t("任务 ") + item.title;
}

type FileItem = Extract<MessageReference, { kind: "file" }>;

function shortPath(item: FileItem, items: MessageReference[]) {
  if (item.path.length <= 60) return;
  const parts = item.path.split("/");
  for (let count = 2; count < parts.length; count++) {
    const tail = parts.slice(-count).join("/");
    if (item.path.length - tail.length < 24) return;
    if (!items.some(other => other.kind === "file" && other.copy_id === item.copy_id && other.path !== item.path &&
      (other.path === tail || other.path.endsWith("/" + tail)))) return "…/" + tail;
  }
}

function FileReference({ item, items }: { item: FileItem; items: MessageReference[] }) {
  const tail = shortPath(item, items);
  if (!tail) return <span className="reference-file">{item.copy_name} <code>{item.path}</code></span>;
  return <Disclosure variant="plain" className="reference-file" chevron={false}
    summaryProps={{ "aria-label": label(item) }}
    label={<>{item.copy_name}<span> <code>{tail}</code></span><Icon name="down" size={13} /></>}>
    <code>{item.path}</code>
  </Disclosure>;
}

export function ReferenceList({ items, onRemove, onOpenTask, linked }: {
  items?: MessageReference[];
  onRemove?: (item: MessageReference) => void;
  onOpenTask?: (id: string) => void;
  linked?: { reference: MessageReference; action: ReactNode };
}) {
  if (!items?.length) return null;
  return <ul className="chat-references" aria-label={t("引用来源")}>{items.map(item => linked?.reference === item ?
    <li key={refKey(item)} className="reference-linked">{linked.action}</li> : <li key={refKey(item)} data-kind={item.kind}>
    <Icon size={15} name={item.kind === "file" ? "file" : "tasks"} />
    {item.kind === "file" ? <FileReference item={item} items={items} /> : onOpenTask ?
      <Button type="button" variant="link" onClick={() => onOpenTask(item.task_id)}>{label(item)}</Button> :
      <span>{label(item)}</span>}
    {onRemove && <Button type="button" variant="icon" aria-label={t("移除引用 {0}", label(item))} onClick={() => onRemove(item)}>
      <Icon name="close" size={15} />
    </Button>}
  </li>)}</ul>;
}

export function MessageReferences({ message, latest, task, subareaId, names, onOpenTask }: {
  message: Message; latest?: string; task?: Task; subareaId?: string; names: RecipientNames; onOpenTask: (id: string) => void;
}) {
  const references = message.references;
  if (!latest) return <ReferenceList items={references} onOpenTask={onOpenTask} />;
  const shared = task && references?.find(item => item.kind === "task" && item.task_id === latest &&
    item.title === task.title && (item.revision === undefined || item.revision === task.revision));
  const owner = task?.assignee_member_id ? names.get(task.assignee_member_id) : undefined;
  const responsible = !task?.assignee_member_id ? t("待分派") : !owner ? t("负责人不可用") :
    owner.active ? owner.recipient : owner.recipient + t(" 已离开");
  const description = task && [shared && t("引用来源"), task.title, taskStatusLabel(task), responsible].filter(Boolean).join(" ");
  const compact = !task || !shared && latest === subareaId && message.subarea_id === subareaId;
  const action = <button type="button" className="message-task" aria-label={t("查看关联任务")} aria-description={description} onClick={() => onOpenTask(latest)}>
    <Icon name="tasks" size={15} />
    {compact ? t("查看关联任务") : <>
      <strong>{shared && t("引用及关联 ")}{task.title}</strong>
      <span><TaskMark task={task} />{taskStatusLabel(task)}</span>
      <span>{responsible}</span>
    </>}
  </button>;
  return <>
    <ReferenceList items={references} onOpenTask={onOpenTask} linked={shared ? { reference: shared, action } : undefined} />
    {!shared && action}
  </>;
}

type PickerLayer = { trigger?: HTMLElement | null; returnFocus?: () => void };

function PickerDialog({ title, children, layer, trigger, returnFocus }: PickerLayer & {
  title: string; children: ReactNode; layer: ReturnType<typeof useDialogExit>;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    dialog.current?.querySelector<HTMLInputElement>('input[type="search"]')?.focus();
  }, []);
  return createPortal(<Dialog {...layer} ref={dialog} className="reference-picker" trigger={trigger} title={title} onClose={returnFocus}>
    {children}
  </Dialog>, document.body);
}

function TaskChoices({ path, names, selected, choose }: {
  path: string;
  names?: RecipientNames;
  selected?: MessageReference[];
  choose: (task: Task) => void;
}) {
  const [search, setSearch] = useState("");
  const [showIds, setShowIds] = useState(false);
  const { data, error } = useCatalog<Task>(path + "/tasks", 0);
  const activeOnly = !!names;
  const matches = data?.filter(task => (!activeOnly || (task.assignee_member_id && ["queued", "running", "waiting_answer", "partial", "awaiting_review", "blocked"].includes(task.status))) &&
    task.title.toLowerCase().includes(search.trim().toLowerCase()));
  const title = activeOnly ? t("搜索活跃子区") : t("搜索历史任务");
  const titles = new Map<string, number>();
  const prefixes = new Map<string, number>();
  for (const task of matches ?? []) {
    const key = task.title.trim().toLowerCase();
    const prefix = task.id.slice(0, 8);
    titles.set(key, (titles.get(key) ?? 0) + 1);
    prefixes.set(prefix, (prefixes.get(prefix) ?? 0) + 1);
  }
  return <>
    <div className="reference-filter">
      <Input autoFocus type="search" aria-label={title} placeholder={activeOnly ? t("按子区标题搜索") : t("按任务标题搜索")}
        leadingIcon={<Icon name="search" size={16} />} value={search} onValueChange={setSearch} />
      {!!matches?.length && <Button type="button" variant="link" aria-pressed={showIds} onClick={() => setShowIds(!showIds)}>
        {showIds ? t("收起编号") : t("显示编号")}
      </Button>}
    </div>
    <div className="reference-choices">
      {error ? <AlertBanner size="sm" variant="danger" title={<>{activeOnly ? t("活跃子区") : t("历史任务")}{t("读取失败：")}{error}</>}>
        {activeOnly ? t("关闭后重新打开可重试。") : t("切到项目文件再回来可重试。")}
      </AlertBanner> :
        !matches ? <p role="status">{activeOnly ? t("正在读取活跃子区…") : t("正在读取历史任务…")}</p> :
        !matches.length ? <EmptyState compact variant="no-results" title={activeOnly ? t("没有匹配的活跃子区") : t("没有匹配的任务")} /> :
        matches.map(task => {
          const chosen = selected?.some(item => item.kind === "task" && item.task_id === task.id);
          const duplicate = (titles.get(task.title.trim().toLowerCase()) ?? 0) > 1;
          const prefix = task.id.slice(0, 8);
          const number = showIds || (prefixes.get(prefix) ?? 0) > 1 ? task.id : prefix;
          return <button key={task.id} type="button" disabled={chosen} onClick={() => choose(task)}
            aria-description={t("{0}任务编号 {1}", activeOnly ? t("选择即发送原话。") : "", task.id)}>
            <span className="reference-title">{task.title}
              {(showIds || duplicate) && <code aria-hidden="true">{number}</code>}
            </span>
            {chosen && <small>{t("已引用")}</small>}
            {names && task.assignee_member_id && <small className="reference-owner">
              <span>{names.get(task.assignee_member_id)?.recipient ?? t("负责人名称未知")}</span>
              <span><TaskMark task={task} />{taskStatusLabel(task)}</span>
            </small>}
          </button>;
        })}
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
    <Input autoFocus type="search" aria-label={t("搜索项目文件")} placeholder={t("输入文件名或路径")}
      leadingIcon={<Icon name="search" size={16} />} value={search} onValueChange={setSearch} />
    {term === search && !error && data?.partial && <p role="status">{t("只列出了部分文件，请细化搜索。")}</p>}
    <div className="reference-choices">
      {term !== search ? <p role="status">{t("正在查找…")}</p> : error ? <AlertBanner size="sm" variant="danger" title={<>{t("文件查找失败：")}{error}</>} /> :
        !data ? <p role="status">{t("正在查找…")}</p> : data.items.length ? data.items.map(item => {
          const chosen = selected?.some(ref => refKey(ref) === refKey(item));
          return <button type="button" key={refKey(item)} onClick={() => onSelect(item)} disabled={chosen}
            aria-label={label(item)} aria-description={chosen ? t("已引用") : undefined}>
            {item.kind === "file" ? <span className="reference-title">{item.copy_name}<code>{item.path}</code></span> : label(item)}
            {chosen && <small>{t("已引用")}</small>}
          </button>;
        }) : <EmptyState compact variant="no-results" title={t("没有匹配的文件")} />}
    </div>
  </>;
}

export function ReferenceDialog({ trigger, returnFocus, onClose, ...props }: Omit<PickerProps, "label"> & PickerLayer & { onClose: () => void }) {
  const layer = useDialogExit(onClose);
  const [kind, setKind] = useState<"file" | "task">("file");
  function choose(item: MessageReference) {
    props.onSelect(item);
    layer.onDismiss();
  }
  return <PickerDialog title={t("引用文件或任务")} layer={layer} trigger={trigger} returnFocus={returnFocus}>
    <Tabs label={t("引用来源")} value={kind} onValueChange={setKind} activationMode="manual" focusPanel={false}
      className="reference-tabs" panelClassName="reference-panel" items={[
        { value: "file", label: t("项目文件"), content: <FileChoices {...props} onSelect={choose} /> },
        { value: "task", label: t("历史任务"), content: <TaskChoices path={props.path} selected={props.selected} choose={task =>
          choose({ kind: "task", task_id: task.id, title: task.title, revision: task.revision })} /> },
      ]} />
  </PickerDialog>;
}

export function ReferencePicker(props: PickerProps) {
  const [open, setOpen, key] = useDialogEntry<true>();
  const trigger = useRef<HTMLButtonElement>(null);
  const title = t("引用文件或任务");
  return <>
    <Button ref={trigger} type="button" variant={props.label ? "secondary" : "icon"} size="sm" aria-label={title} data-tip={props.label ? undefined : t("引用")}
      disabled={(props.selected?.length ?? 0) >= 16} onClick={() => setOpen(true)}>
      <Icon name="file" size={props.label ? 16 : 18} />{props.label}
    </Button>
    {open && <ReferenceDialog key={key} {...props} trigger={trigger.current} onClose={() => setOpen(undefined)} returnFocus={() => {
      const button = trigger.current;
      if (button?.disabled) button.form?.querySelector<HTMLButtonElement>(".chat-references li:last-child button")?.focus();
    }} />}
  </>;
}

type SyncTarget = { id: string; title?: string };
type Delivery = { target: SyncTarget; receipt: Promise<TaskWorkInput> };
const deliveries = new Map<string, Delivery>();

export function SyncMessage({ path, names, message, close, returnFocus }: {
  path: string; names: RecipientNames; message: Message; close: () => void; returnFocus?: () => void;
}) {
  const layer = useDialogExit(close);
  const url = path + "/messages/" + encodeURIComponent(message.id) + "/sync";
  const [delivery, setDelivery] = useState(() => deliveries.get(url));
  const [status, setStatus] = useState("");
  const [failure, setFailure] = useState("");
  const [target, setTarget] = useState(delivery?.target);
  const pending = pendingWrites().find(item => item.path === url && item.method === "POST");
  const retryId = (pending?.body as { task_id?: string } | undefined)?.task_id;
  const content = plainMessageExcerpt(message.content);

  useEffect(() => {
    if (!delivery) return;
    let current = true;
    const { target, receipt } = delivery;
    receipt.then(result => {
      if (!current) return;
      setDelivery(undefined);
      setStatus(result?.task_id === target.id ? t("已同步到{0}", target.title ?? t("原子区")) : t("回执未能确认目标，请到原子区核对。"));
    }, error => {
      if (!current) return;
      setDelivery(undefined);
      setFailure(errorText(error));
    });
    return () => { current = false; };
  }, [delivery]);

  function submit(next: SyncTarget) {
    if (deliveries.has(url) || (pending && retryId !== next.id)) return;
    setFailure("");
    setTarget(next);
    const receipt = request<TaskWorkInput>(url, { method: "POST", body: { task_id: next.id }, key: pending?.key });
    const action = { target: next, receipt };
    deliveries.set(url, action);
    const done = () => deliveries.delete(url);
    receipt.then(done, done);
    setDelivery(action);
  }

  return <PickerDialog title={t("同步到子区")} layer={layer} returnFocus={returnFocus}>
    <div className="sync-original" aria-label={t("原消息")}>
      {content.length > 86 ? <Disclosure variant="plain" label={content.slice(0, 80) + "…"}>
        <p>{content}</p>
      </Disclosure> : <p>{content || t("原消息")}</p>}
      {!!message.references?.length && <div className="sync-references">
        <span>{t("原消息引用")}</span><ReferenceList items={message.references} />
      </div>}
    </div>
    {failure && <p role="alert">{failure}</p>}
    {status ? <p role="status">{status}</p> : delivery ? <div role="status">
      {t("正在同步到{0}…", delivery.target.title ?? t("原子区"))}
      <p>{t("关闭窗口不会撤回这次同步。")}</p>
    </div> : pending ? <div className="sync-pending">
      {!failure && <p>{t("同步结果待确认")}</p>}
      {retryId && target?.id === retryId && target.title && <p>{t("原子区为「{0}」", target.title)}</p>}
      {retryId ? <>
        <p>{t("子区编号")} <code>{retryId}</code></p>
        <Button variant="secondary" type="button" onClick={() => submit({ id: retryId, title: target?.id === retryId ? target.title : undefined })}>{t("重试原子区同步")}</Button>
      </> : <p>{t("未能识别原子区，请到「写入待确认」核对。")}</p>}
    </div> : <>
      <p className="sync-effect">{t("点选活跃子区即把原话发给负责人")}</p>
      <TaskChoices path={path} names={names} choose={task => submit({ id: task.id, title: task.title })} />
    </>}
  </PickerDialog>;
}
