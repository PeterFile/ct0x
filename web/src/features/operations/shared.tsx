import { useEffect, useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { Icon, type IconName } from "../../Icon";
import { formatDateTime, formatShortDateTime, statusTone } from "../../ui/format";
import type { ExperiencePage, ExperienceShare } from "../chat/ExperienceNotice";
import { PeoplePicker, type Choice, type Person } from "./PeoplePicker";
import type { TaskDrafts } from "./task-draft";
import type { SkillDrafts } from "./skill-draft";
import type { ExperienceDrafts } from "./experience-draft";
import type { Decision, ErrorResponse, Member, Page, Scope, Task, UnknownAttempt } from "../../api/types";

type MessageOrigin = { project_id: string; channel_id: string; subarea_id?: string; message_id: string; workInput?: PanelContext["returnInput"] };

export type ApiRequest = <T>(path: string, options?: {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  key?: string;
  signal?: AbortSignal;
  skillChecksum?: string;
  experienceChannel?: string;
}) => Promise<T>;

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
  sessionTasks?: ReadonlyMap<string, Task>;
  members: Member[];
  loadingMembers?: boolean;
  focusedTask?: string;
  returnInput?: { task: string; input: string; before?: string };
  onTaskVisible?: (id?: string) => void;
  focusedRun?: { id?: string; member: string; name: string; target: "timeline" | "usage" | "reconcile" };
  taskDecisions?: Decision[];
  decisionGroup?: ReactNode;
  receiptGroup?: ReactNode;
  focusedDecision?: string;
  taskDrafts?: TaskDrafts;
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

export function errorText(error: unknown) {
  const { status, problem } = failure(error);
  if (status === 412) return problem?.message || "进程身份或写入证据已变化，未完成对账。请重新读取证据后核对。";
  if (status === 428) return problem?.message || "请核对原生执行变更后再次确认。";
  return problem?.message || "请求未取得确认，请重试。";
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
  return params.size ? `${path}?${params}` : path;
}

export function scopedQuery(path: string, scope?: Scope) {
  return query(path, { project_id: scope?.project_id, channel_id: scope?.channel_id });
}

export function useRead<T>(context: PanelContext, path?: string, policy: boolean | "onOpen" = false) {
  const fresh = policy === true;
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ path: string; revision: number; attempt: number; data: T }>();
  const [error, setError] = useState<{ path: string; revision: number; attempt: number; text: string; status?: number }>();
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
        setResult(undefined);
        setError({ path, revision, attempt, text: errorText(cause), status: failure(cause).status });
      },
    );
    return () => controller.abort();
  }, [path, request, revision, policy, attempt]);
  const failed = error?.path === path && (!fresh || error?.revision === revision) ? error : undefined;
  const settled = failed ?? result;
  const loading = !!path && !(settled?.path === path && settled.revision === revision && settled.attempt === attempt);
  return {
    data: result && result.path === path && (!fresh || result.revision === revision) ? result.data : undefined,
    error: failed?.text, status: failed?.status, loading,
    retry: () => { if (!loading && path) setAttempt(n => n + 1); },
  };
}

export function usePage<T, Result extends Page<T> = Page<T>>(context: PanelContext, path: string, initialBefore?: string, fresh = false,
  nextLabel = "下一页", firstLabel = "回到第一页") {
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
  const controls = retain ? <div className="button-row">
    {result.loading ? <span role="status">{target ? "正在读取下一页…" : "正在返回第一页…"}</span> : <>
      <span role="alert">{target ? "下一页" : "第一页"}读取失败，仍显示原页：{result.error}</span>
      <button type="button" className="button-link" onClick={result.retry}>重试翻页</button>
    </>}
  </div> : next || before ? <div className="button-row">
    {before && <button type="button" disabled={result.loading} onClick={() => navigate([])}>{firstLabel}</button>}
    {next && <button type="button" disabled={result.loading} onClick={() => navigate([...current.cursors, next])}>{nextLabel}</button>}
  </div> : null;
  return { ...result, data, error: retain ? undefined : result.error, controls, before,
    nextFailed: !!(retain && target && result.error), first: () => setPage({ path, cursors: [] }) };
}

type CommandOptions = NonNullable<Parameters<ApiRequest>[1]>;
type Receipt<T> = string | ((result: T) => string);
type Notice<T> = { target: string; action: string; receipt: Receipt<T>; skillChecksum?: string; experienceChannel?: string };

