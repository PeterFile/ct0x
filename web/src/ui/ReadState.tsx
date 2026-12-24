import type { ReactNode } from "react";
import "./read-state.css";

function isEmptyData(data: unknown): boolean {
  if (data === null) return true;
  if (Array.isArray(data)) return data.length === 0;
  if (typeof data === "object" && "items" in data) {
    const items = (data as { items?: unknown }).items;
    return Array.isArray(items) && items.length === 0;
  }
  return false;
}

export function Data({ data, error, children, label, empty, retry, loading, skeleton }: {
  data: unknown;
  error?: string;
  children?: ReactNode;
  label?: string;
  empty?: ReactNode;
  retry?: () => void;
  loading?: boolean;
  skeleton?: "rows" | "detail";
}) {
  const showEmpty = data !== undefined && empty !== undefined && empty !== null && empty !== false &&
    !loading && !error && isEmptyData(data);
  return <>
    {error && <div role="alert" className="button-row">
      <span>{label && (data === undefined ? `${label}读取失败：` : `${label}更新失败，显示上次结果：`)}<span>{error}</span></span>
      {retry && <button type="button" className="button-link" onClick={retry} disabled={loading}>
        {loading ? "正在读取…" : `重新读取${label ?? ""}`}
      </button>}
    </div>}
    {data !== undefined ? (
      showEmpty ? (typeof empty === "string" ? <p className="ops-empty">{empty}</p> : empty) : children
    ) : !error && (skeleton ? <div className="read-skeleton" data-kind={skeleton}>
      <p className="sr-only" role="status">正在读取{label}…</p>
      <div className="read-skeleton-bars" aria-hidden="true">
        {skeleton === "rows" ? <>
          <span className="read-skeleton-bar" data-size="wide" />
          <span className="read-skeleton-bar" data-size="medium" />
          <span className="read-skeleton-bar" data-size="short" />
        </> : <>
          <span className="read-skeleton-bar" data-size="heading" />
          <span className="read-skeleton-bar" data-size="wide" />
          <span className="read-skeleton-bar" data-size="medium" />
        </>}
      </div>
    </div> : <p role="status">正在读取{label}…</p>)}
  </>;
}
