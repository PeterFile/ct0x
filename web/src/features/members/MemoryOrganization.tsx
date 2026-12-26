import { useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import type { MemoryAction, MemoryItem } from "../../api/botMemory";
import type { MemoryPreview } from "./useBotDocuments";
import "./memory-organization.css";

const pageSize = 50;

export function useMemoryPage<T>(items: T[]) {
  const [page, setPage] = useState(0);
  const first = useRef<HTMLElement>(null);
  const summary = useRef<HTMLSpanElement>(null);
  const pages = Math.ceil(items.length / pageSize);
  const current = Math.max(0, Math.min(page, pages - 1));
  const start = current * pageSize;

  function move(next: number) {
    first.current?.scrollIntoView?.({ block: "center" });
    summary.current?.focus();
    setPage(next);
  }

  const controls = pages > 1 && <div className="button-row" role="group" aria-label="记忆分页">
    <button type="button" disabled={!current} onClick={() => move(current - 1)}>上一页</button>
    <span role="status" tabIndex={-1} ref={summary}>第 {current + 1} / {pages} 页，共 {items.length} 条</span>
    <button type="button" disabled={current + 1 === pages} onClick={() => move(current + 1)}>下一页</button>
  </div>;
  return { start, first, controls, visible: items.slice(start, start + pageSize) };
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

  return <section className="memory-organization ws-stack" aria-label="整理预览">
    <h4>整理预览</h4>
    <p className="document-purpose">将勾选的记忆移出 MEMORY.md 并归档，可整批撤销。保留审核记录和来源，不会撤销批准。</p>
    <p className="document-purpose">内容、范围和期限都相同的有效记忆，默认保留第一条。过期记忆需手动勾选。</p>
    <div className="page-heading memory-organization-actions">
      {stale && !pending && <p role="alert" className="document-conflict">
        记忆或整理建议已变更，已保留原选择。请取消整理后重新预览。
      </p>}
      <span role="status">已选 {checked.size} 条{page.controls && <span>（所有页）</span>}</span>
      {!pending && <div className="button-row">
        <button type="button" className="button-secondary" ref={cancel} onClick={() => update()}>取消整理</button>
        <button type="button" className="primary" disabled={disabled || stale || !checked.size} onClick={confirm}>确认整理</button>
      </div>}
      {page.controls}
    </div>
    {page.visible.map(({ id, keep_id, reason }, index) => {
      const entry = entries[id];
      const keep = keep_id && entries[keep_id];
      const label = (reason === "duplicate" ? "重复记忆 " : "过期记忆 ") + entry.number;
      return <article className="memory-item" key={id} aria-label={label} ref={index === 0 ? page.first : undefined}>
        <label>
          <input type="checkbox" checked={checked.has(id)} disabled={disabled || stale} onChange={() => toggle(id)} />
          移出{label}
        </label>
        {info(entry.item)}
        {keep && <div className="memory-retained">
          <strong>保留记忆 {keep.number}</strong>
          {info(keep.item, true)}
        </div>}
      </article>;
    })}
  </section>;
}
