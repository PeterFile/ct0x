import { t } from "../../i18n/chat";
import { useEffect, useState } from "react";
import { request } from "../../api/client";
import type { FileContent, MessageReference } from "../../api/types";
import { Icon } from "../../Icon";
import { attachmentText, draftAttachmentIDs, type Draft } from "./draft";
import { plainMessageExcerpt, type PreviewReference } from "./MessageContent";
import type { ChatUpload } from "./uploads";
import { FileTypeIcon, fileBaseName } from "./FileTypeIcon";
import { Button } from "../../ui/Button";
import "./composer-file-tray.css";

type FileReference = Extract<MessageReference, { kind: "file" }>;

const attachmentUrlPattern = /\]\((\/api\/v1\/[^\s()]+)\)$/;
const rasterImagePattern = /\.(?:png|jpe?g|gif|webp|avif)$/i;

function extractAttachmentUrl(markdown: string): string | undefined {
  return attachmentUrlPattern.exec(markdown)?.[1];
}

function imageMimeType(bytes: Uint8Array): string | undefined {
  const ascii = (start: number, end: number) => String.fromCharCode(...bytes.subarray(start, end));
  if (bytes[0] === 0x89 && ascii(1, 8) === "PNG\r\n\x1a\n") return "image/png";
  if (bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) return "image/jpeg";
  if (ascii(0, 6) === "GIF87a" || ascii(0, 6) === "GIF89a") return "image/gif";
  if (ascii(0, 4) === "RIFF" && ascii(8, 12) === "WEBP") return "image/webp";
  if (ascii(4, 12) === "ftypavif" || ascii(4, 12) === "ftypavis") return "image/avif";
  return undefined;
}

