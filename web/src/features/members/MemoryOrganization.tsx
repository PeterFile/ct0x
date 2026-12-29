import { t } from "../../i18n/members";
import { useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import type { MemoryAction, MemoryItem } from "../../api/botMemory";
import { Button } from "../../ui/Button";
import { updateCatalog } from "./catalogLink";
import { viewParams } from "../../viewLink";
import { Pagination } from "../../ui/Pagination";
import type { MemoryPreview } from "./useBotDocuments";
import "./memory-organization.css";

const pageSize = 50;

export function useMemoryPage<T>(items: T[], linked = false) {
  const [page, setPage] = useState(() => {
    const value = linked ? Number(viewParams().get("memoryPage")) : 0;
    return Number.isSafeInteger(value) && value > 0 ? value - 1 : 0;
  });
  const first = useRef<HTMLElement>(null);
  const summary = useRef<HTMLSpanElement>(null);
  const pages = Math.ceil(items.length / pageSize);
  const current = Math.max(0, Math.min(page, pages - 1));
  const start = current * pageSize;

  function select(next: number) {
    if (linked) updateCatalog("bots", { memoryPage: next > 1 ? String(next) : undefined });
    setPage(next - 1);
  }

  function move(next: number) {
    first.current?.scrollIntoView?.({ block: "center" });
    summary.current?.focus();
    select(next);
  }

  const controls = pages > 1 && <Pagination variant="compact" aria-label={t("记忆分页")} total={items.length}
    page={current + 1} pageSize={pageSize} onPageChange={move}
    compactSummary={<span role="status" tabIndex={-1} ref={summary}>{t("第 {0} / {1} 页，共 {2} 条", current + 1, pages, items.length)}</span>} />;
  return { start, first, controls, visible: items.slice(start, start + pageSize), reset: () => select(1) };
}

type Props = {
  preview: MemoryPreview;
  disabled: boolean;
  pending: boolean;
  cancel: RefObject<HTMLButtonElement | null>;
  update: (preview?: MemoryPreview) => void;
  save: (action: MemoryAction) => void;
  info: (item: MemoryItem, retained?: boolean) => ReactNode;
};

export function MemoryOrganization({ preview, disabled, pending, cancel, update, save, info }: Props) {
  const { base, checked, stale } = preview;
  const entries = useMemo(() => Object.fromEntries(base.items.map((item, index) =>
    [item.id, { item, number: index + 1 }] as const)), [base.items]);
  const suggestions = base.organization ?? [];
  const page = useMemoryPage(suggestions);

  function toggle(id: string) {
    const next = new Set(checked);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    update({ base, checked: next });
  }

  function confirm() {
    const selections = suggestions.filter(item => checked.has(item.id));
    if (!disabled && !stale && selections.length) save({ action: "organize", base_revision: base.revision, selections });
  }

  return <section className="memory-organization ws-stack" aria-label={t("整理预览")}>
    <h4>{t("整理预览")}</h4>
    <p className="document-purpose">{t("将勾选的记忆移出 MEMORY.md 并归档，可整批撤销。保留审核记录和来源，不会撤销批准。")}</p>
    <p className="document-purpose">{t("内容、范围和期限都相同的有效记忆，默认保留第一条。过期记忆需手动勾选。")}</p>
    <div className="page-heading memory-organization-actions">
      {stale && !pending && <p role="alert" className="document-conflict">
        {t("记忆或整理建议已变更，已保留原选择。请取消整理后重新预览。")}
      </p>}
      <span role="status">{t("已选 {0} 条", checked.size)}{page.controls && <span>{t("（所有页）")}</span>}</span>
      {!pending && <div className="button-row">
        <Button type="button" variant="secondary" ref={cancel} onClick={() => update()}>{t("取消整理")}</Button>
        <Button type="button" variant="primary" disabled={disabled || stale || !checked.size} onClick={confirm}>{t("确认整理")}</Button>
      </div>}
      {page.controls}
    </div>
    {page.visible.map(({ id, keep_id, reason }, index) => {
      const entry = entries[id];
      const keep = keep_id && entries[keep_id];
      const label = t(reason === "duplicate" ? "重复记忆 {0}" : "过期记忆 {0}", entry.number);
      return <article className="memory-item" key={id} aria-label={label} ref={index === 0 ? page.first : undefined}>
        <label>
          <input type="checkbox" checked={checked.has(id)} disabled={disabled || stale} onChange={() => toggle(id)} />
          {t("移出{0}", label)}
        </label>
        {info(entry.item)}
        {keep && <div className="memory-retained">
          <strong>{t("保留记忆 {0}", keep.number)}</strong>
          {info(keep.item, true)}
        </div>}
      </article>;
    })}
  </section>;
}