export function useWrite(request: ApiRequest, refresh: () => void) {
  const inFlight = useRef(false);
  const [status, setStatus] = useState<{ path?: string; target?: string; pending?: boolean; text?: string; error?: boolean }>({});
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
    const target = notice?.target;
    setStatus({ path, target, pending: true, text: notice && notice.action + "，等待回执…" });
    try {
      const result = await request<T>(path, {
        method, body,
        ...(notice?.skillChecksum && { skillChecksum: notice.skillChecksum }),
        ...(notice?.experienceChannel && { experienceChannel: notice.experienceChannel }),
      });
      setStatus({ path, target, text: typeof receipt === "function" ? receipt(result) : receipt });
      refresh();
      return result;
    } catch (error) {
      const reason = errorText(error);
      const unknown = failure(error).status === 0 && !reason.includes("写入待确认");
      const text = notice ? notice.action + " · " + reason + (unknown ? "请在「写入待确认」核对原请求。" : "") : reason;
      setStatus({ path, target, error: true, text });
      onError?.(error);
      if (failure(error).status === 412) refresh();
    } finally {
      inFlight.current = false;
    }
  }
  function dismiss() {
    if (!inFlight.current) setStatus({});
  }
  const confirmed = !!status.text && !status.pending && !status.error;
  return { send, dismiss, path: status.path, busy: !!status.pending, confirmed, feedback: status.pending || status.text ?
    <p className="ui-callout" data-tone={status.pending ? undefined : status.error ? "danger" : "success"} role={status.error ? "alert" : "status"}>
      {status.target && <span className="ops-write-target">{status.target}</span>}
      {status.text ?? "正在等待服务端回执…"}
    </p> : null };
}

export type Write = ReturnType<typeof useWrite>;

export function Data({ data, error, children, label, retry, loading }: {
  data: unknown; error?: string; children: ReactNode; label?: string; retry?: () => void; loading?: boolean;
}) {
  return <>
    {error && <div role="alert" className="button-row">
      <span>{label && (data === undefined ? `${label}读取失败：` : `${label}更新失败，显示上次结果：`)}<span>{error}</span></span>
      {retry && <button type="button" className="button-link" onClick={retry} disabled={loading}>
        {loading ? "正在读取…" : `重新读取${label ?? ""}`}
      </button>}
    </div>}
    {data !== undefined ? children : !error && <p role="status">正在读取{label}…</p>}
  </>;
}

export function Submit({ label, busy, tone, primary, className }: {
  label: string; busy: boolean; tone?: "danger" | "danger-solid"; primary?: boolean; className?: string;
}) {
  const classes = [tone, primary && "primary", className].filter(Boolean).join(" ") || undefined;
  return <button type="submit" className={classes} disabled={busy}>{label}</button>;
}

export function Form({ onSubmit, children, readOnly }: { onSubmit: (data: FormData) => unknown; children: ReactNode; readOnly?: boolean }) {
  function handle(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (readOnly) return;
    void onSubmit(new FormData(event.currentTarget));
  }
  return <form onSubmit={handle}>{readOnly === undefined ? children :
    <fieldset className="ops-fields" disabled={readOnly}>{children}</fieldset>}</form>;
}

export function ResourceScope({ context, crossChannel }: { context: PanelContext; crossChannel?: boolean }) {
  const project = context.projectName || "当前项目";
  const channel = context.taskChannelName ? "#" + context.taskChannelName : "当前频道";
  const label = project + " · " + (crossChannel ? "跨频道" : context.scope?.channel_id ? channel + " 可见" : "项目内可见");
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
    {clipped && <button type="button" className="button-link" aria-expanded={expanded}
      onClick={() => setExpanded(current => !current)}>{expanded ? "收起范围" : crossChannel ? "跨频道范围" : "完整可见范围"}</button>}
  </p>;
}

export const value = (data: FormData, name: string) => String(data.get(name) ?? "").trim();
export const optional = (data: FormData, name: string) => value(data, name) || undefined;

