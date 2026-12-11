import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { FormEvent, KeyboardEvent } from "react";
import { ApiError, errorText, pendingWrites, readLocal, request, writeLocal } from "../../api/client";
import type { LiveRunActivity } from "../../api/liveActivity";
import type { Decision, Member, Message, MessageInput, MessageResult, RerouteMessageInput } from "../../api/types";
import { MemberAvatar } from "../members/MemberAvatar";
import { history, useFeed } from "./history";
import { LiveActivity } from "./LiveActivity";
import { ArtifactPreview, MessageContent, plainMessageExcerpt } from "./MessageContent";
import type { PreviewReference } from "./MessageContent";
import { appendDraftAttachment, clearSentDraft, draftChanged, draftContent, draftStorageKey, emptyDraft } from "./draft";
import type { Draft, Quote, TaskReference } from "./draft";
import type { ChatUpload } from "./uploads";
import "./chat.css";

type Position = { message: string; offset: number } | "latest";
const shortcutKey = "aw:v1:composer-shortcut";
type SendShortcut = "enter" | "modifier";

const sourceLabels: Record<Message["source_kind"], string> = {
  local_user_chat: "你", local_user_policy: "用户策略", member: "成员", platform: "平台", unknown: "来源未知",
};

type Props = {
  path: string;
  members: Member[];
  messageRevision: number;
  visible: boolean;
  readOnly?: boolean;
  jump?: { id: string; ticket: number };
  mention?: { id: string; ticket: number };
  decisionsByMessage?: ReadonlyMap<string, Decision>;
  activity?: ReadonlyMap<string, LiveRunActivity>;
  activityFresh?: boolean;
  attachment?: { ticket: number; markdown: string };
  onAttached?: (ticket: number) => void;
  uploads: readonly ChatUpload[];
  onUpload: (files: FileList) => void;
  onRetryUpload: (entry: ChatUpload) => void;
  onRemoveUpload: (key: string) => void;
  onDecision: (decision: Decision) => void;
  taskReference?: { ticket: number; task: TaskReference };
  onTaskReferenced?: (ticket: number) => void;
  onOpenTask: (id: string) => void;
  onSent: (result: MessageResult) => void;
};

