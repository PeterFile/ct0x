import { t } from "../i18n/ui";
import { useId, type ReactNode } from "react";
import { AlertBanner } from "./Alert";
import { EmptyState } from "./EmptyState";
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

export type DataSkeleton = "rows" | "detail" | "usage" | "accounts";

export function Data({ data, error, children, label, empty, retry, loading, skeleton }: {
  data: unknown;
  error?: string;
  children?: ReactNode;
  label?: string;
  empty?: ReactNode;
  retry?: () => void;
  loading?: boolean;
  skeleton?: DataSkeleton;
}) {
  const failureId = useId();
  const showEmpty = data !== undefined && empty !== undefined && empty !== null && empty !== false &&
    !loading && !error && isEmptyData(data);
  return <>
    {error && <AlertBanner variant="danger"
      title={<span id={failureId}>{label && (data === undefined ? t("{0}读取失败：", label) : t("{0}更新失败，显示上次结果：", label))}<span>{error}</span></span>}
      action={retry && {
        label: loading ? t("正在读取…") : t("重新读取{0}", label ?? "").trimEnd(),
        onClick: retry, disabled: loading, describedBy: failureId,
      }} />}
    {data !== undefined ? (
      showEmpty ? (typeof empty === "string" ? <EmptyState variant="no-results" size="sm" title={empty} className="mx-auto py-3" /> : empty) : children
    ) : !error && (skeleton ? <div className="read-skeleton" data-kind={skeleton}>
      <p className="sr-only" role="status">{label ? t("正在读取{0}…", label) : t("正在读取…")}</p>
      <div className="read-skeleton-bars" aria-hidden="true">
        {skeleton === "rows" ? <>
          <span className="read-skeleton-bar" data-size="wide" />
          <span className="read-skeleton-bar" data-size="medium" />
          <span className="read-skeleton-bar" data-size="short" />
        </> : skeleton === "usage" ? <>
          <span className="read-skeleton-bar" data-size="heading" />
          <span className="read-skeleton-bar" data-size="block" />
          <span className="read-skeleton-bar" data-size="wide" />
          <span className="read-skeleton-bar" data-size="medium" />
        </> : skeleton === "accounts" ? <>
          <span className="read-skeleton-bar" data-size="medium" />
          <span className="read-skeleton-bar" data-size="wide" />
          <span className="read-skeleton-bar" data-size="wide" />
        </> : <>
          <span className="read-skeleton-bar" data-size="heading" />
          <span className="read-skeleton-bar" data-size="wide" />
          <span className="read-skeleton-bar" data-size="medium" />
        </>}
      </div>
    </div> : <p role="status">{label ? t("正在读取{0}…", label) : t("正在读取…")}</p>)}
  </>;
}