export function Search({ scope, label, action, keyword, onSearch, showScope = true }: {
  scope: string; label: string; action: string; keyword: string; onSearch: (keyword: string) => void; showScope?: boolean;
}) {
  const field = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const [draft, setDraft] = useState(keyword);
  useEffect(() => setDraft(keyword), [keyword]);

  function submit(next: string) {
    setDraft(next);
    onSearch(next);
    field.current?.focus({ preventScroll: true });
  }

  return <form className="ops-search" role="search" aria-label={scope} onSubmit={event => {
    event.preventDefault();
    if (!composing.current) submit(draft.trim());
  }}>
    {showScope && <span>{scope}</span>}
    <div>
      <input type="search" ref={field} aria-label={label} placeholder={label} name="q" value={draft}
        onChange={event => setDraft(event.currentTarget.value)}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        onKeyDown={event => {
          if (composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
          if (event.key === "Escape" && (draft || keyword)) {
            event.preventDefault();
            event.stopPropagation();
            submit("");
          }
        }} />
      {(draft || keyword) && <button type="button" className="icon-button" aria-label={`清除${scope}搜索`}
        onClick={() => submit("")}><Icon name="close" size={14} /></button>}
      <button type="submit" className="icon-button" aria-label={action}><Icon name="search" size={16} /></button>
    </div>
  </form>;
}

export function Field({ label, name, initial, required, multiline, disabled }: {
  label: string; name: string; initial?: string; required?: boolean; multiline?: boolean; disabled?: boolean;
}) {
  return <label>{label}{multiline ?
    <textarea name={name} defaultValue={initial} required={required} disabled={disabled} /> :
    <input name={name} defaultValue={initial} required={required} disabled={disabled} />
  }</label>;
}

export function Select(props: {
  label: string; name: string; options: readonly Choice[]; people?: readonly Person[]; initial?: string; placeholder?: string; required?: boolean;
  emptyLabel?: string;
  selected?: string; onChange?: (value: string) => void;
}) {
  if (props.people) return <PeoplePicker {...props} people={props.people} />;
  const { label, name, options, initial, placeholder, required, selected, onChange } = props;
  return <label>{label}<select name={name} required={required} value={selected}
    defaultValue={selected === undefined ? initial ?? (placeholder ? "" : undefined) : undefined}
    onChange={onChange && (event => onChange(event.currentTarget.value))}>
    {placeholder && <option value="">{placeholder}</option>}
    {options.map(([key, title]) => <option key={key} value={key}>{title}</option>)}
  </select></label>;
}

export function memberOptions(members: Member[]) {
  return members.filter(member => member.status === "active").map(member => [member.id, member.name || member.id] as const);
}

export function Check({ name, label, initial, required }: {
  name: string; label: string; initial?: boolean; required?: boolean;
}) {
  return <label className="ops-check"><input type="checkbox" name={name} defaultChecked={initial} required={required} />{label}</label>;
}

type FactRows = ReadonlyArray<readonly [string, ReactNode]>;

function factList(rows: FactRows, technical = false) {
  const visible = rows.filter(([, item]) => item != null && typeof item !== "boolean" &&
    (typeof item !== "string" || item.trim().length > 0) && (!Array.isArray(item) || item.length > 0));
  if (!visible.length) return null;
  return <dl className="ops-facts">{visible.map(([label, item]) =>
    <div key={label}><dt>{label}</dt><dd>
      {technical && (typeof item === "string" || typeof item === "number") ? <code>{item}</code> : item}
    </dd></div>)}</dl>;
}

export function Facts({ rows }: { rows: FactRows }) {
  return factList(rows);
}

export const badgeTone = statusTone;

export function timestamp(iso?: string | null, empty = "未检测"): ReactNode | undefined {
  if (!iso) return undefined;
  const parsed = Date.parse(iso);
  if (Number.isFinite(parsed) && new Date(parsed).getUTCFullYear() <= 1) {
    return <span className="muted">{empty}</span>;
  }
  return <time dateTime={iso} title={iso}>{formatDateTime(iso, empty)}</time>;
}

export function TechnicalFacts({ rows, label = "查看技术标识", description }: { rows: FactRows; label?: string; description?: string }) {
  const list = factList(rows, true);
  return list && <details className="technical-facts"><summary aria-description={description}>{label}</summary>
    {list}
  </details>;
}

export function RecordTime({ at }: { at: string }) {
  const date = new Date(at);
  if (!at || !(date.getUTCFullYear() > 1)) return <span>时间未检测</span>;
  const stamp = formatDateTime(at) + " · " + at;
  return <button type="button" className="button-link" aria-label={`记录于 ${stamp}`} data-tip={stamp} data-tip-on-click>
    <time dateTime={at}>{formatShortDateTime(at)}</time>
  </button>;
}

export function RecordView({ listLabel, toolbar, detailLabel, createLabel, createStatus, showCreateLabel, createDisabled, selected, onSelect, list, children }: {
  showCreateLabel?: boolean;
  createDisabled?: boolean;
  createStatus?: string;
  listLabel: string; toolbar?: ReactNode; detailLabel: string; createLabel?: string; selected?: string | null;
  onSelect: (value?: string | null) => void; list: ReactNode; children: ReactNode;
}) {
  const listRef = useRef<HTMLElement>(null);
  const detailRef = useRef<HTMLElement>(null);
  const previous = useRef(selected);
  const trigger = useRef<HTMLButtonElement>(null);
  const create = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    if (previous.current === selected) return;
    const fromDraft = previous.current === null;
    previous.current = selected;
    const fallback = (fromDraft && !create.current?.disabled && create.current) ||
      listRef.current?.querySelector<HTMLInputElement>('input[type="search"]:enabled') || listRef.current;
    const target = selected !== undefined ? detailRef.current : trigger.current?.isConnected && !trigger.current.disabled ? trigger.current : fallback;
    target?.focus({ preventScroll: true });
    target?.scrollIntoView?.({ block: selected !== undefined ? "start" : "nearest" });
  }, [selected]);
  return <div className="ops-split" data-selected={selected !== undefined}>
    <section className="ops-index" aria-label={listLabel} tabIndex={-1} ref={listRef}
      onClickCapture={event => {
        const button = (event.target as Element).closest("button");
        if (!button?.closest(".ops-index > .button-row")) trigger.current = button;
      }}>
      {(toolbar !== false || createLabel) && <div className="page-heading">
        {toolbar ?? <h3>{listLabel}</h3>}
        {createLabel && (toolbar && !showCreateLabel ? <button ref={create} type="button" className="icon-button" aria-label={createLabel} data-tip={createLabel} disabled={createDisabled} onClick={() => onSelect(null)}>
          <Icon name="plus" size={16} />
        </button> : <button ref={create} type="button" className="primary" disabled={createDisabled} onClick={() => onSelect(null)}>
          <Icon name="plus" size={16} /> {createLabel}
        </button>)}
      </div>}
      {list}
    </section>
    {selected !== undefined && <section className="ops-detail" aria-label={detailLabel} tabIndex={-1} ref={detailRef}>
      <button type="button" className="ops-return" onClick={() => onSelect(undefined)}>
        <Icon name="back" size={16} /> 返回{listLabel}
      </button>
      <button type="button" className="ops-collapse button-ghost" onClick={() => onSelect(undefined)}>
        <Icon name="back" size={14} />{selected === null ? "退出新建" : "收起详情"}
      </button>
      {selected === null && <h3>{createLabel}{createStatus && <small> · {createStatus}</small>}</h3>}
      {children}
    </section>}
  </div>;
}

