import { useLocale } from "../../i18n";
import { t } from "../../i18n/chat";
import { createContext, isValidElement, memo, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { createPortal } from "react-dom";
import type { Root } from "hast";
import type { Nodes } from "mdast";
import { unified } from "unified";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkParse from "remark-parse";
import remarkGfm from "remark-gfm";
import rehypeHighlight from "rehype-highlight";
import { errorText, request } from "../../api/client";
import { AlertBanner } from "../../ui/Alert";
import type { FileContent, Member, MessageReference, Task } from "../../api/types";
import { resolveAppearance, storedAppearance, useIdentity } from "../../Avatar";
import { highlightBots, highlightMentions, highlightTaskReferences, type RecipientNames } from "./mentions";
import { BotLink, BotMatcher, DirectBotName, isCloseBubbleTint, useBotDirectory } from "./BotLink";
import { highlightDirectBotParts, type DirectBotText } from "./directBotParts";
import { LinkHoverCard, MemberHoverCard, TaskHoverCard, type TaskReferenceItem } from "./MessageHoverCards";
import { Button } from "../../ui/Button";
import { TableScroll } from "../../ui/TableScroll";
import { useScrollableContent } from "../../ui/useScrollableContent";
import { Icon } from "../../Icon";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { planSection } from "./planSection";

export type PreviewReference = { url: string; name: string };

const remarkPlugins = [remarkGfm];
const markdown = unified().use(remarkParse).use(remarkPlugins);
const rehypePlugins = [rehypeHighlight];
const planPlugins = [...rehypePlugins, planSection];
const fileID = /^[A-Za-z0-9_-]{1,160}$/;
const maximumText = 128_000;

function previewURL(path: string, url?: string) {
  const attachments = `${path}/attachments/`;
  if (!url?.startsWith(attachments)) return;
  const [id, content, ...extra] = url.slice(attachments.length).split("/");
  return fileID.test(id) && content === "content" && !extra.length ? url : undefined;
}

function readableText(node: Nodes): string {
  switch (node.type) {
    case "text": case "code": case "inlineCode": return node.value;
    case "image": case "imageReference": return node.alt || t("图片");
    case "break": return " ";
    case "root": case "blockquote": case "list": case "listItem": case "table": case "tableRow":
      return node.children.map(readableText).filter(Boolean).join(" ");
    default: return "children" in node ? node.children.map(readableText).join("") : "";
  }
}

export function plainMessageExcerpt(content: string) {
  const complete = content.replace(/(\]\(\/api\/v1\/[^\s()]*)$/i, "$1)");
  return readableText(markdown.parse(complete)).replace(/\/api\/v1\/(?:projects|direct-chats)\/[^\s)]*/gi, t("附件")).replace(/[\r\n]+/g, " ").trim();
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

  return <button ref={button} type="button" className="chat-preview-link" aria-label={name} onClick={event => {
    event.currentTarget.focus({ preventScroll: true });
    onPreview({ url, name });
  }}>
    {image ? <img src={image} alt="" onError={() => setImage("")} /> : <Icon name="file" size={18} />}
    <span>{name}</span>
  </button>;
}

function codeLanguage(children: ReactNode) {
  if (!isValidElement<{ className?: string }>(children)) return "";
  const match = /\blanguage-([^\s]+)/.exec(children.props.className ?? "");
  return match ? match[1] : "";
}

function MessageTable({ children }: { children?: ReactNode }) {
  return <TableScroll className="chat-table"><table>{children}</table></TableScroll>;
}

function CopyableCodeBlock({ children }: { children?: ReactNode }) {
  const block = useScrollableContent<HTMLPreElement>(children);
  const [feedback, setFeedback] = useState<{ text: string; copied: boolean }>();

  useEffect(() => {
    const text = block.current?.textContent;
    setFeedback(current => current?.text === text ? current : undefined);
  }, [children]);

  async function copy() {
    const text = block.current?.textContent;
    if (typeof text !== "string") return;
    let copied = true;
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      copied = false;
    }
    if (block.current?.textContent === text) setFeedback({ text, copied });
  }

  const label = !feedback ? t("复制代码") : feedback.copied ? t("已复制") : t("复制失败，重试");
  const language = codeLanguage(children);

  return <div className="chat-code-block">
    <div className="chat-code-header">
      <span>{language || t("代码")}</span>
      <Button type="button" variant="ghost" size="xs" onClick={() => void copy()} aria-live="polite">
        <Icon name={feedback?.copied ? "check" : "copy"} size={14} />{label}
      </Button>
    </div>
    <pre ref={block}>{children}</pre>
  </div>;
}

