import { t } from "../../i18n/chat";
import { isValidElement, useLayoutEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { spring } from "motion/react";
import { errorText } from "../../api/client";
import type { BotConversation, Member, MessageReference, Task } from "../../api/types";
import { Avatar, MemberName, Portrait, resolveAppearance, storedAppearance, useIdentity } from "../../Avatar";
import { Icon } from "../../Icon";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Dialog, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { HoverCard, type HoverCardApi } from "../../ui/HoverCard";
import { useReduce } from "../../ui/useReduce";
import { statusTone } from "../../ui/format";
import { useMemberActivity } from "../members/MemberActivity";
import { TaskMark } from "../operations/StatusMark";
import { taskStatusLabel, taskStatusState } from "../operations/task-status";
import type { RecipientNames } from "./mentions";
import "./message-hover-cards.css";

export type TaskReferenceItem = Extract<MessageReference, { kind: "task" }>;

export type ExternalLinkAnalysis = {
  href: string;
  protocol: "https:" | "http:";
  host: string;
  path: string;
  insecure: boolean;
  mismatchWarning?: string;
};

const bareHostPattern = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}(?::\d{1,5})?(?:[/?#]\S*)?$/i;
const embeddedUrlPattern = /https?:\/\/[^\s<>"'`）)】》]+/gi;

function extractNodeText(node: ReactNode): string {
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(extractNodeText).join("");
  if (isValidElement<{ children?: ReactNode }>(node)) return extractNodeText(node.props.children);
  return "";
}

function normalizeComparableUrl(url: URL) {
  const path = url.pathname === "/" && !url.search && !url.hash ? "" : url.pathname;
  return `${url.protocol}//${url.host.toLowerCase()}${path}${url.search}${url.hash}`;
}

function parseVisibleCandidate(text: string): { url: URL; explicitScheme: boolean } | null {
  const trimmed = text.trim();
  if (!trimmed) return null;
  if (/^https?:\/\//i.test(trimmed) && !/\s/.test(trimmed)) {
    try {
      return { url: new URL(trimmed), explicitScheme: true };
    } catch {
      return null;
    }
  }
  if (bareHostPattern.test(trimmed)) {
    try {
      return { url: new URL(`https://${trimmed}`), explicitScheme: false };
    } catch {
      return null;
    }
  }
  const embedded = trimmed.match(embeddedUrlPattern);
  if (embedded?.[0]) {
    try {
      return { url: new URL(embedded[0]), explicitScheme: true };
    } catch {
      return null;
    }
  }
  return null;
}

export function analyzeExternalLink(href: string, visibleText: string): ExternalLinkAnalysis | null {
  let parsed: URL;
  try {
    parsed = new URL(href);
  } catch {
    return null;
  }
  if (parsed.protocol !== "https:" && parsed.protocol !== "http:") return null;
  if (parsed.username || parsed.password) return null;

  const path = `${parsed.pathname}${parsed.search}${parsed.hash}` || "/";
  let mismatchWarning: string | undefined;
  const candidate = parseVisibleCandidate(visibleText);
  if (candidate) {
    const shown = candidate.url;
    const targetHost = parsed.host.toLowerCase();
    const shownHost = shown.host.toLowerCase();
    if (shownHost !== targetHost) {
      mismatchWarning = t("显示域名（{0}）与实际目标域名不一致", shown.host);
    } else if (candidate.explicitScheme && normalizeComparableUrl(shown) !== normalizeComparableUrl(parsed)) {
      mismatchWarning = t("显示链接与实际目标地址不一致");
    } else if (!candidate.explicitScheme) {
      const shownPath = shown.pathname === "/" && !shown.search && !shown.hash ? "" : `${shown.pathname}${shown.search}${shown.hash}`;
      const targetPath = parsed.pathname === "/" && !parsed.search && !parsed.hash ? "" : `${parsed.pathname}${parsed.search}${parsed.hash}`;
      if (shownPath && shownPath !== targetPath) {
        mismatchWarning = t("显示路径与实际目标地址不一致");
      }
    }
  }

  return {
    href: parsed.href,
    protocol: parsed.protocol,
    host: parsed.host,
    path,
    insecure: parsed.protocol === "http:",
    mismatchWarning,
  };
}

const MEMBER_HOVER_OPEN_DELAY = 350;
const MEMBER_HOVER_CLOSE_DELAY = 220;

export type BotMessageHandler = (bot: BotConversation) => Promise<void> | void;

function BotMessageAction({
  bot,
  displayName,
  onMessage,
  onClose,
}: {
  bot: BotConversation;
  displayName: string;
  onMessage: BotMessageHandler;
  onClose: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function handleClick() {
    if (busy || bot.primary_unavailable) return;
    setBusy(true);
    setError("");
    try {
      await onMessage(bot);
      onClose();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="msg-hover-actions">
      <Button
        type="button"
        variant="secondary"
        size="xs"
        className="msg-hover-message-btn"
        disabled={busy || bot.primary_unavailable}
        loading={busy}
        aria-label={t("与{0}私聊", displayName)}
        title={bot.primary_unavailable ? t("主会话暂不可用") : undefined}
        onClick={() => void handleClick()}
      >
        <Icon name="thread" size={14} />
        {t("私聊")}
      </Button>
      {error && <p className="msg-hover-error" role="alert">{error}</p>}
    </div>
  );
}

function MemberPreviewBody({
  member,
  bot,
  displayName,
  onMessage,
  onClose,
}: {
  member: Member;
  bot?: BotConversation;
  displayName: string;
  onMessage?: BotMessageHandler;
  onClose: () => void;
}) {
  const { actions, fallback } = useMemberActivity();
  const active = member.status === "active";
  const action = active ? actions.get(member.id) ?? fallback : undefined;
  const tone = action ? statusTone(action.mood === "question" ? "waiting" : action.mood) : "neutral";
  const role = member.role || bot?.role || bot?.public_role;
  const metaParts = [
    member.provider_id || bot?.provider_id,
    member.model || bot?.model,
    member.lifecycle === "temporary" ? t("临时成员") : "",
  ].filter(Boolean);

  return (
    <div className="msg-hover-card">
      <div className="msg-hover-head">
        <Avatar id={member.id} size={42} mood={active ? action?.mood : undefined} />
        <div className="msg-hover-title-group">
          <div className="msg-hover-title-row">
            <MemberName id={member.id} tinted>{displayName}</MemberName>
            <Badge size="sm" data-tone={active ? (tone === "neutral" ? undefined : tone) : undefined}>
              {active ? action?.label ?? t("空闲") : t("已退出")}
            </Badge>
          </div>
          {role && <p className="msg-hover-desc">{role}</p>}
        </div>
      </div>
      {active && action?.detail && action.detail !== action.label && (
        <p className="msg-hover-detail">{action.detail}</p>
      )}
      {metaParts.length > 0 && (
        <div className="msg-hover-meta">
          {metaParts.map((part, index) => (
            <span key={`${index}:${part}`}>{part}</span>
          ))}
        </div>
      )}
      {bot && onMessage && (
        <BotMessageAction bot={bot} displayName={displayName} onMessage={onMessage} onClose={onClose} />
      )}
    </div>
  );
}

export function MemberHoverCard({
  member,
  bot,
  displayName,
  onMessage,
  trigger,
  disabled,
  openDelay = MEMBER_HOVER_OPEN_DELAY,
  closeDelay = MEMBER_HOVER_CLOSE_DELAY,
}: {
  member: Member;
  bot?: BotConversation;
  displayName: string;
  onMessage?: BotMessageHandler;
  trigger: ReactElement<React.HTMLAttributes<HTMLElement>>;
  disabled?: boolean;
  openDelay?: number;
  closeDelay?: number;
}) {
  const identity = useIdentity(member.id);
  const tint = bot ? resolveAppearance(storedAppearance(bot.id, bot.avatar)).tint.id : identity.tint.id;

  return (
    <HoverCard
      portal
      placement="bottom"
      align="start"
      width={272}
      openDelay={openDelay}
      allowWarmOpen={false}
      closeDelay={closeDelay}
      disabled={disabled}
      aria-label={t("成员预览 {0}", displayName)}
      data-member-tint={tint}
      className="msg-hover-surface msg-hover-tinted"
      trigger={trigger}
    >
      {(api: HoverCardApi) => (
        <MemberPreviewBody
          member={member}
          bot={bot}
          displayName={displayName}
          onMessage={onMessage}
          onClose={api.close}
        />
      )}
    </HoverCard>
  );
}

function BotPreviewBody({
  bot,
  displayName,
  onMessage,
  onClose,
}: {
  bot: BotConversation;
  displayName: string;
  onMessage?: BotMessageHandler;
  onClose: () => void;
}) {
  const appearance = resolveAppearance(storedAppearance(bot.id, bot.avatar));
  const role = bot.role || bot.public_role;
  const metaParts = [bot.provider_id, bot.model].filter(Boolean);

  return (
    <div className="msg-hover-card">
      <div className="msg-hover-head">
        <Portrait appearance={appearance} size={42} seed={bot.id} />
        <div className="msg-hover-title-group">
          <div className="msg-hover-title-row">
            <strong data-member-tint={appearance.tint.id}>{displayName}</strong>
            <Badge size="sm" data-tone={bot.primary ? "brand" : undefined}>
              {bot.primary ? t("主 Bot") : "Bot"}
            </Badge>
          </div>
          {role && <p className="msg-hover-desc">{role}</p>}
        </div>
      </div>
      {metaParts.length > 0 && (
        <div className="msg-hover-meta">
          {metaParts.map((part, index) => (
            <span key={`${index}:${part}`}>{part}</span>
          ))}
        </div>
      )}
      {onMessage && (
        <BotMessageAction bot={bot} displayName={displayName} onMessage={onMessage} onClose={onClose} />
      )}
    </div>
  );
}

export function BotHoverCard({
  bot,
  displayName,
  onMessage,
  trigger,
  disabled,
  openDelay = MEMBER_HOVER_OPEN_DELAY,
  closeDelay = MEMBER_HOVER_CLOSE_DELAY,
}: {
  bot: BotConversation;
  displayName: string;
  onMessage?: BotMessageHandler;
  trigger: ReactElement<React.HTMLAttributes<HTMLElement>>;
  disabled?: boolean;
  openDelay?: number;
  closeDelay?: number;
}) {
  const appearance = resolveAppearance(storedAppearance(bot.id, bot.avatar));

  return (
    <HoverCard
      portal
      placement="bottom"
      align="start"
      width={272}
      openDelay={openDelay}
      allowWarmOpen={false}
      closeDelay={closeDelay}
      disabled={disabled}
      aria-label={t("成员预览 {0}", displayName)}
      data-member-tint={appearance.tint.id}
      className="msg-hover-surface msg-hover-tinted"
      trigger={trigger}
    >
      {(api: HoverCardApi) => (
        <BotPreviewBody bot={bot} displayName={displayName} onMessage={onMessage} onClose={api.close} />
      )}
    </HoverCard>
  );
}

function TaskPreviewBody({
  task,
  reference,
  names,
}: {
  task?: Task;
  reference?: TaskReferenceItem;
  names?: RecipientNames;
}) {
  const title = task?.title ?? reference?.title ?? t("任务");
  const state = task ? taskStatusState(task) : undefined;
  const summary = task?.description?.trim() || task?.preview?.excerpt?.trim() || "";
  const ownerEntry = task?.assignee_member_id ? names?.get(task.assignee_member_id) : undefined;
  const assignee = task
    ? !task.assignee_member_id
      ? t("待分派")
      : !ownerEntry
        ? t("负责人不可用")
        : ownerEntry.active
          ? ownerEntry.recipient
          : t("{0}（已退出）", ownerEntry.recipient)
    : undefined;
  const revision = task?.revision ?? reference?.revision;

  return (
    <div className="msg-hover-card">
      <div className="msg-hover-title-row">
        <span className="msg-hover-icon" aria-hidden="true">
          <Icon name="tasks" size={15} />
        </span>
        <strong className="msg-hover-title">{title}</strong>
        {task && state && (
          <Badge size="sm" data-state={state} data-tone={statusTone(state)} icon={<TaskMark task={task} />}>
            {taskStatusLabel(task)}
          </Badge>
        )}
      </div>
      {summary && <p className="msg-hover-desc">{summary}</p>}
      <div className="msg-hover-meta">
        {assignee && <span>{t("负责人")} {assignee}</span>}
        {revision !== undefined && <span>{t("版本 r")}{revision}</span>}
        {!task && <span>{t("已引用任务")}</span>}
      </div>
    </div>
  );
}

export function TaskHoverCard({
  task,
  reference,
  names,
  trigger,
}: {
  task?: Task;
  reference?: TaskReferenceItem;
  names?: RecipientNames;
  trigger: ReactElement<React.HTMLAttributes<HTMLElement>>;
}) {
  const title = task?.title ?? reference?.title ?? t("任务");
  return (
    <HoverCard
      portal
      placement="bottom"
      align="start"
      width={296}
      aria-label={t("任务预览 {0}", title)}
      className="msg-hover-surface"
      trigger={trigger}
    >
      <TaskPreviewBody task={task} reference={reference} names={names} />
    </HoverCard>
  );
}

function LinkDetails({ info, full }: { info: ExternalLinkAnalysis; full?: boolean }) {
  return (
    <div className="msg-hover-card">
      <div className="msg-hover-title-row">
        <span className="msg-hover-icon" aria-hidden="true">
          <Icon name="globe" size={15} />
        </span>
        <strong className="msg-hover-title">{info.host}</strong>
        <Badge size="sm" tone={info.insecure ? "warning" : "neutral"}>
          {info.protocol === "https:" ? "HTTPS" : "HTTP"}
        </Badge>
      </div>
      <code className="msg-hover-url">{full ? info.href : info.path}</code>
      {info.mismatchWarning && (
        <p className="msg-hover-warning" role="note">
          <Icon name="alertTriangle" size={14} />
          <span>{info.mismatchWarning}</span>
        </p>
      )}
      {info.insecure && (
        <p className="msg-hover-note">{t("未加密连接（http）")}</p>
      )}
    </div>
  );
}

type LinkOrigin = { trigger: HTMLButtonElement; x: number; y: number };
const linkSpring = String(spring({ keyframes: [0, 1], stiffness: 600, damping: 26 }));

function LinkPreview({ info, origin, onClose }: {
  info: ExternalLinkAnalysis;
  origin: LinkOrigin;
  onClose: () => void;
}) {
  const layer = useDialogExit(onClose);
  const title = useRef<HTMLHeadingElement>(null);
  const reduce = useReduce();
  const { trigger, x, y } = origin;
  useLayoutEffect(() => {
    if (!layer.open || reduce) return;
    const history = trigger.closest(".message-history");
    history?.classList.add("previewing-link");
    return () => history?.classList.remove("previewing-link");
  }, [layer.open, reduce, trigger]);

  return createPortal(
    <Dialog {...layer} trigger={trigger} title={t("链接预览")} closeLabel={t("关闭预览")}
      className="msg-link-preview" icon={false} headingRef={title} initialFocus={title}
      style={{
        "--link-spring": linkSpring,
        transformOrigin: `calc(50% - 50vw + ${x}px) calc(50% - 50vh + ${y}px)`,
      } as React.CSSProperties}
      footer={<a href={info.href} target="_blank" rel="noopener noreferrer">{t("在新标签页打开")}<Icon name="external" size={14} /></a>}>
      <LinkDetails info={info} full />
    </Dialog>,
    document.body,
  );
}

export function LinkHoverCard({
  href,
  children,
  inPlan,
}: {
  href: string;
  inPlan: boolean;
  children: ReactNode;
}) {
  const [origin, setOrigin, key] = useDialogEntry<LinkOrigin>();
  const visibleText = extractNodeText(children);
  const info = analyzeExternalLink(href, visibleText);
  const anchor = <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>;
  if (!info) return anchor;

  const card = (
    <HoverCard
      portal
      placement="bottom"
      align="start"
      width={304}
      disabled={!!origin}
      aria-label={t("外部链接预览 {0}", info.host)}
      className="msg-hover-surface"
      trigger={anchor}
    >
      <LinkDetails info={info} />
    </HoverCard>
  );
  if (inPlan) return card;
  return <>
    {card}
    <Button variant="icon" className="msg-link-trigger" aria-label={t("预览链接 {0}", info.host)}
      aria-haspopup="dialog" data-tip={t("预览")} onClick={event => {
        const trigger = event.currentTarget;
        const box = trigger.getBoundingClientRect();
        setOrigin({
          trigger,
          x: event.detail ? event.clientX : box.left + box.width / 2,
          y: event.detail ? event.clientY : box.top + box.height / 2,
        });
      }}>
      <Icon name="expand" size={14} />
    </Button>
    {origin && <LinkPreview key={key} info={info} origin={origin} onClose={() => setOrigin(undefined)} />}
  </>;
}
