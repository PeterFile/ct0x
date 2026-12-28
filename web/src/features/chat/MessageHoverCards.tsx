import { isValidElement, type ReactElement, type ReactNode } from "react";
import type { Member, MessageReference, Task } from "../../api/types";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { Badge } from "../../ui/Badge";
import { HoverCard } from "../../ui/HoverCard";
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
      mismatchWarning = `显示域名（${shown.host}）与实际目标域名不一致`;
    } else if (candidate.explicitScheme && normalizeComparableUrl(shown) !== normalizeComparableUrl(parsed)) {
      mismatchWarning = "显示链接与实际目标地址不一致";
    } else if (!candidate.explicitScheme) {
      const shownPath = shown.pathname === "/" && !shown.search && !shown.hash ? "" : `${shown.pathname}${shown.search}${shown.hash}`;
      const targetPath = parsed.pathname === "/" && !parsed.search && !parsed.hash ? "" : `${parsed.pathname}${parsed.search}${parsed.hash}`;
      if (shownPath && shownPath !== targetPath) {
        mismatchWarning = "显示路径与实际目标地址不一致";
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

function MemberPreviewBody({ member, displayName }: { member: Member; displayName: string }) {
  const { actions, fallback } = useMemberActivity();
  const active = member.status === "active";
  const action = active ? actions.get(member.id) ?? fallback : undefined;
  const tone = action ? statusTone(action.mood === "question" ? "waiting" : action.mood) : "neutral";
  const metaParts = [
    member.provider_id,
    member.model,
    member.lifecycle === "temporary" ? "临时成员" : "",
  ].filter(Boolean);

  return (
    <div className="msg-hover-card">
      <div className="msg-hover-head">
        <Avatar id={member.id} size={32} mood={active ? action?.mood : undefined} />
        <div className="msg-hover-title-group">
          <div className="msg-hover-title-row">
            <MemberName id={member.id} tinted>{displayName}</MemberName>
            <Badge size="sm" data-tone={active ? (tone === "neutral" ? undefined : tone) : undefined}>
              {active ? action?.label ?? "空闲" : "已退出"}
            </Badge>
          </div>
          {member.role && <p className="msg-hover-desc">{member.role}</p>}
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
    </div>
  );
}

export function MemberHoverCard({
  member,
  displayName,
  trigger,
}: {
  member: Member;
  displayName: string;
  trigger: ReactElement<React.HTMLAttributes<HTMLElement>>;
}) {
  return (
    <HoverCard
      portal
      placement="bottom"
      align="start"
      width={272}
      aria-label={`成员预览 ${displayName}`}
      className="msg-hover-surface"
      trigger={trigger}
    >
      <MemberPreviewBody member={member} displayName={displayName} />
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
  const title = task?.title ?? reference?.title ?? "任务";
  const state = task ? taskStatusState(task) : undefined;
  const summary = task?.description?.trim() || task?.preview?.excerpt?.trim() || "";
  const ownerEntry = task?.assignee_member_id ? names?.get(task.assignee_member_id) : undefined;
  const assignee = task
    ? !task.assignee_member_id
      ? "待分派"
      : !ownerEntry
        ? "负责人不可用"
        : ownerEntry.active
          ? ownerEntry.recipient
          : `${ownerEntry.recipient}（已退出）`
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
        {assignee && <span>负责人 {assignee}</span>}
        {revision !== undefined && <span>版本 r{revision}</span>}
        {!task && <span>已引用任务</span>}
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
  const title = task?.title ?? reference?.title ?? "任务";
  return (
    <HoverCard
      portal
      placement="bottom"
      align="start"
      width={296}
      aria-label={`任务预览 ${title}`}
      className="msg-hover-surface"
      trigger={trigger}
    >
      <TaskPreviewBody task={task} reference={reference} names={names} />
    </HoverCard>
  );
}

export function LinkHoverCard({
  href,
  children,
}: {
  href: string;
  children: ReactNode;
}) {
  const visibleText = extractNodeText(children);
  const info = analyzeExternalLink(href, visibleText);
  const anchor = <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>;
  if (!info) return anchor;

  return (
    <HoverCard
      portal
      placement="bottom"
      align="start"
      width={304}
      aria-label={`外部链接预览 ${info.host}`}
      className="msg-hover-surface"
      trigger={anchor}
    >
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
        <code className="msg-hover-url">{info.path}</code>
        {info.mismatchWarning && (
          <p className="msg-hover-warning" role="note">
            <Icon name="alertTriangle" size={14} />
            <span>{info.mismatchWarning}</span>
          </p>
        )}
        {info.insecure && (
          <p className="msg-hover-note">未加密连接（http）</p>
        )}
      </div>
    </HoverCard>
  );
}