export function PickList<T extends { id: string }>({ items, selected, menuOpenId, itemLabel, onPick, onContextMenu, onKeyDown, render, empty, icon }: {
  items: T[];
  selected?: string | null;
  menuOpenId?: string | null;
  itemLabel?: (item: T) => string;
  onPick: (item: T) => void;
  onContextMenu?: (item: T, event: MouseEvent<HTMLButtonElement>) => void;
  onKeyDown?: (item: T, event: KeyboardEvent<HTMLButtonElement>) => void;
  render: (item: T) => ReactNode;
  empty: string;
  icon?: IconName;
}) {
  return items.length ? <ul className="ops-pick">
    {items.map(item => <li key={item.id}><button type="button" aria-pressed={selected === item.id}
      aria-label={itemLabel?.(item)} data-menu-open={menuOpenId === item.id || undefined}
      onClick={() => onPick(item)}
      onContextMenu={onContextMenu && (event => onContextMenu(item, event))}
      onKeyDown={onKeyDown && (event => onKeyDown(item, event))}>
      {icon && <Icon name={icon} />}
      <span>{render(item)}</span>
      <Icon name="back" size={16} />
    </button></li>)}
  </ul> : <p className="ops-empty">{icon && <Icon name={icon} size={30} />}{empty}</p>;
}
