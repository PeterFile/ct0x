import { useContext, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import { CircleDot, Layers, User } from "lucide-react";
import { Icon } from "../../Icon";
import { channelPath, query, readJournal, request } from "../../api/client";
import { markMessageUpdated } from "../../api/events";
import { useQuery } from "../../api/queries";
import type { DeadLetter, DeadLetterInput, DeadLetterQuery, DeadLetterResult, Member, Message, Page } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Disclosure } from "../../ui/Accordion";
import { DialogSurface } from "../../ui/Dialog";
import { FilterBar } from "../../ui/FilterBar";
import { timestamp } from "../../ui/format";
import { CursorPagination } from "../../ui/Pagination";
import { MemberWork } from "../members/MemberWork";
import { useWrite } from "../operations/shared";
import { ScheduleFailures } from "../schedules/ScheduleFailures";
import { recipientNames, type RecipientNames } from "./mentions";
import "./dead-letters.css";

const states = { open: "待处理", replayed: "已请求重放", archived: "已归档" };
const stages = { route: "未能安排", delivery: "未能投递", recovery: "结果待核对" };

const stateOptions = (Object.keys(states) as DeadLetter["state"][]).map(value => ({ value, label: states[value] }));
const stageOptions = (Object.keys(stages) as DeadLetter["stage"][]).map(value => ({ value, label: stages[value] }));

type Props = {
  path: string;
  trigger: HTMLButtonElement;
  fallback?: RefObject<HTMLButtonElement | null>;
  messageId?: string;
  channelName?: string;
  members: Member[];
  readOnly: boolean;
  revision: number;
  onLocate: (message: Message) => void;
  onPlan?: (id: string) => void;
  onChange: () => void;
  onClose: () => void;
};

function recipients(names: RecipientNames, ids?: string[]) {
  return ids?.map(id => names.get(id)?.recipient ?? "成员 " + id).join("、") || "自动安排";
}

function Original({ text }: { text: string }) {
  const [expanded, setExpanded] = useState(false);
  const excerpt = text.slice(0, 200).split("\n", 4).join("\n");
  return <p className="dead-letter-original">
    {expanded || text === excerpt ? text : excerpt + "…"}
    {text !== excerpt && <Button type="button" variant="link" aria-expanded={expanded}
      onClick={() => setExpanded(!expanded)}>{expanded ? "收起原文" : "展开原文"}</Button>}
  </p>;
}

function Reassign({ letter, names, members, disabled, cancel, submit }: {
  letter: DeadLetter;
  names: RecipientNames;
  members: Member[];
  disabled: boolean;
  cancel: () => void;
  submit: (ids: string[]) => void;
}) {
  const multiple = letter.stage === "route";
  const [selected, setSelected] = useState<string[]>([]);
  const available = members.filter(member => member.status === "active" && (!member.task_id || member.task_id === letter.message.task_id));
  const missing = selected.some(id => !available.some(member => member.id === id));
  return <fieldset className="dead-letter-editor" disabled={disabled}>
    <legend>改派给{multiple && "（可多选）"}</legend>
    {!available.length && <p>暂无可选收件人。请先检查频道成员。</p>}
    <div>{available.map(member => <label key={member.id}>
      <input type={multiple ? "checkbox" : "radio"} name="recipient" checked={selected.includes(member.id)}
        disabled={selected.length >= 64 && !selected.includes(member.id)}
        onChange={event => setSelected(!multiple ? [member.id] : event.target.checked ? [...selected, member.id] :
          selected.filter(id => id !== member.id))} />
      {recipients(names, [member.id])}
    </label>)}</div>
    {selected.length >= 64 && <p>一次最多改派给 64 位成员。</p>}
    {missing && <p role="alert">所选成员已不可用，请取消后重新选择。</p>}
    <div className="button-row">
      <Button type="button" variant="secondary" onClick={cancel}>取消改派</Button>
      <Button type="button" variant="primary" disabled={!selected.length || missing} onClick={() => submit(selected)}>改派并重放</Button>
    </div>
  </fieldset>;
}

function canReplay(letter: DeadLetter) {
  return letter.state === "open" && letter.stage !== "recovery" && letter.can_replay;
}

function canReassign(letter: DeadLetter) {
  return letter.state === "open" && letter.stage !== "recovery" && letter.can_reassign;
}

