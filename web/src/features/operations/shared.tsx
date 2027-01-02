import { errorMessage } from "../../i18n/remote";
import { t } from "../../i18n/ops";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Toast } from "../../ui/Toast";
import type { ExperiencePage, ExperienceShare } from "../chat/ExperienceNotice";
import type { TaskDrafts } from "./task-draft";
import type { TaskProject } from "./TaskRepositoryField";
import type { ApiRequest } from "../../api/client";
import type { SkillDrafts } from "./skill-draft";
import type { ExperienceDrafts } from "./experience-draft";
import type { Decision, ErrorResponse, FileChange, Member, Page, RunChanges, Scope, Task, UnknownAttempt } from "../../api/types";
import { CursorPagination } from "../../ui/Pagination";

type MessageOrigin = { message_id: string } & (
  | { project_id: string; channel_id: string; subarea_id?: string }
  | { direct_chat_id: string }
);

export type { ApiRequest };

export interface PanelContext {
  experiencePage?: ExperiencePage;
  experienceDrafts?: ExperienceDrafts;
  feedbackSlot?: (target: HTMLDivElement | null) => void;
  onShare?: (item: ExperienceShare) => void;
  attemptSubject?: (attempt: UnknownAttempt) => { project?: string; task?: string; actor?: string };
  scope?: Scope;
  projectName?: string;
  archivedScope?: "project" | "channel";
  terminalLocation?: string;
  terminalOffline?: boolean;
  usageConnecting?: boolean;
  onAccountUsage?: (account: string) => void;
  sessionTasks?: ReadonlyMap<string, Task>;
  members: Member[];
  loadingMembers?: boolean;
  focusedTask?: string;
  onTaskVisible?: (id?: string) => void;
  focusedRun?: { id?: string; member: string; name: string; target: "timeline" | "usage" | "reconcile" };
  focusedChange?: { run: RunChanges; file: FileChange; ticket: number };
  onClearFocusedChange?: () => void;
  taskDecisions?: Decision[];
  decisionGroup?: ReactNode;
  receiptGroup?: ReactNode;
  focusedDecision?: string;
  taskDrafts?: TaskDrafts;
  taskProject?: TaskProject;
  skillDrafts?: SkillDrafts;
  taskChannelName?: string;
  messageRevision?: number;
  changesAccessRevision?: number;
  onDiscussTask?: (task: Pick<Task, "id" | "title">) => void;
  taskDraftTarget?: string;
  decisionSummary?: string;
  readOnly?: boolean;
  onDecisionChange?: () => void;
  revision: number;
  request: ApiRequest;
  onMessageJump?: (origin: MessageOrigin) => void;
}

type ApiError = { status?: number; problem?: ErrorResponse["error"] };

export function failure(error: unknown): ApiError {
  return typeof error === "object" && error !== null ? error as ApiError : {};
}

function errorText(error: unknown) {
  const { status, problem } = failure(error);
  if (problem?.message) return errorMessage(problem.message);
  if (status === 412) return t("工作状态或文件已变化。请重新读取后再确认。");
  if (status === 428) return t("请先查看本轮文件修改，再确认是否接受。");
  return t("请求未取得确认，请重试。");
}

export const id = encodeURIComponent;

export function projectPath(scope: Scope) {
  return `/api/v1/projects/${id(scope.project_id)}`;
}

export function channelPath(scope: Scope) {
  return `${projectPath(scope)}/channels/${id(scope.channel_id ?? "")}`;
}

export function query(path: string, values: Record<string, string | undefined>) {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(values)) if (value) params.set(name, value);
  return params.size ? `${path}${path.includes("?") ? "&" : "?"}${params}` : path;
}

export function scopedQuery(path: string, scope?: Scope) {
  return query(path, { project_id: scope?.project_id, channel_id: scope?.channel_id });
}

