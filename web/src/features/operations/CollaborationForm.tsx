import { useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import { Icon } from "../../Icon";
import { pendingWrites } from "../../api/client";
import type { DelegationInput, HandbackInput, Member, WorkDelegation, WorkReport } from "../../api/types";
import type { RecipientNames } from "../chat/mentions";
import { Select, type Write } from "./shared";
import type { CollaborationDraft, TaskDrafts } from "./task-draft";

const encoder = new TextEncoder();

type Props = {
  path: string;
  write: Write;
  drafts: TaskDrafts;
  names: RecipientNames;
  authority: string;
  checking: boolean;
  onSent: () => void;
} & ({ members: Member[]; coordinator?: never } | { coordinator: string; members?: never });

export function CollaborationForm({ members, coordinator, names, path, drafts, authority, checking, write, onSent }: Props) {
  const delegate = !!members;
  const endpoint = path + (delegate ? "/delegations" : "/handbacks");
  const saved = useSyncExternalStore(drafts.subscribe, () => drafts.collaboration.get(endpoint));
  const [editing, setEditing] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [composing, setComposing] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const focus = useRef(false);
  const pending = () => pendingWrites().some(entry => entry.path === endpoint && entry.method === "POST");
  const unknown = pending() && !write.busy;
  const selection = saved?.reselect ? undefined : members?.find(member => member.id === saved?.member);
  const selected = selection?.id ?? "";
  const next = delegate ? selection?.id : coordinator;
  const name = next && names.get(next)?.recipient;
  const eligible = delegate ? !!members.length : !!coordinator;
  const stale = !!saved && saved.authority !== authority;
  const text = saved?.text ?? "";
  const trimmed = text.trim();
  const limit = delegate ? 4096 : 8192;
  const required = delegate ? "委派问题" : "回交说明";
  const issue = !eligible ? "当前不能提交，已保留草稿。" :
    delegate && !selected ? (saved?.member ? "原协作成员已不可用，请重新选择。" : "请选择协作成员") :
      !trimmed ? "请填写" + required : encoder.encode(trimmed).length > limit ? required + "超过 " + limit + " 字节" : "";
  const blocked = write.busy || submitting || checking || stale || !!issue || composing || unknown;

  useLayoutEffect(() => {
    if (!delegate || !saved?.member || saved.reselect || selection || checking || unknown || write.busy) return;
    if (eligible || !names.get(saved.member)?.active) drafts.saveCollaboration(endpoint, { ...saved, reselect: true });
  }, [delegate, drafts, endpoint, saved, selection, checking, unknown, write.busy, eligible, names]);

  useLayoutEffect(() => {
    if (!focus.current) return;
    focus.current = false;
    if (editing) form.current?.querySelector<HTMLElement>("select, textarea")?.focus();
    else trigger.current?.focus();
  }, [editing]);

  function update(change: Partial<CollaborationDraft>) {
    drafts.saveCollaboration(endpoint, { text, authority: saved?.authority ?? authority, member: saved?.member,
      reselect: saved?.reselect, ...change });
  }

  async function submit() {
    if (blocked || pending() || !name || !saved) return;
    const body: DelegationInput | HandbackInput = delegate ? { delegate_member_id: selected, question: trimmed } : { report: trimmed };
    setSubmitting(true);
    update({ submitted: JSON.stringify(body) });
    const receipt = await write.send<WorkReport | WorkDelegation>(endpoint, "POST", body, result => {
      if (delegate) return `委派已登记 · ${name}。投递与回报请查委派记录。`;
      const actual = "coordinator_member_id" in result && result.coordinator_member_id;
      const person = actual && names.get(actual)?.recipient;
      return `工作已回交 · ${person || "接收人待核对"}。任务状态请查概览。`;
    });
    setSubmitting(false);
    if (!receipt) return;
    drafts.clearCollaboration(endpoint, body);
    if (form.current) onSent();
  }

  const notice = unknown && <p role="status">{delegate ? "委派" : "回交"}结果待确认，请在设置的「写入待确认」核对原请求。</p>;
  if (!eligible && !saved && !editing) return notice || null;
  if (!editing && !saved) return <>
    {notice}
    {eligible && <button type="button" className="button-link collab-open" ref={trigger} disabled={write.busy || checking || unknown}
      onClick={() => { focus.current = true; setEditing(true); }}>
      <Icon name={delegate ? "plus" : "reply"} size={14} />
      {delegate ? "发起委派" : `回交给当前协调员 · ${name}`}
    </button>}
  </>;
  return <form className="collab-form" ref={form} onSubmit={event => {
    event.preventDefault();
    void submit();
  }}>
    {delegate && <fieldset disabled={write.busy || unknown || !eligible}>
      <Select label="协作成员" name="member" people={members} placeholder="选择本任务的协作成员" required
        options={members.map(member => [member.id, names.get(member.id)?.recipient ?? member.name ?? member.id] as const)}
        selected={selected} onChange={member => update({ member, reselect: false })} />
    </fieldset>}
    <label>{required}<textarea name={delegate ? "question" : "report"} required value={text} readOnly={write.busy || unknown}
      onCompositionStart={() => setComposing(true)} onCompositionEnd={() => setComposing(false)}
      onChange={event => update({ text: event.target.value })} /></label>
    {!delegate && eligible && <p>本次接收协调员　<strong>{name}</strong></p>}
    {notice || (stale && eligible && !checking ? <p role="status">
      {delegate ? "负责人的执行或分派已变化。" : "负责人轮次或接收协调员已变化。"}
      <button type="button" className="button-link" disabled={write.busy} onClick={() => update({ authority })}>
        已核对本轮与接收人
      </button>
    </p> : issue && !checking && <p className="muted" role="status">{issue}</p>)}
    <div className="button-row">
      <button type="submit" className="primary" disabled={blocked}>
        {submitting ? delegate ? "正在登记委派…" : "正在回交…" : delegate ? "委派工作" : "回交协调员"}
      </button>
      {!saved && <button type="button" className="button-link" onClick={() => { focus.current = true; setEditing(false); }}>收起</button>}
    </div>
  </form>;
}
