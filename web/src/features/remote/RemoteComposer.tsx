import { t } from "../../i18n/remote";
import { useEffect, useId, useRef, useState } from "react";
import { errorText, pendingWrites, readLocal, request, writeLocal, type Write } from "../../api/client";
import type { Message, MessageInput, MessageResult } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { ComposerFileTray } from "../chat/ComposerFileTray";
import { ComposerFailure } from "../chat/ComposerFailure";
import { ComposerPopover } from "../chat/ComposerPopover";
import { ComposerRichInput } from "../chat/ComposerRichInput";
import { detectComposerTrigger, findAtomicTokenAtCaret, insertComposerTokens, reconcileTokens, removeTokenRange, type ComposerTrigger } from "../chat/composerTokens";
import { clearSentDraft, draftAttachmentIDs, draftChanged, draftContent, draftStorageKey, emptyDraft, type Draft } from "../chat/draft";
import type { RecipientNames } from "../chat/mentions";
import type { PreviewReference } from "../chat/MessageContent";
import { TeamQuoteAuthor } from "./TeamBotLinks";
import type { useChatUploads } from "../chat/uploads";

function currentDraft(key: string, host?: string) {
  const draft = readLocal(key, emptyDraft);
  return draft.team_host_id && draft.team_host_id !== host ? emptyDraft : draft;
}

export function quoteTeamMessage(path: string, host: string, message: Message) {
  const key = draftStorageKey(path, host);
  const { id, content, sender_id, source_kind } = message;
  writeLocal(key, { ...currentDraft(key, host), team_host_id: host, quote: { id, content, sender_id, source_kind } });
  window.dispatchEvent(new Event(draftChanged));
}

function TeamRecipients({ names, recipients, save, close }: {
  names: RecipientNames; recipients: string[]; save: (ids: string[]) => void; close: () => void;
}) {
  const dialog = useDialogExit(close);
  const [selected, select] = useState(recipients);
  const members = [...names].filter(([, entry]) => entry.active);
  const ids = members.map(([id]) => id);
  const stale = selected.some(id => !ids.includes(id));
  const all = ids.length > 0 && !stale && ids.every(id => selected.includes(id));
  return <Dialog {...dialog} title={t("选择收件人")} bodyClassName="ws-stack"
    footer={<Button disabled={stale} onClick={() => { save(selected); dialog.onDismiss(); }}>{t("完成选择")}</Button>}>
    {stale && <p role="alert">{t("收件人已离开群聊，请重新选择。")}
      <Button variant="link" onClick={() => select([])}>{t("重新选择")}</Button>
    </p>}
    <Button variant="link" aria-pressed={all} onClick={() => select(all ? [] : ids)}>{all ? t("取消全选") : t("选择全员")}</Button>
    <div className="client-group-choices">
      {members.map(([id, entry]) => {
        const chosen = selected.includes(id);
        return <Button variant="link" className="client-row" key={id} aria-pressed={chosen}
          onClick={() => select(chosen ? selected.filter(member => member !== id) : [...selected, id])}>
          <Icon name="at" size={16} /><span>{entry.recipient}</span>{chosen && <Icon name="check" size={16} />}
        </Button>;
      })}
    </div>
  </Dialog>;
}

