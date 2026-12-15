import { memo, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { createPortal } from "react-dom";
import type { Nodes } from "mdast";
import { unified } from "unified";
import ReactMarkdown from "react-markdown";
import remarkParse from "remark-parse";
import remarkGfm from "remark-gfm";
import rehypeHighlight from "rehype-highlight";
import { errorText, request } from "../../api/client";
import type { FileContent } from "../../api/types";
import { highlightMentions, type RecipientNames } from "./mentions";
import { Icon } from "../../Icon";
import { planCard } from "./planCard";

export type PreviewReference = { url: string; name: string };

const remarkPlugins = [remarkGfm];
const markdown = unified().use(remarkParse).use(remarkPlugins);
const rehypePlugins = [rehypeHighlight];
const planPlugins = [...rehypePlugins, planCard];
const fileID = /^[A-Za-z0-9_-]{1,160}$/;
const maximumText = 128_000;

function previewURL(path: string, url?: string) {
  const attachments = `${path}/attachments/`;
  if (url?.startsWith(attachments)) {
    const [id, content, ...extra] = url.slice(attachments.length).split("/");
    return fileID.test(id) && content === "content" && !extra.length ? url : undefined;
  }
  const prefix = `${path}/artifacts/`;
  if (!url?.startsWith(prefix)) return;
  const [artifact, relation, version, content, ...remainder] = url.slice(prefix.length).split("/");
  if (relation === "versions" && content === "content" && remainder.length === 0 && fileID.test(artifact) && fileID.test(version)) return url;
}

function readableText(node: Nodes): string {
  switch (node.type) {
    case "text": case "code": case "inlineCode": return node.value;
    case "image": case "imageReference": return node.alt || "图片";
    case "break": return " ";
    case "root": case "blockquote": case "list": case "listItem": case "table": case "tableRow":
      return node.children.map(readableText).filter(Boolean).join(" ");
    default: return "children" in node ? node.children.map(readableText).join("") : "";
  }
}

export function plainMessageExcerpt(content: string) {
  const complete = content.replace(/(\]\(\/api\/v1\/[^\s()]*)$/i, "$1)");
  return readableText(markdown.parse(complete)).replace(/\/api\/v1\/projects\/[^\s)]*/gi, "附件").replace(/[\r\n]+/g, " ").trim();
}

function webURL(url?: string) {
  if (!url || !/^https?:\/\//i.test(url)) return;
  try {
    const parsed = new URL(url);
    if (!parsed.username && !parsed.password) return parsed.href;
  } catch {}
}

function PreviewButton({ url, name, onPreview }: PreviewReference & { onPreview: (reference: PreviewReference) => void }) {
  const button = useRef<HTMLButtonElement>(null);
  const [image, setImage] = useState("");

  useEffect(() => {
    if (!button.current || !/\.(?:png|jpe?g|gif|webp|avif)$/i.test(name) || typeof IntersectionObserver === "undefined") return;
    const controller = new AbortController();
    let thumbnail: string | undefined;
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) return;
      observer.disconnect();
      void request<FileContent>(url, { signal: controller.signal }).then(file => {
        if (controller.signal.aborted || file.encoding !== "base64") return;
        const data = previewData(file);
        thumbnail = data.url;
        if (data.image) setImage(data.url);
      }).catch(() => {});
    });
    observer.observe(button.current);
    return () => {
      observer.disconnect();
      controller.abort();
      if (thumbnail) URL.revokeObjectURL(thumbnail);
    };
  }, [url, name]);

  return <button ref={button} type="button" className="chat-preview-link" aria-label={name} title={name} onClick={() => onPreview({ url, name })}>
    {image ? <img src={image} alt="" onError={() => setImage("")} /> : <Icon name="file" size={34} />}
    <span>{name}</span>
  </button>;
}

function CopyableCodeBlock({ children }: { children?: ReactNode }) {
  const block = useRef<HTMLPreElement>(null);
  const [feedback, setFeedback] = useState<{ text: string; label: string }>();

  useEffect(() => {
    const text = block.current?.textContent;
    setFeedback(current => current?.text === text ? current : undefined);
  }, [children]);

  async function copy() {
    const text = block.current?.textContent;
    if (typeof text !== "string") return;
    let label = "已复制";
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      label = "复制失败，重试";
    }
    if (block.current?.textContent === text) setFeedback({ text, label });
  }

  return <div className="chat-code-block">
    <button type="button" onClick={() => void copy()} aria-live="polite">{feedback?.label ?? "复制代码"}</button>
    <pre ref={block}>{children}</pre>
  </div>;
}