function animateStreamTail(tail: string) {
  return () => (tree: Root) => {
    const block = tree.children.at(-1);
    if (block?.type !== "element" || block.tagName !== "p") return;
    const text = block.children.at(-1);
    if (text?.type !== "text" || !text.value.endsWith(tail)) return;
    text.value = text.value.slice(0, -tail.length);
    block.children.push({ type: "element", tagName: "span", properties: { className: ["live-text-tail"] },
      children: [{ type: "text", value: tail }] });
  };
}

type InlineLinks = {
  staticLinks?: boolean;
  names?: RecipientNames;
  members?: ReadonlyMap<string, Member>;
  tasks?: ReadonlyMap<string, Task>;
};

const InlineData = createContext<InlineLinks & {
  linkBots: boolean;
  showPreviews: boolean;
  taskReferences: ReadonlyMap<string, TaskReferenceItem>;
}>({ linkBots: false, showPreviews: false, taskReferences: new Map() });

const inlineComponents: Components = {
  mark: function MemberMention({ node: _node, children, ...props }) {
    const { linkBots, members, names, showPreviews } = useContext(InlineData);
    const botDirectory = useBotDirectory();
    const memberId = (props as Record<string, unknown>)["data-member-id"];
    const member = linkBots && typeof memberId === "string" ? members?.get(memberId) : undefined;
    const identity = useIdentity(member?.id ?? "");
    if (!member || typeof memberId !== "string") return <mark {...props}>{children}</mark>;
    if (botDirectory?.teamHostID) return <mark {...props}><BotLink member={member}>{children}</BotLink></mark>;
    const bot = member.bot_id ? botDirectory?.byID.get(member.bot_id) : undefined;
    const tint = bot ? resolveAppearance(storedAppearance(bot.id, bot.avatar)).tint.id : identity.tint.id;
    const fallback = isCloseBubbleTint(tint, botDirectory?.outgoingTint) ? "true" : undefined;
    const trigger = <mark {...props} data-member-tint={tint} data-outgoing-fallback={fallback}><BotLink member={member}>{children}</BotLink></mark>;
    if (!showPreviews) return trigger;
    const displayName = names?.get(memberId)?.recipient ?? member.name ?? t("成员");
    return <MemberHoverCard member={member} bot={bot} displayName={displayName} trigger={trigger} />;
  },
  span: function MessageSpan({ node: _node, children, ...props }) {
    const { linkBots, members, names, showPreviews, tasks, taskReferences } = useContext(InlineData);
    const data = props as Record<string, unknown>;
    const directId = data["data-direct-bot-id"];
    const directChat = data["data-direct-chat-id"];
    if (linkBots && typeof directId === "string" && typeof directChat === "string") {
      return <DirectBotName chat={directChat} id={directId}>{children}</DirectBotName>;
    }
    const botName = data["data-bot-name"];
    if (linkBots && typeof botName === "string") return <BotLink name={botName} hoverCard={showPreviews}>{children}</BotLink>;
    const memberId = data["data-recipient-id"];
    if (linkBots && typeof memberId === "string") return <span {...props}>
      <BotLink member={members?.get(memberId)}>{children}</BotLink>
    </span>;
    const taskId = data["data-task-id"];
    if (!showPreviews || typeof taskId !== "string") return <span {...props}>{children}</span>;
    const task = tasks?.get(taskId);
    const reference = taskReferences.get(taskId);
    if (!task && !reference) return <span {...props}>{children}</span>;
    return (
      <TaskHoverCard
        task={task}
        reference={reference}
        names={names}
        trigger={<span {...props} tabIndex={0}>{children}</span>}
      />
    );
  },
};