type DialogProps = Pick<Props, "trigger" | "fallback" | "channelName" | "onPlan" | "onClose"> & {
  children?: ReactNode;
  onCancel?: () => void;
  busy?: boolean;
  search?: RefObject<HTMLInputElement | null>;
};

function DeadLetterDialog({ trigger, fallback, channelName, children, onPlan, onClose, onCancel, busy, search }: DialogProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [source, setSource] = useState<"channel" | "schedules">(children ? "channel" : "schedules");
  const schedules = source === "schedules" ? onPlan : undefined;
  useLayoutEffect(() => {
    const node = dialog.current!;
    if (!search?.current) node.querySelector("select")?.focus();
    return () => {
      if (trigger.isConnected || !fallback?.current) return;
      if (node.open) node.close();
      fallback.current.focus({ preventScroll: true });
    };
  }, [trigger, fallback, search]);

  return <DialogSurface open ref={dialog} trigger={trigger} initialFocus={search} dismissOnBackdrop={false}
    className="ui-dialog dead-letters" aria-label="死信中心" onDismiss={schedules || !onCancel ? onClose : onCancel}>
    <header className="ui-dialog-header">
      <h2>死信中心</h2>
      <span>{schedules ? (children ? "整个工作区" : "定时工作 · 整个工作区") : channelName && "#" + channelName}</span>
      <Button type="button" variant="icon" aria-label="关闭死信中心" data-tip="关闭" onClick={onClose}><Icon name="close" size={16} /></Button>
    </header>
    {children && onPlan && <SegmentedControl compact className="dead-letter-sources" label="死信来源" value={source}
      items={[{ value: "channel", label: "频道消息", disabled: busy }, { value: "schedules", label: "定时工作", disabled: busy }]}
      onChange={setSource} />}
    {schedules ? <ScheduleFailures onPlan={id => { onClose(); schedules(id); }} /> : children}
  </DialogSurface>;
}

export function ScheduleDeadLetters({ onPlan }: { onPlan: (id: string) => void }) {
  const [trigger, open] = useState<HTMLButtonElement>();
  return <>
    <Button variant="ghost" size="sm" aria-haspopup="dialog" onClick={event => open(event.currentTarget)}>
      <Icon name="deadLetters" size={15} />死信中心
    </Button>
    {trigger && createPortal(<DeadLetterDialog trigger={trigger} onPlan={onPlan} onClose={() => open(undefined)} />, document.body)}
  </>;
}

