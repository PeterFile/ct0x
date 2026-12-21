import { useMemo } from "react";
import { Icon } from "../../Icon";
import { attachmentText, draftAttachmentIDs, type Draft } from "./draft";
import { MessageContent, plainMessageExcerpt, type PreviewReference } from "./MessageContent";
import type { ChatUpload } from "./uploads";

export function DraftFiles({ path, draft, uploads, retryAnswer, onRemove, onPreview, onRetryUpload, onRemoveUpload }: {
  path: string;
  draft: Draft;
  uploads: readonly ChatUpload[];
  retryAnswer: boolean;
  onRemove: (index: number) => void;
  onPreview: (reference: PreviewReference) => void;
  onRetryUpload: (entry: ChatUpload) => void;
  onRemoveUpload: (key: string) => void;
}) {
  const names = useMemo(() => draft.attachments?.map(file => plainMessageExcerpt(attachmentText(file))), [draft.attachments]);
  if (!draft.attachments?.length && !uploads.length) return null;
  return <div className="draft-files">
    {!!draft.attachments?.length && <ul className="chat-attachments" aria-label="随消息发送的附件">
      {draft.attachments.map((file, index) => {
        const content = attachmentText(file);
        const name = names?.[index] || "未命名文件";
        return <li key={content}>
          <MessageContent content={content} path={path} onPreview={onPreview} />
          <button type="button" className="icon-button remove-attachment" aria-label={`移除附件 ${name}`}
            data-tip={`移除附件 ${name}`} onClick={() => onRemove(index)}>
            <Icon name="close" size={14} />
          </button>
        </li>;
      })}
    </ul>}
    {!!uploads.length && <ul className="chat-attachments" aria-label="附件上传">
      {uploads.map(entry => <li key={entry.key} className="upload-progress">
        <span><Icon name="file" size={16} />{entry.file.name}</span>
        {entry.error ? <>
          <span role="alert">{entry.error} 暂不能发新消息。</span>
          <button type="button" className="button-link" aria-description={entry.file.name} onClick={() => onRetryUpload(entry)}>重试上传</button>
          <button type="button" className="button-link" aria-label={`移除此项 ${entry.file.name}`} onClick={() => onRemoveUpload(entry.key)}>移除此项</button>
        </> : <span role="status">上传中… 暂不能发新消息。</span>}
      </li>)}
    </ul>}
    {draftAttachmentIDs(draft) && <small>
      {retryAnswer ? "重试原答复时，附件会保留在草稿中。" : draft.quote?.answer && "带附件的回复将作为普通消息发送。"}
      发送后，获准的收件成员和关联任务负责人可读取附件。
    </small>}
  </div>;
}