export function Chat({ path, members, messageRevision, visible, readOnly = false, jump, mention, decisionsByMessage, activity, activityFresh = false, attachment, onAttached, uploads, onUpload, onRetryUpload, onRemoveUpload, onDecision, taskReference, onTaskReferenced, onOpenTask, onSent }: Props) {
  const draftKey = draftStorageKey(path);
  const positionKey = `aw:v1:position:${path}`;
  const messagesPath = `${path}/messages`;
  const [draft, setDraft] = useState(() => readLocal(draftKey, emptyDraft));
  const [failure, setFailure] = useState("");
  const [shortcut, setShortcut] = useState(() => readLocal<SendShortcut>(shortcutKey, "enter"));
  const [preview, setPreview] = useState<PreviewReference>();
  const [writing, setWriting] = useState(false);
  const [picker, setPicker] = useState<{ start: number; end: number; filter: string } | null>(null);
  const [target, setTarget] = useState<Position | null>(() => readLocal(positionKey, "latest"));
  const [located, setLocated] = useState("");
  const feed = useFeed(path, messageRevision, activityFresh);
  const { add } = feed;
  const textarea = useRef<HTMLTextAreaElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const timeline = useRef<HTMLDivElement>(null);
  const handledJump = useRef(0);
  const handledMention = useRef(0);
  const handledAttachment = useRef(0);
  const handledTaskReference = useRef(0);
  const composing = useRef(false);
  const sending = useRef(false);
  const restored = useRef(false);
  const alive = useRef(true);
  const position = useRef<Position>(readLocal(positionKey, "latest"));
  const [pending, setPending] = useState(() => pendingWrites().find(write => write.path === messagesPath && write.method === "POST"));
  const uploadBlocked = uploads.length > 0 && !pending;
  const memberById = useMemo(() => new Map(members.map(member => [member.id, member])), [members]);
  const activeMembers = useMemo(() => members.filter(member => member.status === "active"), [members]);
  const choices = activeMembers.filter(member => (!member.task_id || member.task_id === draft.task?.id) &&
    (member.name ?? "").toLowerCase().includes(picker?.filter ?? ""));
  const label = (message: Quote) => message.source_kind === "member" ? memberById.get(message.sender_id)?.name ?? sourceLabels.member : sourceLabels[message.source_kind];

  const storeDraft = useCallback((next: Draft) => {
    writeLocal(draftKey, next);
    setDraft(next);
  }, [draftKey]);

  const loadTarget = useCallback(async (id: string, offset = 0) => {
    try {
      const result = await history(`${path}/history`, { message_id: id });
      if (!alive.current) return;
      if (!result.items?.some(message => message.id === id)) {
        setFailure("无法定位该消息。");
        return;
      }
      add(result.items);
      setLocated(id);
      setTarget({ message: id, offset });
    } catch (error) {
      if (alive.current) setFailure(errorText(error));
    }
  }, [path, add]);

  useEffect(() => {
    alive.current = true;
    const refresh = () => setDraft(readLocal(draftKey, emptyDraft));
    const refreshPending = () => setPending(pendingWrites().find(write => write.path === messagesPath && write.method === "POST"));
    window.addEventListener(draftChanged, refresh);
    window.addEventListener("aw:writes", refreshPending);
    window.addEventListener("storage", refreshPending);
    return () => {
      alive.current = false;
      window.removeEventListener(draftChanged, refresh);
      window.removeEventListener("aw:writes", refreshPending);
      window.removeEventListener("storage", refreshPending);
    };
  }, [draftKey, messagesPath]);
  useEffect(() => {
    if (!feed.ready || restored.current) return;
    restored.current = true;
    const saved = position.current;
    if (saved !== "latest" && !feed.items.some(message => message.id === saved.message)) void loadTarget(saved.message, saved.offset);
  }, [feed.ready, feed.items, loadTarget]);
  useEffect(() => {
    if (jump && jump.ticket !== handledJump.current && feed.ready) {
      handledJump.current = jump.ticket;
      if (feed.items.some(message => message.id === jump.id)) {
        setLocated(jump.id);
        setTarget({ message: jump.id, offset: 0 });
      } else void loadTarget(jump.id);
    }
  }, [jump, feed.items, feed.ready, loadTarget]);
  useEffect(() => {
    if (!readOnly && mention && mention.ticket !== handledMention.current) {
      handledMention.current = mention.ticket;
      if (!draft.recipients.includes(mention.id)) storeDraft({ ...draft, recipients: [...draft.recipients, mention.id] });
      textarea.current?.focus();
    }
  }, [mention, readOnly, draft, storeDraft]);

  useEffect(() => {
    if (readOnly || !attachment || attachment.ticket === handledAttachment.current) return;
    handledAttachment.current = attachment.ticket;
    appendDraftAttachment(path, attachment.markdown);
    onAttached?.(attachment.ticket);
    textarea.current?.focus();
  }, [attachment, onAttached, path, readOnly]);

  useEffect(() => {
    if (readOnly || !taskReference || taskReference.ticket === handledTaskReference.current) return;
    handledTaskReference.current = taskReference.ticket;
    storeDraft({ ...draft, task: taskReference.task });
    onTaskReferenced?.(taskReference.ticket);
    textarea.current?.focus();
  }, [draft, onTaskReferenced, readOnly, storeDraft, taskReference]);

  function rememberScroll() {
    const list = timeline.current;
    if (!list || !visible) return;
    if (list.scrollHeight - list.scrollTop - list.clientHeight <= 24) {
      position.current = "latest";
    } else {
      const top = list.getBoundingClientRect().top;
      const first = Array.from(list.querySelectorAll<HTMLElement>("[data-message]")).find(node => node.getBoundingClientRect().bottom > top);
      if (first?.dataset.message) position.current = { message: first.dataset.message, offset: first.getBoundingClientRect().top - top };
    }
    writeLocal(positionKey, position.current);
  }

  useLayoutEffect(() => {
    const list = timeline.current;
    if (!list || !visible || !feed.ready) return;
    const anchor = target ?? position.current;
    if (anchor === "latest") {
      list.scrollTop = list.scrollHeight;
    } else {
      const node = Array.from(list.querySelectorAll<HTMLElement>("[data-message]")).find(item => item.dataset.message === anchor.message);
      if (!node) return;
      list.scrollTop += node.getBoundingClientRect().top - list.getBoundingClientRect().top - anchor.offset;
    }
    if (target) {
      position.current = target;
      writeLocal(positionKey, target);
      setTarget(null);
    }
  }, [target, visible, feed.items, feed.ready, positionKey]);

  useLayoutEffect(() => {
    const list = timeline.current;
    if (!visible || !list || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => {
      if (position.current === "latest") list.scrollTop = list.scrollHeight;
    });
    observer.observe(list);
    return () => observer.disconnect();
  }, [visible]);

  function choose(member: Member) {
    const recipients = Array.from(new Set([...draft.recipients, member.id]));
    const content = picker ? draft.content.slice(0, picker.start) + draft.content.slice(picker.end) : draft.content;
    storeDraft({ ...draft, recipients, content });
    setPicker(null);
    textarea.current?.focus();
  }

  function removeRecipient(id: string) {
    const recipients = draft.recipients.filter(item => item !== id);
    storeDraft({ ...draft, recipients });
  }

  function handleKey(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    if (event.key === "Escape" && picker) { setPicker(null); return; }
    if (event.key !== "Enter" || event.shiftKey || event.altKey) return;
    const modifier = event.metaKey || event.ctrlKey;
    if (picker && choices.length && !modifier) {
      event.preventDefault();
      choose(choices[0]);
      return;
    }
    if ((shortcut === "enter" && !modifier) || (shortcut === "modifier" && modifier)) {
      event.preventDefault();
      if (!event.repeat) event.currentTarget.form?.requestSubmit();
    }
  }

  async function send(steer_turn_id?: string) {
    if (readOnly || sending.current || composing.current || uploadBlocked || (steer_turn_id && pending)) return;
    const body: MessageInput = pending ? pending.body as MessageInput : {
      content: draftContent(draft),
      reply_to_message_id: draft.quote?.id,
      recipient_member_ids: draft.recipients.length ? draft.recipients : undefined,
      task_id: draft.task?.id,
      steer_turn_id,
    };
    if (!body.content) return;
    sending.current = true;
    setWriting(true);
    setFailure("");
    try {
      const result = await request<MessageResult>(messagesPath, { method: "POST", body, key: pending?.key });
      if (clearSentDraft(messagesPath, body) && alive.current) setDraft(emptyDraft);
      if (alive.current) {
        add([result.message]);
        setTarget("latest");
      }
      onSent(result);
    } catch (error) {
      if (error instanceof ApiError && error.status === 0) setFailure("发送结果未知。可重试原消息。");
      else setFailure(errorText(error));
    } finally {
      sending.current = false;
      if (alive.current) setWriting(false);
    }
  }

  function requestJump(id: string) {
    if (feed.items.some(message => message.id === id)) {
      setLocated(id);
      setTarget({ message: id, offset: 0 });
    } else void loadTarget(id);
  }

  const steerMember = draft.recipients[0] ?? (draft.quote?.source_kind === "member" ? draft.quote.sender_id : undefined);
  const canSteer = !readOnly && !pending && !draft.task && draft.recipients.length <= 1;
  const canSend = !writing && !uploadBlocked && Boolean(pending || draftContent(draft));

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void send();
  }

  return <div className="discussion-feed">
    <div className="message-history" ref={timeline} onScroll={rememberScroll} role="region" aria-label="消息时间线" tabIndex={0}>
      {feed.cursor && <button className="older-messages" disabled={feed.paging} onClick={() => { rememberScroll(); void feed.loadOlder(); }}>加载更早的消息</button>}
      {feed.failure && <p role="alert">{feed.failure}</p>}
      {feed.ready && feed.items.length === 0 && <p className="muted">暂无消息</p>}
      {feed.items.map(message => {
        const sender = message.source_kind === "member" ? memberById.get(message.sender_id) : undefined;
        const decision = decisionsByMessage?.get(message.id);
        const authorization = decision?.kind === "authorization" && decision.question.action === "authorize_work";
        return <article key={message.id} className="message" data-message={message.id} data-located={located === message.id}>
          {sender && !readOnly ? <MemberAvatar member={sender} onRecipient={() => choose(sender)} /> :
            <span className="member-avatar" aria-hidden="true">{label(message).slice(0, 1)}</span>}
          <div className="message-body">
            <header><strong>{label(message)}</strong><time dateTime={message.created_at}>{new Date(message.created_at).toLocaleString("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" })}</time></header>
            {message.reply_to_message_id && <button className="message-quote" onClick={() => requestJump(message.reply_to_message_id!)}>{message.quote_excerpt ? plainMessageExcerpt(message.quote_excerpt) : "查看原消息"}</button>}
            <MessageContent content={message.content} path={path} onPreview={setPreview} />
            {message.task_id && <button type="button" className="message-quote" onClick={() => onOpenTask(message.task_id!)}>查看关联任务</button>}
            <MessageRouting message={message} members={activeMembers} memberNames={memberById} path={messagesPath} readOnly={readOnly}
              onRerouted={result => { add([result.message]); onSent(result); }} />
            {!readOnly && <div className="message-actions">
              <button onClick={() => { storeDraft({ ...draft, quote: message }); textarea.current?.focus(); }}>回复</button>
              {decision && <button onClick={() => onDecision(decision)}>
                {authorization ? "查看授权预览" : "查看待决事项"}
              </button>}
            </div>}
          </div>
        </article>;
      })}
    </div>
    <div className="discussion-composer">
      {activity && <LiveActivity activity={activity} fresh={activityFresh} path={path} names={memberById} onPreview={setPreview}
        onSteer={canSteer ? run => void send(run.turn_id) : undefined} steerMember={steerMember} steerEnabled={canSend} />}
      {readOnly ? <p className="muted channel-read-only" role="status">已归档，历史只读。恢复后可继续协作。</p> : <form className="message-composer" onSubmit={submit} onDragOver={event => {
        if (!event.dataTransfer.types.includes("Files")) return;
        event.preventDefault();
        event.dataTransfer.dropEffect = "copy";
      }} onDrop={event => {
        if (!event.dataTransfer.files.length) return;
        event.preventDefault();
        onUpload(event.dataTransfer.files);
      }}>
        {draft.quote && <div className="composer-quote"><button type="button" className="message-quote" onClick={() => requestJump(draft.quote!.id)}>{label(draft.quote)} · {plainMessageExcerpt(draft.quote.content).slice(0, 160)}</button><button type="button" onClick={() => storeDraft({ ...draft, quote: undefined })}>取消引用</button></div>}
        {draft.task && <div className="composer-quote">
          <button type="button" className="message-quote" onClick={() => onOpenTask(draft.task!.id)}>任务 · {draft.task.title}</button>
          <button type="button" onClick={() => storeDraft({ ...draft, task: undefined })}>取消任务引用</button>
        </div>}
        {!!draft.recipients.length && <div className="button-row" aria-label="指定成员">{draft.recipients.map(id => <button type="button" key={id} aria-label={`移除收件人 ${memberById.get(id)?.name ?? "成员"}`} onClick={() => removeRecipient(id)}>@{memberById.get(id)?.name ?? "成员"} ×</button>)}</div>}
        {picker && <div className="recipient-picker" aria-label="选择要提及的成员">
          {choices.map(member => <button key={member.id} type="button" onClick={() => choose(member)}>{member.name ?? "成员"}{member.role ? ` · ${member.role}` : ""}</button>)}
          {choices.length === 0 && <span className="muted">没有匹配的成员</span>}
          <button type="button" onClick={() => setPicker(null)}>关闭成员选择</button>
        </div>}
        {!!draft.attachments?.length && <ul className="chat-attachments" aria-label="随消息发送的附件">
          {draft.attachments.map(markdown => <li key={markdown}>
            <MessageContent content={markdown} path={path} onPreview={setPreview} />
            <button type="button" onClick={() => storeDraft({ ...draft, attachments: draft.attachments?.filter(item => item !== markdown) })}>移除附件</button>
          </li>)}
        </ul>}
        {!!uploads.length && <ul className="chat-attachments" aria-label="附件上传">
          {uploads.map(entry => <li key={entry.key}>
            <span>{entry.file.name}</span>
            {entry.error ? <>
              <span role="alert">{entry.error}</span>
              <button type="button" onClick={() => onRetryUpload(entry)}>重试上传</button>
              <button type="button" onClick={() => onRemoveUpload(entry.key)}>移除</button>
            </> : <span role="status">上传中…</span>}
          </li>)}
        </ul>}
        {pending && !writing && <div className="pending-message"><strong>待确认的原消息</strong><MessageContent content={(pending.body as MessageInput).content} path={path} onPreview={setPreview} /></div>}
        <textarea ref={textarea} aria-label="消息" value={draft.content} rows={3} onKeyDown={handleKey}
          onPaste={event => {
            if (!event.clipboardData.files.length) return;
            if (!event.clipboardData.getData("text/plain") && !event.clipboardData.getData("text/html")) event.preventDefault();
            onUpload(event.clipboardData.files);
          }}
          onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }} onChange={event => {
          const content = event.target.value;
          const end = event.target.selectionStart;
          const match = composing.current ? null : /(?:^|[\s\p{P}])@([^\s@\p{P}]*)$/u.exec(content.slice(0, end));
          setPicker(match ? { start: end - match[1].length - 1, end, filter: match[1].toLowerCase() } : null);
          storeDraft({ ...draft, content });
        }} />
        <div className="composer-actions">
          <button type="button" aria-label="提及成员" onClick={() => setPicker({ start: draft.content.length, end: draft.content.length, filter: "" })}>@</button>
          <button type="button" onClick={() => fileInput.current?.click()}>添加附件</button>
          <input ref={fileInput} type="file" multiple hidden aria-label="选择附件文件" onChange={event => {
            const input = event.currentTarget;
            if (input.files?.length) onUpload(input.files);
            input.value = "";
          }} />
          <select aria-label="发送快捷键" value={shortcut} onChange={event => {
            const next = event.currentTarget.value as SendShortcut;
            writeLocal(shortcutKey, next);
            setShortcut(next);
          }}>
            <option value="enter">Enter 发送</option>
            <option value="modifier">⌘ / Ctrl + Enter 发送</option>
          </select>
          <button className="primary" disabled={!canSend}>{pending && !writing ? "重试原消息" : writing ? "发送中…" : "发送"}</button>
        </div>
        {failure && <p role="alert">{failure}</p>}
      </form>}
    </div>
    {preview && <ArtifactPreview reference={preview} onClose={() => setPreview(undefined)} />}
  </div>;
}

