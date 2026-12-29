import { t } from "../../i18n/remote";
import { useEffect, useId, useRef, useState } from "react";
import { errorText, pendingWrites, readLocal, request, writeLocal, type Write } from "../../api/client";
import type { Message, MessageInput, MessageResult } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { ComposerFileTray } from "../chat/ComposerFileTray";
import { ComposerPopover } from "../chat/ComposerPopover";
import { ComposerRichInput } from "../chat/ComposerRichInput";
import { detectComposerTrigger, replaceTextRange, type ComposerTrigger } from "../chat/composerTokens";
import { clearSentDraft, draftAttachmentIDs, draftChanged, draftContent, draftStorageKey, emptyDraft, type Draft } from "../chat/draft";
import type { RecipientNames } from "../chat/mentions";
import type { PreviewReference } from "../chat/MessageContent";
import type { useChatUploads } from "../chat/uploads";

export function RemoteComposer({ path, online, writes, names, uploads, sent, preview }: {
  path: string; online: boolean; writes: Write[]; names?: RecipientNames; uploads: ReturnType<typeof useChatUploads>;
  sent: (message: Message) => void; preview: (item: PreviewReference) => void;
}) {
  const key = draftStorageKey(path);
  const [draft, setDraft] = useState(() => readLocal(key, emptyDraft));
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const textarea = useRef<HTMLTextAreaElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const [trigger, setTrigger] = useState<ComposerTrigger>();
  const [selected, setSelected] = useState("");
  const popupId = useId();
  const files = uploads.uploads.filter(upload => upload.path === path);
  const content = draftContent(draft);
  const target = path + "/messages";
  const body: MessageInput = { content, attachment_ids: draftAttachmentIDs(draft) };
  if (names && draft.recipients.length) body.recipient_member_ids = draft.recipients;
  function matches(write: Write) {
    if (write.path !== target || write.method !== "POST") return false;
    const input = write.body as MessageInput | undefined;
    return input?.content === content && !input.reply_to_message_id && !input.subarea_id && !input.task_id &&
      JSON.stringify(input.attachment_ids ?? []) === JSON.stringify(body.attachment_ids ?? []) &&
      JSON.stringify(input.recipient_member_ids ?? []) === JSON.stringify(body.recipient_member_ids ?? []);
  }
  const disabled = !online || busy || !!files.length || !content || writes.some(matches);
  const choices = trigger && names ? [...names].filter(([id, member]) => member.active &&
    !draft.recipients.includes(id) && member.recipient.toLocaleLowerCase().includes(trigger.query.toLocaleLowerCase())) : [];
  const current = Math.max(0, choices.findIndex(([id]) => id === selected));

  useEffect(() => {
    const sync = () => setDraft(readLocal(key, emptyDraft));
    window.addEventListener(draftChanged, sync);
    return () => window.removeEventListener(draftChanged, sync);
  }, [key]);

  function save(next: Draft) {
    setDraft(next);
    writeLocal(key, next);
    setFailure("");
  }

  function complete(id: string) {
    if (!trigger) return;
    const { value, caret } = replaceTextRange(draft.content, trigger.start, trigger.end, "");
    save({ ...draft, content: value, recipients: [...draft.recipients, id] });
    setTrigger(undefined);
    requestAnimationFrame(() => {
      textarea.current?.focus();
      textarea.current?.setSelectionRange(caret, caret);
    });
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

  return <form className="message-composer" aria-label={t("发送消息")} data-has-files={!!(draft.attachments?.length || files.length) || undefined}
    onBlur={event => { if (!event.currentTarget.contains(event.relatedTarget)) setTrigger(undefined); }}
    onSubmit={event => { event.preventDefault(); void send(); }}>
    <ComposerPopover open={!!trigger} id={popupId} ariaLabel={t("选择收件人")} selectedId={choices[current]?.[0]}
      groups={[{ id: "members", label: t("频道成员"), items: choices.map(([id, member]) => ({
        id, title: member.recipient, icon: <Icon name="at" size={16} />, onSelect: () => complete(id),
      })) }]} onHighlight={setSelected} onClose={() => setTrigger(undefined)} emptyText={t("没有匹配的成员")} />
    <ComposerFileTray draft={draft} fileReferences={[]} uploads={files} retryAnswer={false} onPreview={preview}
      onRemoveAttachment={index => save({ ...draft, attachments: draft.attachments?.filter((_, i) => i !== index) })}
      onRetryUpload={upload => { if (online) void uploads.retry(upload); }} onRemoveUpload={uploads.remove} onRemoveReference={() => {}} />
    <div className="composer-shell">
      {!!draft.recipients.length && <div className="composer-recipients">{draft.recipients.map(id =>
        <Button variant="link" key={id} aria-label={t("移除收件人 {0}", names?.get(id)?.recipient ?? id)}
          onClick={() => save({ ...draft, recipients: draft.recipients.filter(item => item !== id) })}>
          @{names?.get(id)?.recipient ?? id}<Icon name="close" size={12} />
        </Button>)}</div>}
      <div className="composer-line">
        <ComposerRichInput textareaRef={textarea} tokens={[]} value={draft.content} ariaLabel={t("消息内容")}
          placeholder={names ? t("写消息，输入 @ 指定成员") : t("写消息")} activeTrigger={trigger} ariaControls={trigger ? popupId : undefined}
          onChange={event => {
            const { value, selectionStart } = event.currentTarget;
            save({ ...draft, content: value });
            const token = names && !composing.current && detectComposerTrigger(value, selectionStart);
            setTrigger(token && token.kind === "at" ? token : undefined);
            setSelected("");
          }}
          onCompositionStart={() => { composing.current = true; setTrigger(undefined); }}
          onCompositionEnd={() => { composing.current = false; }}
          onKeyDown={event => {
            if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
            if (trigger && event.key === "Escape") { event.preventDefault(); setTrigger(undefined); return; }
            if (trigger && choices.length && ["ArrowDown", "ArrowUp"].includes(event.key)) {
              event.preventDefault();
              setSelected(choices[(current + (event.key === "ArrowDown" ? 1 : -1) + choices.length) % choices.length][0]);
            }
            if (event.key !== "Enter" || event.shiftKey) return;
            event.preventDefault();
            if (trigger && choices.length) complete(choices[current][0]);
            else void send();
          }} />
        <div className="composer-toolbar">
          <Button variant="icon" className="composer-add-button" aria-label={t("添加附件")} data-tip={t("附件")}
            disabled={!online || busy} onClick={() => picker.current?.click()}><Icon name="plus" size={18} /></Button>
          <input ref={picker} hidden multiple type="file" aria-label={t("选择附件")} onChange={event => {
            const files = event.currentTarget.files;
            if (files && online) uploads.add(path, files);
            event.currentTarget.value = "";
          }} />
          <Button type="submit" variant="icon" className="composer-send" aria-label={t("发送")} data-tip={t("发送")} disabled={disabled}>
            <Icon name="up" size={18} />
          </Button>
        </div>
      </div>
    </div>
    {failure && <p role="alert">{failure}</p>}
  </form>;
}