export function useRead<T>(context: Pick<PanelContext, "request" | "revision">, path?: string, policy: boolean | "onOpen" | "retain" = false) {
  const fresh = policy === true;
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ path: string; revision: number; attempt: number; data: T }>();
  const [error, setError] = useState<{ path: string; revision: number; attempt: number; problem?: ApiError["problem"]; status?: number }>();
  const { request, revision } = context;
  useEffect(() => {
    if (!path) {
      if (policy) {
        setResult(undefined);
        setError(undefined);
      }
      return;
    }
    const controller = new AbortController();
    request<T>(path, { signal: controller.signal }).then(
      data => {
        if (controller.signal.aborted) return;
        setResult({ path, revision, attempt, data });
        setError(undefined);
      },
      cause => {
        if (controller.signal.aborted) return;
        const { status, problem } = failure(cause);
        if (policy !== "retain" || (status && status < 500)) setResult(undefined);
        setError({ path, revision, attempt, problem, status });
      },
    );
    return () => controller.abort();
  }, [path, request, revision, policy, attempt]);
  const failed = error?.path === path && (!fresh || error?.revision === revision) ? error : undefined;
  const settled = failed ?? result;
  const loading = !!path && !(settled?.path === path && settled.revision === revision && settled.attempt === attempt);
  return {
    data: result && result.path === path && (!fresh || result.revision === revision) ? result.data : undefined,
    error: failed && errorText(failed), status: failed?.status, loading,
    retry: () => { if (!loading && path) setAttempt(n => n + 1); },
  };
}

export function usePage<T, Result extends Page<T> = Page<T>>(context: PanelContext, path: string, initialBefore?: string, fresh = false,
  nextLabel = t("下一页"), firstLabel = t("回到第一页"), paginationLabel = t("分页")) {
  type Position = { path: string; cursors: string[]; previous?: { data: Result; before?: string; revision: number } };
  const [page, setPage] = useState<Position>(() => ({ path, cursors: initialBefore ? [initialBefore] : [] }));
  const current: Position = page.path === path ? page : { path, cursors: [] };
  const target = current.cursors.at(-1);
  const currentPath = target ? path + (path.includes("?") ? "&" : "?") + "before=" + id(target) : path;
  const result = useRead<Result>(context, currentPath, fresh);
  const invalid = result.status !== undefined && result.status >= 400 && result.status < 500;
  const previous = current.previous;
  const retain = !result.data && !invalid && previous?.revision === context.revision;
  const visible = retain ? previous.data : result.data;
  const before = retain ? previous.before : target;
  const cursor = result.data?.next_cursor;
  const next = cursor && !current.cursors.includes(cursor) ? cursor : undefined;
  const data = visible && { ...visible, items: visible.items ?? [] };
  useLayoutEffect(() => {
    if (path && path !== page.path) setPage({ path, cursors: [] });
    else if (previous && (invalid || result.data || previous.revision !== context.revision)) {
      setPage({ path, cursors: page.cursors });
    }
  }, [path, page, previous, invalid, result.data, context.revision]);
  function navigate(cursors: string[]) {
    if (result.loading) return;
    setPage({ path, cursors, previous: result.data && { before, revision: context.revision, data: result.data } });
  }
  const first = () => setPage({ path, cursors: [] });
  const firstControl = before && <CursorPagination aria-label={paginationLabel} first={{ label: firstLabel, onClick: first }} />;
  const controls = retain ? <div className="button-row">
    {result.loading ? <span role="status">{target ? t("正在读取下一页…") : t("正在返回第一页…")}</span> :
      <AlertBanner size="sm" variant="danger" className="w-full"
        title={t("{0}读取失败，仍显示原页：{1}", target ? t("下一页") : t("第一页"), result.error)}
        action={{ label: t("重试翻页"), onClick: result.retry }} />}
  </div> : <CursorPagination aria-label={paginationLabel} disabled={result.loading}
    first={before ? { label: firstLabel, onClick: () => navigate([]) } : undefined}
    next={next ? { label: nextLabel, onClick: () => navigate([...current.cursors, next]) } : undefined} />;
  return { ...result, data, error: retain ? undefined : result.error, controls, before, first, firstControl,
    nextFailed: !!(retain && target && result.error) };
}

type CommandOptions = NonNullable<Parameters<ApiRequest>[1]>;
type Receipt<T> = string | ((result: T) => string);
type Notice<T> = { target: string; action: string; receipt: Receipt<T> } &
  Pick<CommandOptions, "terminal" | "signal" | "key" | "accountProvider" | "skillChecksum" | "skillCommit" | "experienceChannel" | "worktreeBranch" | "worktreeOwner" | "syncRepositoryName" | "inspectionTarget" | "confirmReceipt">;

type WriteStatus = {
  id: string;
  path: string;
  target?: string;
  text: string;
  variant: "loading" | "success" | "error";
  hidden?: boolean;
};