function useAttachmentThumb(url: string | undefined, name: string): { thumb: string; clearThumb: () => void } {
  const [thumb, setThumb] = useState("");
  useEffect(() => {
    setThumb("");
    if (!url || !rasterImagePattern.test(name)) return;
    const controller = new AbortController();
    let objectUrl: string | undefined;
    void request<FileContent>(url, { signal: controller.signal }).then(file => {
      if (controller.signal.aborted || file.encoding !== "base64") return;
      const binary = atob(file.content);
      const bytes = new Uint8Array(binary.length);
      for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
      const mime = imageMimeType(bytes);
      if (!mime) return;
      objectUrl = URL.createObjectURL(new Blob([bytes], { type: mime }));
      setThumb(objectUrl);
    }).catch(() => {});
    return () => {
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [url, name]);
  return { thumb, clearThumb: () => setThumb("") };
}

function AttachmentPill({
  name,
  url,
  onPreview,
  onRemove,
}: {
  name: string;
  url?: string;
  onPreview: (reference: PreviewReference) => void;
  onRemove: () => void;
}) {
  const { thumb, clearThumb } = useAttachmentThumb(url, name);
  const previewable = Boolean(url);
  return (
    <li className="composer-file-pill" data-has-thumb={Boolean(thumb) || undefined} title={name}>
      {previewable ? (
        <button
          type="button"
          className="composer-file-pill-body"
          aria-label={name}
          onClick={() => onPreview({ url: url!, name })}
        >
          {thumb ? (
            <img className="composer-file-thumb" src={thumb} alt="" onError={clearThumb} />
          ) : (
            <FileTypeIcon name={name} size={18} />
          )}
          <span className="composer-file-name">{name}</span>
        </button>
      ) : (
        <span className="composer-file-pill-body">
          <FileTypeIcon name={name} size={18} />
          <span className="composer-file-name">{name}</span>
        </span>
      )}
      <Button
        type="button"
        variant="icon" className="composer-file-remove"
        aria-label={t("移除附件 {0}", name)}
        onClick={onRemove}
      >
        <Icon name="close" size={14} />
      </Button>
    </li>
  );
}

function FileReferencePill({
  item,
  onRemove,
}: {
  item: FileReference;
  onRemove: () => void;
}) {
  const name = fileBaseName(item.path);
  const fullLabel = `${item.copy_name} ${item.path}`;
  return (
    <li className="composer-file-pill" data-kind="reference" title={item.path}>
      <span className="composer-file-pill-body">
        <FileTypeIcon name={name} size={18} />
        <span className="composer-file-name">{name}</span>
      </span>
      <Button
        type="button"
        variant="icon" className="composer-file-remove"
        aria-label={t("移除引用 {0}", fullLabel)}
        onClick={onRemove}
      >
        <Icon name="close" size={14} />
      </Button>
    </li>
  );
}

export function ComposerFileTray({
  draft,
  uploads,
  fileReferences,
  retryAnswer,
  onRemoveAttachment,
  onRemoveReference,
  onPreview,
  onRetryUpload,
  onRemoveUpload,
}: {
  draft: Draft;
  uploads: readonly ChatUpload[];
  fileReferences: readonly FileReference[];
  retryAnswer: boolean;
  onRemoveAttachment: (index: number) => void;
  onRemoveReference: (item: FileReference) => void;
  onPreview: (reference: PreviewReference) => void;
  onRetryUpload: (entry: ChatUpload) => void;
  onRemoveUpload: (key: string) => void;
}) {
  const hasAttachments = Boolean(draft.attachments?.length);
  const hasFileRefs = fileReferences.length > 0;
  const hasUploads = uploads.length > 0;
  if (!hasAttachments && !hasFileRefs && !hasUploads) return null;

  return (
    <div className="composer-file-tray">
      {(hasAttachments || hasFileRefs) && (
        <ul className="composer-file-list" aria-label={t("聊天框文件与附件")}>
          {draft.attachments?.map((file, index) => {
            const markdown = attachmentText(file);
            const name = plainMessageExcerpt(markdown) || t("未命名文件");
            const url = extractAttachmentUrl(markdown);
            return (
              <AttachmentPill
                key={markdown}
                name={name}
                url={url}
                onPreview={onPreview}
                onRemove={() => onRemoveAttachment(index)}
              />
            );
          })}
          {fileReferences.map(item => (
            <FileReferencePill
              key={`${item.copy_id}:${item.path}`}
              item={item}
              onRemove={() => onRemoveReference(item)}
            />
          ))}
        </ul>
      )}
      {hasUploads && (
        <ul className="composer-file-list composer-upload-list" aria-label={t("附件上传")}>
          {uploads.map(entry => (
            <li key={entry.key} className="composer-file-pill composer-file-upload" data-error={Boolean(entry.error) || undefined}>
              <span className="composer-file-pill-body">
                <FileTypeIcon name={entry.file.name} size={18} />
                <span className="composer-file-name">{entry.file.name}</span>
              </span>
              {entry.error ? (
                <span className="composer-upload-actions">
                  <span role="alert">{entry.error} {t("暂不能发新消息。")}</span>
                  <Button
                    type="button"
                    variant="link"
                    aria-description={entry.file.name}
                    onClick={() => onRetryUpload(entry)}
                  >
                    {t("重试上传")}
                  </Button>
                  <Button
                    type="button"
                    variant="link"
                    aria-label={t("移除此项 {0}", entry.file.name)}
                    onClick={() => onRemoveUpload(entry.key)}
                  >
                    {t("移除此项")}
                  </Button>
                </span>
              ) : (
                <span className="composer-upload-status" role="status">{t("上传中… 暂不能发新消息。")}</span>
              )}
            </li>
          ))}
        </ul>
      )}
      {draftAttachmentIDs(draft) && (retryAnswer || draft.quote?.answer) && (
        <small className="composer-file-note">
          {retryAnswer ? t("重试原答复时，附件会保留在草稿中。") : t("带附件的回复将作为普通消息发送。")}
        </small>
      )}
    </div>
  );
}
