import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import type { ArtifactRef, Decision, ErrorResponse, Member, Page, Scope, Thread } from "../../api/types";

type MessageOrigin = { project_id: string; channel_id: string; message_id: string };

export type ApiRequest = <T>(path: string, options?: {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  key?: string;
  signal?: AbortSignal;
}) => Promise<T>;

export interface PanelContext {
  scope?: Scope;
  terminalLocation?: string;
  members: Member[];
  threads?: Thread[];
  threadError?: string;
  focusedDecision?: string;
  policyPreviewTicket?: number;
  previewDecision?: Decision;
  onDecisionChange?: () => void;
  revision: number;
  request: ApiRequest;
  onMessageJump?: (origin: MessageOrigin) => void;
  onAttachToChat?: (markdown: string) => void;
}

type ApiError = { status?: number; problem?: ErrorResponse["error"] };

export function failure(error: unknown): ApiError {
  return typeof error === "object" && error !== null ? error as ApiError : {};
}

export function errorText(error: unknown) {
  const { status, problem } = failure(error);
  if (status === 412) return problem?.message || "进程身份或写入证据已变化，未完成对账。请重新读取证据后核对。";
  if (status === 428) return "存在未决写入，请核对每项磁盘状态后再次确认。";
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
  return query(path, { project_id: scope?.project_id, channel_id: scope?.channel_id, thread_id: scope?.thread_id });
}

export function useRead<T>(context: PanelContext, path?: string) {
  const [result, setResult] = useState<{ path: string; data: T }>();
  const [error, setError] = useState<{ path: string; text: string }>();
  const { request, revision } = context;
  useEffect(() => {
    if (!path) return;
    const controller = new AbortController();
    request<T>(path, { signal: controller.signal }).then(
      data => {
        if (controller.signal.aborted) return;
        setResult({ path, data });
        setError(undefined);
      },
      cause => {
        if (controller.signal.aborted) return;
        setResult(previous => previous?.path === path ? undefined : previous);
        setError({ path, text: errorText(cause) });
      },
    );
    return () => controller.abort();
  }, [path, request, revision]);
  return { data: result?.path === path ? result?.data : undefined, error: error?.path === path ? error?.text : undefined };
}

export function usePage<T, Result extends Page<T> = Page<T>>(context: PanelContext, path: string) {
  const [page, setPage] = useState<{ path: string; before: string }>();
  const before = page?.path === path ? page.before : undefined;
  const currentPath = before ? path + (path.includes("?") ? "&" : "?") + "before=" + id(before) : path;
  const result = useRead<Result>(context, currentPath);
  const cursor = result.data?.next_cursor !== before ? result.data?.next_cursor : undefined;
  const data = result.data && { ...result.data, items: result.data.items ?? [] };
  const controls = cursor || currentPath !== path ? (
    <div className="button-row">
      {currentPath !== path && <button type="button" onClick={() => setPage(undefined)}>回到第一页</button>}
      {cursor && <button type="button" onClick={() => setPage({ path, before: cursor })}>下一页</button>}
    </div>
  ) : null;
  return { data, error: result.error, controls };
}

type CommandOptions = NonNullable<Parameters<ApiRequest>[1]>;

export function useWrite(request: ApiRequest, refresh: () => void) {
  const inFlight = useRef(false);
  const [status, setStatus] = useState<{ pending?: boolean; text?: string; error?: boolean }>({});
  async function send<T>(
    path: string,
    method: Exclude<CommandOptions["method"], undefined | "GET">,
    body: unknown,
    success: string | ((result: T) => string),
    onError?: (error: unknown) => void,
  ) {
    if (inFlight.current) return;
    inFlight.current = true;
    setStatus({ pending: true });
    try {
      const result = await request<T>(path, { method, body });
      setStatus({ text: typeof success === "function" ? success(result) : success });
      refresh();
      return result;
    } catch (error) {
      setStatus({ error: true, text: errorText(error) });
      onError?.(error);
      if (failure(error).status === 412) refresh();
    } finally {
      inFlight.current = false;
    }
  }
  return { send, busy: !!status.pending, feedback: status.text ?
    <p role={status.error ? "alert" : "status"}>{status.text}</p> : status.pending ?
    <p role="status">正在等待服务端回执…</p> : null };
}

export type Write = ReturnType<typeof useWrite>;

export function Data({ data, error, children }: { data: unknown; error?: string; children: ReactNode }) {
  return <>
    {error && <p role="alert">{error}</p>}
    {data !== undefined ? children : !error && <p role="status">正在读取…</p>}
  </>;
}

export function Submit({ label, busy }: { label: string; busy: boolean }) {
  return <button type="submit" disabled={busy}>{label}</button>;
}

export function Form({ onSubmit, children }: { onSubmit: (data: FormData) => unknown; children: ReactNode }) {
  function handle(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void onSubmit(new FormData(event.currentTarget));
  }
  return <form onSubmit={handle}>{children}</form>;
}

export const value = (data: FormData, name: string) => String(data.get(name) ?? "").trim();
export const optional = (data: FormData, name: string) => value(data, name) || undefined;

export function Field({ label, name, initial, required, multiline, disabled }: {
  label: string; name: string; initial?: string; required?: boolean; multiline?: boolean; disabled?: boolean;
}) {
  return <label>{label}{multiline ?
    <textarea name={name} defaultValue={initial} required={required} disabled={disabled} /> :
    <input name={name} defaultValue={initial} required={required} disabled={disabled} />
  }</label>;
}

export function Select({ label, name, options, initial, placeholder, required, selected, onChange }: {
  label: string; name: string; options: ReadonlyArray<readonly [string, string]>; initial?: string; placeholder?: string; required?: boolean;
  selected?: string; onChange?: (value: string) => void;
}) {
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

export function Facts({ rows }: { rows: ReadonlyArray<readonly [string, ReactNode]> }) {
  return <dl className="ops-facts">{rows.filter(([, item]) => item !== undefined && item !== null && item !== "").map(([label, item]) =>
    <div key={label}><dt>{label}</dt><dd>{item}</dd></div>)}</dl>;
}

export function TechnicalFacts({ rows }: Parameters<typeof Facts>[0]) {
  return <details className="technical-facts"><summary>查看技术标识</summary><Facts rows={rows} /></details>;
}

export function PickList<T extends { id: string }>({ items, selected, onPick, render, empty }: {
  items: T[]; selected?: string; onPick: (item: T) => void; render: (item: T) => ReactNode; empty: string;
}) {
  return items.length ? <ul className="ops-pick">
    {items.map(item => <li key={item.id}><button type="button" aria-pressed={selected === item.id} onClick={() => onPick(item)}>
      {render(item)}
    </button></li>)}
  </ul> : <p>{empty}</p>;
}

export function artifactRef(data: FormData): ArtifactRef | undefined {
  const artifact_id = value(data, "artifact_id");
  const version_id = value(data, "version_id");
  return artifact_id && version_id ? { artifact_id, version_id } : undefined;
}