export function RemoteComposer({ path, online, writes, names, uploads, sent, preview, teamHostID }: {
  teamHostID?: string;
  path: string; online: boolean; writes: Write[]; names?: RecipientNames; uploads: ReturnType<typeof useChatUploads>;
  sent: (message: Message) => void; preview: (item: PreviewReference) => void;
}) {
  const key = draftStorageKey(path, teamHostID);
  const [draft, setDraft] = useState(() => currentDraft(key, teamHostID));
  const [choosing, choose] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const textarea = useRef<HTMLTextAreaElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const [trigger, setTrigger] = useState<ComposerTrigger>();
  const [selected, setSelected] = useState("");
  const popupId = useId();
  const files = uploads.uploads.filter(upload => upload.path === path && upload.teamHostID === teamHostID);
  const content = draftContent(draft);
  const tokens = draft.tokens ?? [];
  const visibleRecipients = draft.recipients.filter(id => !names?.get(id)?.active ||
    !tokens.some(token => token.kind === "member" && token.entityId === id));
  const target = path + "/messages";
  const body: MessageInput = { content, attachment_ids: draftAttachmentIDs(draft) };
  if (teamHostID) {
    body.team_host_id = teamHostID;
    body.reply_to_message_id = draft.quote?.id;
  }
  if (names && draft.recipients.length) body.recipient_member_ids = draft.recipients;
  function matches(write: Write) {
    if (write.path !== target || write.method !== "POST") return false;
    if (teamHostID) return true;
    const input = write.body as MessageInput | undefined;
    return input?.content === content && !input.reply_to_message_id && !input.subarea_id && !input.task_id &&
      JSON.stringify(input.attachment_ids ?? []) === JSON.stringify(body.attachment_ids ?? []) &&
      JSON.stringify(input.recipient_member_ids ?? []) === JSON.stringify(body.recipient_member_ids ?? []);
  }
  const stale = teamHostID && draft.recipients.some(id => !names?.get(id)?.active);
  const disabled = !online || !!stale || busy || !!files.length || !content || writes.some(matches);
  const choices = trigger && names ? [...names].filter(([id, member]) => member.active &&
    !draft.recipients.includes(id) && member.recipient.toLocaleLowerCase().includes(trigger.query.toLocaleLowerCase())) : [];
  const current = Math.max(0, choices.findIndex(([id]) => id === selected));

  useEffect(() => {
    const sync = () => setDraft(currentDraft(key, teamHostID));
    window.addEventListener(draftChanged, sync);
    return () => window.removeEventListener(draftChanged, sync);
  }, [key, teamHostID]);

  function save(next: Draft) {
    const saved = teamHostID ? { ...next, team_host_id: teamHostID } : next;
    setDraft(saved);
    writeLocal(key, saved);
    setFailure("");
  }

  function changeRecipients(recipients: string[], range?: ComposerTrigger) {
    const input = textarea.current;
    if (!input || !names) return;
    let { content } = draft;
    let remaining = tokens;
    let caret = input.selectionStart;
    for (const token of [...tokens].reverse()) {
      if (token.kind !== "member" || recipients.includes(token.entityId)) continue;
      const removed = removeTokenRange(content, remaining, token);
      if (token.start < caret) caret = Math.max(token.start, caret - (content.length - removed.value.length));
      remaining = removed.tokens;
      content = removed.value;
    }
    const items = recipients.filter(id => !draft.recipients.includes(id))
      .map(id => ({ kind: "member" as const, entityId: id, text: "@" + names.get(id)!.name }));
    const edit = insertComposerTokens(content, remaining, range ?? caret, items);
    input.value = edit.value;
    input.setSelectionRange(edit.caret, edit.caret);
    save({ ...draft, content: edit.value, tokens: edit.tokens, recipients });
    setTrigger(undefined);
    input.focus();
  }

  async function send() {
    if (disabled || composing.current || document.hidden) return;
    if (pendingWrites().some(matches)) return;
    setTrigger(undefined);
    setBusy(true);
    setFailure("");
    try {
      const { message } = await request<MessageResult>(target, { method: "POST", body });
      clearSentDraft(target, body);
      sent(message);
    } catch (error) {
      if (!pendingWrites().some(matches)) setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  const composer = <form className="message-composer" aria-label={t("发送消息")} data-has-files={!!(draft.attachments?.length || files.length) || undefined}
    onBlur={event => { if (!event.currentTarget.contains(event.relatedTarget)) setTrigger(undefined); }}
    onSubmit={event => { event.preventDefault(); void send(); }}>
    <ComposerPopover open={!!trigger} id={popupId} ariaLabel={t("选择收件人")} selectedId={choices[current]?.[0]}
      groups={[{ id: "members", label: t("频道成员"), items: choices.map(([id, member]) => ({
        id, title: member.recipient, icon: <Icon name="at" size={16} />, onSelect: () => changeRecipients([...draft.recipients, id], trigger),
      })) }]} onHighlight={setSelected} emptyText={t("没有匹配的成员")} />
    <ComposerFileTray draft={draft} fileReferences={[]} uploads={files} retryAnswer={false} onPreview={preview}
      onRemoveAttachment={index => save({ ...draft, attachments: draft.attachments?.filter((_, i) => i !== index) })}
      onRetryUpload={upload => { if (online) void uploads.retry(upload); }} onRemoveUpload={uploads.remove} onRemoveReference={() => {}} />
    {stale && <p role="alert">{t("收件人已离开群聊，请重新选择。")}</p>}
    {teamHostID && choosing && names && <TeamRecipients names={names} recipients={draft.recipients}
      close={() => { choose(false); textarea.current?.focus(); }} save={changeRecipients} />}
    <div className="composer-shell">
      {teamHostID && draft.quote && <div className="client-group-quote">
        <span><TeamQuoteAuthor sender={draft.quote.sender_id} names={names} /> · {draft.quote.content}</span>
        <Button variant="icon" aria-label={t("取消回复")} data-tip={t("取消")} onClick={() => save({ ...draft, quote: undefined })}>
          <Icon name="close" size={14} />
        </Button>
      </div>}
      {!!visibleRecipients.length && <div className="composer-recipients">{visibleRecipients.map(id =>
        <Button variant="link" key={id} aria-label={t("移除收件人 {0}", names?.get(id)?.recipient ?? id)}
          onClick={() => changeRecipients(draft.recipients.filter(item => item !== id))}>
          @{names?.get(id)?.recipient ?? id}<Icon name="close" size={12} />
        </Button>)}</div>}
      <div className="composer-line">
        <ComposerRichInput textareaRef={textarea} tokens={tokens} value={draft.content} ariaLabel={t("消息内容")}
          placeholder={names ? t("写消息，输入 @ 指定成员") : t("写消息")} activeTrigger={trigger} ariaControls={trigger ? popupId : undefined}
          onChange={event => {
            const { value, selectionStart } = event.currentTarget;
            const next = reconcileTokens(draft.content, value, tokens);
            save({ ...draft, content: value, tokens: next.length ? next : undefined });
            const token = names && !composing.current && detectComposerTrigger(value, selectionStart);
            setTrigger(token && token.kind === "at" ? token : undefined);
            setSelected("");
          }}
          onCompositionStart={() => { composing.current = true; setTrigger(undefined); }}
          onCompositionEnd={() => { composing.current = false; }}
          onKeyDown={event => {
            if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
            const input = event.currentTarget;
            if (event.key === "Backspace" && !event.metaKey && !event.ctrlKey && !event.altKey && input.selectionStart === input.selectionEnd) {
              const token = findAtomicTokenAtCaret(input.value, tokens, input.selectionStart);
              if (token?.kind === "member") {
                event.preventDefault();
                changeRecipients(draft.recipients.filter(id => id !== token.entityId));
                return;
              }
            }
            if (trigger && event.key === "Escape") { event.preventDefault(); setTrigger(undefined); return; }
            if (trigger && choices.length && ["ArrowDown", "ArrowUp"].includes(event.key)) {
              event.preventDefault();
              setSelected(choices[(current + (event.key === "ArrowDown" ? 1 : -1) + choices.length) % choices.length][0]);
            }
            if (event.key !== "Enter" || event.shiftKey) return;
            event.preventDefault();
            if (!trigger) void send();
            else if (choices.length) changeRecipients([...draft.recipients, choices[current][0]], trigger);
          }} />
        <div className="composer-toolbar">
          <Button variant="icon" className="composer-add-button" aria-label={t("添加附件")} data-tip={t("附件")}
            disabled={!online || busy} onClick={() => picker.current?.click()}><Icon name="plus" size={18} /></Button>
          {teamHostID && <Button variant="icon" aria-label={t("选择收件人")} data-tip={t("点名")}
            disabled={!online || busy} onClick={() => choose(true)}><Icon name="at" size={18} /></Button>}
          <input ref={picker} hidden multiple type="file" aria-label={t("选择附件")} onChange={event => {
            const files = event.currentTarget.files;
            if (files && online) uploads.add(path, files, undefined, teamHostID);
            event.currentTarget.value = "";
          }} />
          <Button type="submit" variant="icon" className="composer-send" aria-label={t("发送")} data-tip={t("发送")} disabled={disabled}>
            <Icon name="up" size={18} />
          </Button>
        </div>
      </div>
    </div>
  </form>;
  return <>
    {failure && <ComposerFailure message={failure} onDismiss={() => setFailure("")} />}
    {composer}
  </>;
}
