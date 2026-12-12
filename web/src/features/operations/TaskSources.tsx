import { useState } from "react";
import type { Message, Scope } from "../../api/types";
import { channelPath, Data, Select, usePage, type PanelContext } from "./shared";

type Field = "title" | "acceptance";
export type TaskSources = Partial<Record<Field, Pick<Message, "id" | "sequence">>>;

export function TaskSourceLink({ context, source, label }: {
  context: PanelContext;
  source?: TaskSources[Field];
  label: string;
}) {
  const scope = context.scope;
  if (!source || !scope?.channel_id) return null;
  const origin = { project_id: scope.project_id, channel_id: scope.channel_id, message_id: source.id };
  return <small>{label}取自原话 #{source.sequence}
    {context.onMessageJump && <button type="button" className="ops-return" onClick={() => context.onMessageJump?.(origin)}>回看原话</button>}
  </small>;
}

export function TaskSourcePicker({ context, onPick }: {
  context: PanelContext;
  onPick: (field: Field, message: Message) => void;
}) {
  const scope = context.scope as Scope;
  const [open, setOpen] = useState(false);
  const [selected, setSelected] = useState("");
  const page = usePage<Message>({ ...context, revision: context.messageRevision ?? context.revision },
    open ? channelPath(scope) + "/history?limit=20" : "");
  const messages = page.data?.items.filter(message => message.sender_id === "user" && message.source_kind === "local_user_chat" &&
    message.channel_id === scope.channel_id && message.project_id === scope.project_id && message.content.trim()) ?? [];
  const source = messages.find(message => message.id === selected);
  return <details className="task-source" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary><span>从频道原话填写</span></summary>
    {open && <Data {...page}>
      {messages.length ? <div className="ws-stack">
        <Select label="本频道中你发过的消息" name="source" selected={source?.id ?? ""} onChange={setSelected}
          options={messages.map(message => [message.id, `#${message.sequence} · ${message.content.trim().replace(/\s+/g, " ").slice(0, 100)}`])}
          placeholder="选择一条消息" />
        {source && <p className="ops-prose">{source.content}</p>}
        <div className="button-row">
          <button type="button" disabled={!source} onClick={() => source && onPick("title", source)}>填入任务目标</button>
          <button type="button" disabled={!source} onClick={() => source && onPick("acceptance", source)}>填入验收条件</button>
        </div>
      </div> : <p className="muted">本页没有你发过的文字消息。</p>}
      {page.controls}
    </Data>}
  </details>;
}