export function DeadLetters({ path, trigger, fallback, messageId, channelName, members, readOnly, revision, onLocate, onPlan, onChange, onClose }: Props) {
  const channelBody = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const editTrigger = useRef<HTMLButtonElement | null>(null);
  const [filter, setFilter] = useState<DeadLetterQuery>(messageId ? { state: "all", message_id: messageId } : { state: "open" });
  const [cursors, setCursors] = useState<string[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [editing, setEditing] = useState("");
  const [issue, setIssue] = useState("");
  const [refresh, setRefresh] = useState(0);
  const firstPage = filter.state === "open" && !filter.q && !filter.stage && !filter.recipient_member_id && !cursors.length;
  const work = useContext(MemberWork);
  const endpoint = path + "/dead-letters";
  const url = query(endpoint, { ...filter, limit: 25, before: cursors.at(-1) });
  const page = useQuery<Page<DeadLetter>>(url, revision + refresh);
  const write = useWrite(request, onChange);
  const loading = !("revision" in page) || page.revision !== revision + refresh;
  const items = page.data?.items ?? [];
  const wrongScope = items.some(item => channelPath(item.message) !== path || (filter.message_id && item.message.id !== filter.message_id));
  const error = wrongScope ? "收到其他位置的记录，请重新读取。" : page.error;
  const disabled = readOnly || write.busy || loading || !!error;
  const open = items.filter(item => item.state === "open");
  const batch = open.filter(item => selected.includes(item.id));
  const names = recipientNames(members);
  const cursor = page.data?.next_cursor;
  const next = cursor && !cursors.includes(cursor) ? cursor : undefined;
  const editingCurrent = !readOnly && items.some(letter => letter.id === editing && canReassign(letter));

  useLayoutEffect(() => {
    if (editing) channelBody.current?.querySelector<HTMLElement>(".dead-letter-editor :enabled")?.focus();
  }, [editing]);

  function cancelEdit() {
    setEditing("");
    editTrigger.current?.focus();
  }

  function change(next: DeadLetterQuery, cursors: string[] = []) {
    setFilter(next);
    setCursors(cursors);
    setSelected([]);
    setEditing("");
    setIssue("");
    write.dismiss();
  }

  async function resolve(action: DeadLetterInput["action"], letters: DeadLetter[], targets?: string[]) {
    if (disabled || !letters.length) return;
    const body: DeadLetterInput = { action, items: letters.map(letter => ({ id: letter.id, recipient_member_ids: targets })) };
    const target = endpoint + "/actions";
    const pending = readJournal();
    if (!pending || pending.some(entry => {
      if (entry.path !== target || JSON.stringify(entry.body) === JSON.stringify(body)) return false;
      const items = (entry.body as DeadLetterInput)?.items;
      return !Array.isArray(items) || items.some(item => letters.some(letter => letter.id === item?.id));
    })) {
      setIssue("有处理结果尚未确认。请先到「写入待确认」核对原请求。");
      return;
    }
    setIssue("");
    const result = await write.send<DeadLetterResult>(target, "POST", body, {
      action: action === "archive" ? "归档" : "重放", target: letters.length + " 条死信",
      receipt: response => response.items.map(item => {
        const original = letters.find(letter => letter.id === item.id)!;
        markMessageUpdated(path, original.message.id);
        const source = letters.length === 1 ? "" : "#" + original.message.sequence + " " + recipients(names, original.recipient_member_ids) + "　";
        return source + (item.status === "skipped" ? "未处理。" : "") + item.detail;
      }).join("\n"),
    });
    if (result) {
      const skipped = result.items.filter(item => item.status === "skipped").map(item => item.id);
      setSelected(current => current.filter(id => !letters.some(letter => letter.id === id) || skipped.includes(id)));
      if (!skipped.includes(editing)) setEditing("");
    }
  }

  return <DeadLetterDialog trigger={trigger} fallback={fallback} channelName={channelName} onPlan={onPlan}
    onClose={onClose} onCancel={editingCurrent ? cancelEdit : onClose} busy={write.busy || editingCurrent} search={search}>
    <div className="ui-dialog-body" ref={channelBody}>
      <FilterBar label="筛选死信" searchLabel="搜索死信" placeholder="搜索原文或失败原因" searchRef={search} disabled={write.busy}
        definitions={[
          { id: "state", label: "状态", single: true, icon: <CircleDot size={16} aria-hidden />, options: stateOptions },
          { id: "stage", label: "阶段", single: true, icon: <Layers size={16} aria-hidden />, options: stageOptions },
          { id: "recipient_member_id", label: "收件人", single: true, optional: true, icon: <User size={16} aria-hidden />,
            options: members.map(member => ({ value: member.id, label: recipients(names, [member.id]) })) },
        ]}
        value={{ search: filter.q ?? "", filters: {
          state: filter.state && filter.state !== "all" ? [filter.state] : [],
          stage: filter.stage ? [filter.stage] : [],
          recipient_member_id: filter.recipient_member_id ? [filter.recipient_member_id] : [],
        } }}
        onChange={({ search, filters }) => change({
          message_id: filter.message_id, q: search,
          state: stateOptions.find(item => item.value === filters.state?.[0])?.value ?? "all",
          stage: stageOptions.find(item => item.value === filters.stage?.[0])?.value,
          recipient_member_id: filters.recipient_member_id?.[0],
        })} />
      {filter.message_id && <p>仅显示这一条消息的记录。<Button type="button" variant="link" disabled={write.busy}
        onClick={() => change({ state: "open" })}>查看全频道</Button></p>}
      {error && <AlertBanner size="sm" variant="danger" title={<>死信读取失败。{error}</>} action={{ label: "重新读取", onClick: () => setRefresh(n => n + 1), disabled: loading }} />}
      {loading && <p role="status">{page.data ? "正在刷新死信…" : "正在读取死信…"}</p>}
      {!wrongScope && items.map(letter => {
        const { message, turn_id: turn } = letter;
        const target = recipients(names, letter.recipient_member_ids);
        const actionable = !readOnly && letter.state === "open";
        const review = letter.stage === "recovery" && members.find(member => member.id === letter.recipient_member_ids?.[0]);
        const checked = actionable && selected.includes(letter.id);
        return <article key={letter.id} aria-label={`消息 #${message.sequence} · ${target}`} data-selected={checked}>
          <header>
            {actionable && <input type="checkbox" aria-label={`选择消息 #${message.sequence} · ${target}`} checked={checked}
              disabled={disabled} onChange={event => setSelected(event.target.checked ? [...selected, letter.id] : selected.filter(id => id !== letter.id))} />}
            <strong>{target}</strong>
            {timestamp(letter.failed_at)}
          </header>
          <Original text={message.content} />
          <p><span>{stages[letter.stage]} · {states[letter.state]}</span>　{letter.reason}</p>
          {letter.advice && <p>{letter.advice}</p>}
          <Disclosure label="重试历史">
            <ol>
              <li>{timestamp(message.created_at)} 发送原消息 #{message.sequence}</li>
              {letter.history?.map((step, index) => <li key={index}>{timestamp(step.at)} {step.detail}
                {!!step.recipient_member_ids?.length && " · " + recipients(names, step.recipient_member_ids)}</li>)}
            </ol>
          </Disclosure>
          <div className="dead-letter-actions">
            <Button type="button" variant="link" onClick={() => { onClose(); onLocate(message); }}>定位原消息</Button>
            {actionable && <>
              {turn && review && work && <Button type="button" variant="secondary" size="sm" onClick={() => { onClose(); work.onRun(review, turn, "reconcile"); }}>核对原运行</Button>}
              {canReplay(letter) && <Button type="button" variant="secondary" size="sm" disabled={disabled || editingCurrent} onClick={() => void resolve("replay", [letter])}>重放</Button>}
              {canReassign(letter) && <Button type="button" variant="secondary" size="sm" disabled={disabled}
                aria-expanded={editing === letter.id} onClick={event => {
                  editTrigger.current = event.currentTarget;
                  setEditing(editing === letter.id ? "" : letter.id);
                }}>改派</Button>}
              <Button type="button" variant="ghost" size="sm" disabled={disabled || editingCurrent} onClick={() => void resolve("archive", [letter])}>归档</Button>
            </>}
          </div>
          {editingCurrent && editing === letter.id &&
            <Reassign letter={letter} names={names} members={members} disabled={disabled} cancel={cancelEdit}
              submit={targets => void resolve("replay", [letter], targets)} />}
        </article>;
      })}
      {!error && !loading && !items.length && <EmptyState compact announce={false} variant={firstPage ? "first-use" : "no-results"}
        title={firstPage ? "暂无待处理的死信" : "没有匹配的死信"} />}
      {(!!cursors.length || !!next) && <CursorPagination aria-label="死信分页" disabled={write.busy}
        previous={{ disabled: !cursors.length, onClick: () => change(filter, cursors.slice(0, -1)) }}
        next={{ disabled: loading || !!error || !next, onClick: () => next && change(filter, [...cursors, next]) }} />}
    </div>
    <footer className="ui-dialog-footer">
      {issue ? <p role="alert">{issue}</p> : write.feedback}
      {!readOnly && !!open.length && !wrongScope && <div className="dead-letter-actions">
        <label><input type="checkbox" disabled={disabled} checked={batch.length === open.length}
          onChange={event => setSelected(event.target.checked ? open.map(item => item.id) : [])} />全选本页{batch.length ? `（${batch.length}）` : ""}</label>
        <Button type="button" variant="ghost" size="sm" disabled={disabled || editingCurrent || !batch.length}
          onClick={() => void resolve("archive", batch)}>批量归档</Button>
        <Button type="button" variant="primary" size="sm" disabled={disabled || editingCurrent || !batch.length || !batch.every(canReplay)}
          onClick={() => void resolve("replay", batch)}>批量重放</Button>
      </div>}
      {readOnly ? "频道已归档，仅供查看。" : batch.some(letter => !canReplay(letter))
        ? "已选记录中有无法直接重放的消息，请先取消勾选。" : "归档会保留原消息和历史。重放后可在原消息处核对接收情况。"}
    </footer>
  </DeadLetterDialog>;
}