const steerLabels = {
  pending: "正在补充到当前轮",
  sending: "正在补充到当前轮",
  accepted: "已补充到当前轮",
  rejected: "已排到下一轮",
  unknown: "等待确认",
};

function MessageRouting({ message, members, memberNames, path, readOnly, onRerouted }: {
  message: Message;
  members: Member[];
  memberNames: ReadonlyMap<string, Member>;
  path: string;
  readOnly: boolean;
  onRerouted: (result: MessageResult) => void;
}) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const route = message.route;
  if (!route) return null;

  let label: string | undefined;
  if (route.steer_state) label = steerLabels[route.steer_state];
  const names = route?.recipient_member_ids?.map(id => memberNames.get(id)?.name || "成员").join("、");
  if (!label) {
    if (route.status === "pending") label = "安排中";
    else if (route.status === "unavailable") label = "安排未完成";
    else if (route.status === "clarification") label = "等待用户决定";
    else if (route.queue_state === "processing") label = "正在处理";
    else if (route.queue_state === "awaiting_reconciliation") label = "等待对账";
    else if (route.queue_state === "queued") label = names ? `已交给 ${names}，排队中` : "排队中";
    else if (names) label = `已交给 ${names}`;
  }
  if (!label && !route?.detail) return null;

  async function reroute(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const endpoint = `${path}/${encodeURIComponent(message.id)}/reroute`;
    const previous = pendingWrites().find(item => item.path === endpoint && item.method === "POST");
    const id = String(new FormData(event.currentTarget).get("recipient") ?? "");
    const body: RerouteMessageInput = previous ? previous.body as RerouteMessageInput : (id ? { recipient_member_ids: [id] } : {});
    setBusy(true);
    setFailure("");
    try {
      const result = await request<MessageResult>(endpoint, { method: "POST", body, key: previous?.key });
      onRerouted(result);
      setOpen(false);
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return <>
    <p className="muted" aria-label="消息路由状态">{[label, route?.detail].filter(Boolean).join(" · ")}</p>
    {!readOnly && route?.status === "unavailable" && !(route.steer_state && ["pending", "sending", "unknown"].includes(route.steer_state)) &&
      (open ? <form className="ws-form" onSubmit={reroute}>
        <label>重新安排给<select name="recipient" defaultValue="">
          <option value="">按原消息安排</option>
          {members.filter(member => !member.task_id || member.task_id === message.task_id).map(member =>
            <option key={member.id} value={member.id}>{member.name || "成员"}</option>)}
        </select></label>
        <div className="button-row">
          <button disabled={busy}>确认安排</button>
          <button type="button" disabled={busy} onClick={() => { setOpen(false); setFailure(""); }}>取消</button>
        </div>
        {failure && <p role="alert">{failure}</p>}
      </form> : <div className="message-actions"><button type="button" onClick={() => setOpen(true)}>重新安排</button></div>)}
  </>;
}