export const MessageContent = memo(function MessageContent({ content, path, onPreview, recipients, names, discussion }: {
  discussion?: boolean;
  recipients?: readonly string[];
  names?: RecipientNames;
  content: string;
  path: string;
  onPreview: (reference: PreviewReference) => void;
}) {
  const plugins = discussion && /^## 方案[ \t]*\r?\n/.test(content) ? planPlugins : rehypePlugins;
  return <div className="chat-markdown">
    <ReactMarkdown remarkPlugins={remarkPlugins} rehypePlugins={recipients?.length && names ? [...plugins, highlightMentions(recipients, names)] : plugins} skipHtml
      urlTransform={(url, key) => previewURL(path, url) ?? webURL(url) ?? (key === "href" && url.startsWith("#") ? url : "")}
      components={{
        a: ({ href, children }) => {
          const preview = previewURL(path, href);
          if (preview) {
            const name = typeof children === "string" && children !== href ? children : "附件";
            return <PreviewButton url={preview} name={name} onPreview={onPreview} />;
          }
          if (href?.startsWith("#")) return <a href={href}>{children}</a>;
          return href ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a> : <>{children}</>;
        },
        img: ({ src, alt }) => {
          const name = alt || "图片";
          const preview = previewURL(path, typeof src === "string" ? src : undefined);
          if (preview) return <PreviewButton url={preview} name={name} onPreview={onPreview} />;
          return <span>{name}</span>;
        },
        pre: CopyableCodeBlock,
        table: ({ children }) => <div className="chat-table"><table>{children}</table></div>,
      }}>
      {content}
    </ReactMarkdown>
  </div>;
});

type PreviewData = { url: string; text?: string; image: boolean; cropped: boolean };

function imageType(bytes: Uint8Array) {
  const ascii = (start: number, end: number) => String.fromCharCode(...bytes.subarray(start, end));
  if (bytes[0] === 0x89 && ascii(1, 8) === "PNG\r\n\x1a\n") return "image/png";
  if (bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) return "image/jpeg";
  if (ascii(0, 6) === "GIF87a" || ascii(0, 6) === "GIF89a") return "image/gif";
  if (ascii(0, 4) === "RIFF" && ascii(8, 12) === "WEBP") return "image/webp";
  if (ascii(4, 12) === "ftypavif" || ascii(4, 12) === "ftypavis") return "image/avif";
  return undefined;
}

function previewData(content: FileContent): PreviewData {
  if (content.encoding === "utf-8") {
    const url = URL.createObjectURL(new Blob([content.content], { type: "text/plain; charset=utf-8" }));
    return { url, text: content.content.slice(0, maximumText), image: false, cropped: content.content.length > maximumText };
  }
  if (content.encoding !== "base64") throw new Error("无法识别附件编码");
  const binary = atob(content.content);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < bytes.length; i++) bytes[i] = binary.charCodeAt(i);
  const type = imageType(bytes);
  return { url: URL.createObjectURL(new Blob([bytes], { type: type ?? "application/octet-stream" })), image: !!type, cropped: false };
}

export function FilePreview({ reference, content, onClose }: {
  reference: PreviewReference;
  content?: FileContent;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [preview, setPreview] = useState<PreviewData>();
  const [error, setError] = useState("");
  const [imageFailed, setImageFailed] = useState(false);

  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    let objectURL: string | undefined;
    const load = content ? Promise.resolve(content) : request<FileContent>(reference.url, { signal: controller.signal });
    void load.then(file => {
      if (controller.signal.aborted) return;
      const data = previewData(file);
      objectURL = data.url;
      setPreview(data);
    }).catch(failure => {
      if (!controller.signal.aborted) setError(errorText(failure));
    });
    return () => {
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [content, reference.url]);

  return createPortal(<dialog ref={dialog} className="chat-file-preview" aria-label={reference.name} onClose={onClose}>
    <header>
      <h2>{reference.name}</h2>
      <button type="button" className="icon-button" aria-label="关闭预览" title="关闭预览" onClick={() => dialog.current?.close()}>
        <Icon name="close" />
      </button>
    </header>
    <div className="chat-file-content">
      {error && <p role="alert">{error}</p>}
      {!error && !preview && <p role="status">正在读取附件…</p>}
      {preview?.image && !imageFailed && <img src={preview.url} alt={reference.name} onError={() => setImageFailed(true)} />}
      {preview?.text !== undefined && <pre tabIndex={0}>{preview.text || "空文件"}</pre>}
      {preview && (imageFailed || (!preview.image && preview.text === undefined)) && <p>下载附件以查看内容。</p>}
      {preview?.cropped && <p>此处显示文件开头。可下载完整文件。</p>}
    </div>
    {preview && <a href={preview.url} download={reference.name}>下载附件</a>}
  </dialog>, document.body);
}