export function useWrite(request: ApiRequest, refresh: () => void) {
  const inFlight = useRef(false);
  const sequence = useRef(0);
  const [status, setStatus] = useState<WriteStatus>();
  async function send<T>(
    path: string,
    method: Exclude<CommandOptions["method"], undefined | "GET">,
    body: unknown,
    success: Receipt<T> | Notice<T>,
    onError?: (error: unknown) => void,
  ) {
    if (inFlight.current) return;
    inFlight.current = true;
    const notice = typeof success === "object" ? success : undefined;
    const receipt = typeof success === "object" ? success.receipt : success;
    const operation = { id: String(++sequence.current), path, target: notice?.target };
    setStatus({ ...operation, variant: "loading", text: notice ? t("{0}，等待回执…", notice.action) : t("正在等待服务端回执…") });
    try {
      const result = await request<T>(path, {
        method, body,
        ...(notice?.terminal && { terminal: notice.terminal }),
        ...(notice?.key && { key: notice.key }),
        ...(notice?.signal && { signal: notice.signal }),
        ...(notice?.accountProvider && { accountProvider: notice.accountProvider }),
        ...(notice?.skillChecksum && { skillChecksum: notice.skillChecksum }),
        ...(notice?.skillCommit && { skillCommit: notice.skillCommit }),
        ...(notice?.experienceChannel && { experienceChannel: notice.experienceChannel }),
        ...(notice?.worktreeBranch && { worktreeBranch: notice.worktreeBranch }),
        ...(notice?.worktreeOwner && { worktreeOwner: notice.worktreeOwner }),
        ...(notice?.syncRepositoryName && { syncRepositoryName: notice.syncRepositoryName }),
        ...(notice?.inspectionTarget && { inspectionTarget: notice.inspectionTarget }),
        ...(notice?.confirmReceipt && { confirmReceipt: notice.confirmReceipt }),
      });
      setStatus({ ...operation, variant: "success", text: typeof receipt === "function" ? receipt(result) : receipt });
      refresh();
      return result;
    } catch (error) {
      const reason = errorText(error);
      const unknown = failure(error).status === 0 && !reason.includes("收件箱") && !reason.toLowerCase().includes("inbox");
      const text = notice ? notice.action + " " + reason + (unknown ? t("请在「收件箱」核对原请求。") : "") : reason;
      setStatus({ ...operation, variant: "error", text });
      onError?.(error);
      if (failure(error).status === 412) refresh();
    } finally {
      inFlight.current = false;
    }
  }
  function dismiss() {
    if (!inFlight.current) setStatus(undefined);
  }
  const confirmed = !!status?.text && status.variant === "success";
  const feedback = status?.text ? <Toast key={status.id} className="ops-write"
    items={status.hidden ? [] : [{
      id: status.id, variant: status.variant,
      title: <>{status.target && <span className="ops-write-target">{status.target}</span>}{status.text}</>,
      dismissible: status.variant !== "loading", duration: confirmed ? 6000 : undefined,
    }]}
    onDismiss={id => setStatus(current => current?.id === id ? { ...current, hidden: true } : current)} /> : null;
  return { send, dismiss, path: status?.path, busy: status?.variant === "loading", confirmed, feedback };
}

export type Write = ReturnType<typeof useWrite>;

export function ResourceScope({ context, crossChannel }: { context: PanelContext; crossChannel?: boolean }) {
  const project = context.projectName || t("当前项目");
  const channel = context.taskChannelName ? "#" + context.taskChannelName : t("当前频道");
  const label = project + " " + (crossChannel ? t("跨频道") : context.scope?.channel_id ? t("{0} 可见", channel) : t("项目内可见"));
  const text = useRef<HTMLSpanElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [clipped, setClipped] = useState(false);
  useLayoutEffect(() => {
    if (expanded) return;
    const node = text.current!;
    const measure = () => setClipped(node.scrollHeight > node.clientHeight);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, [label, expanded]);
  return <p className="resource-scope" data-expanded={expanded}>
    <span ref={text}>{label}</span>
    {clipped && <Button type="button" variant="link" aria-expanded={expanded}
      onClick={() => setExpanded(current => !current)}>{expanded ? t("收起范围") : crossChannel ? t("跨频道范围") : t("完整可见范围")}</Button>}
  </p>;
}

export function memberOptions(members: Member[]) {
  return members.filter(member => member.status === "active").map(member => [member.id, member.name || member.id] as const);
}