export const MessageContent = memo(function MessageContent({
  content, path, onPreview, recipients, groupAddress, names, references, members, tasks, hoverPreviews, discussion, staticLinks, streamTail, directText,
}: InlineLinks & {
  streamTail?: string;
  directText?: DirectBotText;
  discussion?: boolean;
  recipients?: readonly string[];
  groupAddress?: boolean;
  references?: readonly MessageReference[];
  hoverPreviews?: boolean;
  content: string;
  path: string;
  onPreview?: (reference: PreviewReference) => void;
}) {
  useLocale();
  const matchName = useContext(BotMatcher);
  const teamLinks = !!useBotDirectory()?.teamHostID;
  const linkBots = !staticLinks || teamLinks;
  const showPreviews = Boolean(hoverPreviews && !staticLinks);
  const taskReferences = useMemo(() => {
    const map = new Map<string, TaskReferenceItem>();
    for (const item of references ?? []) {
      if (item.kind === "task" && !map.has(item.task_id)) map.set(item.task_id, item);
    }
    return map;
  }, [references]);
  const isPlan = Boolean(discussion && /^## 方案[ \t]*\r?\n/.test(content));
  const activeRehypePlugins = useMemo(() => {
    const base = isPlan ? planPlugins : rehypePlugins;
    if (directText) return staticLinks || teamLinks ? base : [...base, highlightDirectBotParts(directText, path, content)];
    const mentionPlugin = recipients?.length && names ? [highlightMentions(recipients, names, groupAddress)] : [];
    const taskPlugin = taskReferences.size && references ? [highlightTaskReferences(references)] : [];
    const botPlugin = matchName && linkBots ? [highlightBots(matchName)] : [];
    const tailPlugin = streamTail ? [animateStreamTail(streamTail)] : [];
    return [...base, ...mentionPlugin, ...taskPlugin, ...botPlugin, ...tailPlugin];
  }, [isPlan, recipients, groupAddress, names, taskReferences.size, references, matchName, linkBots, streamTail,
    directText, staticLinks, teamLinks, path, content]);

  return <InlineData value={{ linkBots, members, names, showPreviews, tasks, taskReferences }}>
    <div className="chat-markdown">
      <ReactMarkdown remarkPlugins={remarkPlugins} rehypePlugins={activeRehypePlugins} skipHtml
        urlTransform={(url, key) => previewURL(path, url) ?? (staticLinks ? "" : webURL(url) ?? (key === "href" && url.startsWith("#") ? url : ""))}
        components={{
          a: ({ href, children, node }) => {
            const preview = previewURL(path, href);
            if (preview) {
              const name = typeof children === "string" && children !== href ? children : t("附件");
              return onPreview ? <PreviewButton url={preview} name={name} onPreview={onPreview} /> : <span>{name}</span>;
            }
            if (staticLinks) return <span>{children}</span>;
            if (href?.startsWith("#")) return <a href={href}>{children}</a>;
            if (!href) return <>{children}</>;
            if (showPreviews && webURL(href)) return (
              <LinkHoverCard href={href} inPlan={node?.properties.dataPlanLink === true}>{children}</LinkHoverCard>
            );
            return <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>;
          },
          ...inlineComponents,
          img: ({ src, alt }) => {
            const name = alt || t("图片");
            const preview = previewURL(path, typeof src === "string" ? src : undefined);
            if (preview && onPreview) return <PreviewButton url={preview} name={name} onPreview={onPreview} />;
            return <span>{name}</span>;
          },
          pre: CopyableCodeBlock,
          table: MessageTable,
        }}>
        {content}
      </ReactMarkdown>
    </div>
  </InlineData>;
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
  if (content.encoding !== "base64") throw new Error(t("无法识别附件编码"));
  const binary = atob(content.content);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < bytes.length; i++) bytes[i] = binary.charCodeAt(i);
  const type = imageType(bytes);
  return { url: URL.createObjectURL(new Blob([bytes], { type: type ?? "application/octet-stream" })), image: !!type, cropped: false };
}

export function FilePreview({ reference, onClose }: {
  reference: PreviewReference;
  onClose: () => void;
}) {
  const layer = useDialogExit(onClose);
  const reading = useRef<AbortController>(null);
  const title = useRef<HTMLHeadingElement>(null);
  const [preview, setPreview] = useState<PreviewData>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [imageFailed, setImageFailed] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    reading.current = controller;
    let objectURL: string | undefined;
    void request<FileContent>(reference.url, { signal: controller.signal }).then(file => {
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
  }, [reference.url, attempt]);

  return createPortal(<Dialog {...layer} className="chat-file-preview" title={reference.name} closeLabel={t("关闭预览")}
    headingRef={title} initialFocus={title} bodyClassName="chat-file-content" onClose={() => reading.current?.abort()}
    footer={preview && <>
      {preview.cropped && <span className="muted">{t("仅显示文件开头")}</span>}
      <a href={preview.url} download={reference.name}>{t("下载附件")}</a>
    </>}>
    {error && <AlertBanner size="sm" variant="danger" title={<>{t("附件读取失败")}　{error}</>} action={{ label: t("重新读取附件"), onClick: () => {
        setError("");
        setAttempt(n => n + 1);
      } }} />}
    {!error && !preview && <p role="status">{t("正在读取附件…")}</p>}
    {preview?.image && !imageFailed && <img src={preview.url} alt={reference.name} onError={() => setImageFailed(true)} />}
    {preview?.text !== undefined && <pre tabIndex={0}>{preview.text || t("空文件")}</pre>}
    {preview && (imageFailed || (!preview.image && preview.text === undefined)) && <p>{t("此附件无法预览")}</p>}
  </Dialog>, document.body);
}
