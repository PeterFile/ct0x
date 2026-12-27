import { useLayoutEffect, useRef, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { Icon, type IconName } from "../Icon";
import { EmptyState } from "./EmptyState";
import { Accordion } from "./Accordion";
import { formatDateTime, formatShortDateTime } from "./format";

export type FactRows = ReadonlyArray<readonly [string, ReactNode]>;

const clockTime = new Intl.DateTimeFormat("zh-CN", {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
});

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

export function TechnicalFacts({ rows, label = "查看技术标识", description }: { rows: FactRows; label?: string; description?: string }) {
  const list = factList(rows, true);
  return list && <Accordion className="technical-facts" items={[{ id: "facts", label, description, content: list }]} />;
}

export function TimeHint({
  at,
  short,
  sameDayAs,
  label,
  className,
  empty = "未检测",
  invalid = "无效时间",
  fallbackAsText = false,
}: {
  at?: string | null;
  short?: boolean;
  sameDayAs?: string;
  label?: string;
  className?: string;
  empty?: string;
  invalid?: string;
  fallbackAsText?: boolean;
}) {
  if (!at) return <span>{empty}</span>;
  const date = new Date(at);
  const time = date.getTime();
  const valid = Number.isFinite(time) && date.getUTCFullYear() > 1;
  if (!valid) {
    if (fallbackAsText) return <span>{empty}</span>;
    const text = Number.isFinite(time) ? empty : invalid;
    return <button type="button" className={className ? `button-link ${className}` : "button-link"}
      aria-label={label ? `${label} ${text}` : text} aria-description={at} data-tip={at} data-tip-on-click>
      {text}
    </button>;
  }
  const clock = !!sameDayAs && new Date(sameDayAs).toDateString() === date.toDateString();
  const full = formatDateTime(at);
  const display = short ? formatShortDateTime(at) : clock ? clockTime.format(date) : full;
  const tip = short || clock ? `${full} ${at}` : at;
  return <button type="button" className={className ? `button-link ${className}` : "button-link"}
    aria-label={label ? `${label} ${full}` : full} aria-description={tip} data-tip={tip} data-tip-on-click>
    <time dateTime={at}>{display}</time>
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
        {createLabel && (toolbar && !showCreateLabel ? <button ref={create} type="button" className="icon-button" aria-label={createLabel} data-tip="新建" disabled={createDisabled} onClick={() => onSelect(null)}>
          <Icon name="plus" size={16} />
        </button> : <button ref={create} type="button" className={selected === null ? "button-secondary" : "primary"} disabled={createDisabled} onClick={() => onSelect(null)}>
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
      {selected === null && <h3>{createLabel}{createStatus && <small> {createStatus}</small>}</h3>}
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
  </ul> : <EmptyState compact announce={false} variant="no-results" title={empty}
    align={icon ? "center" : "start"} icon={icon && <Icon name={icon} size={30} />} />;
}
