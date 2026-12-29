import { t } from "../i18n/ui";
import { useId, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { ArrowDown, ArrowUp, Check, Minus, Search } from "lucide-react";
import { Pagination, pageTotal } from "./Pagination";
import { TableScroll } from "./TableScroll";
import { useReduce } from "./useReduce";
import "./data-table.css";

export type DataTableColumn<T> = {
  key: string;
  header: ReactNode;
  cell: (row: T) => ReactNode;
  rowHeader?: boolean;
  width?: CSSProperties["width"];
  align?: "left" | "center" | "right";
  compare?: (left: T, right: T) => number;
};

export type DataTableSort = {
  column: string;
  direction: "ascending" | "descending";
};

type Selection<T> = {
  label: (row: T) => string;
  disabled?: (row: T) => boolean;
  actions?: ReactNode;
} & (
  | { mode: "single"; selected: string | null; onChange: (selected: string | null) => void }
  | { mode: "multiple"; selected: ReadonlySet<string>; onChange: (selected: Set<string>) => void }
);

export type DataTableProps<T> = {
  id?: string;
  "aria-label"?: string;
  "aria-labelledby"?: string;
  rows: readonly T[];
  rowKey: (row: T) => string;
  columns: readonly DataTableColumn<T>[];
  actions?: ReactNode;
  rowActions?: (row: T) => ReactNode;
  empty?: ReactNode;
  minWidth?: CSSProperties["minWidth"];
  search?: {
    placeholder?: string;
    value: string;
    onChange: (query: string) => void;
    matches: (row: T, query: string) => boolean;
  };
  sort?: { value?: DataTableSort; onChange: (sort: DataTableSort) => void };
  selection?: Selection<T>;
  pagination?: {
    page: number;
    pageSize: number;
    onPageChange: (page: number) => void;
    itemLabel?: string;
  };
};

function RowSelector({ name, label, checked, mixed = false, disabled, onChange }: {
  name?: string;
  label: string;
  checked: boolean;
  mixed?: boolean;
  disabled?: boolean;
  onChange: () => void;
}) {
  const Mark = mixed ? Minus : Check;
  return <label className="ui-kit ui-field ui-table-selector">
    <input type={name ? "radio" : "checkbox"} name={name} aria-label={label} disabled={disabled}
      ref={input => { if (input) input.indeterminate = mixed; }} checked={checked} onChange={onChange} />
    {(mixed || checked) && <Mark aria-hidden size={12} strokeWidth={2.5} />}
  </label>;
}

function updateChecks<T>(selection: Extract<Selection<T>, { mode: "multiple" }>, keys: string[], remove: boolean) {
  const next = new Set(selection.selected);
  for (const key of keys) {
    if (remove) next.delete(key);
    else next.add(key);
  }
  selection.onChange(next);
}

export function DataTable<T>({ id, "aria-label": label, "aria-labelledby": labelledBy, rows, rowKey, columns,
  actions, rowActions, empty = t("暂无数据"), minWidth, search, sort, selection, pagination }: DataTableProps<T>) {
  const table = useRef<HTMLTableElement>(null);
  const radioName = useId();
  const reduce = useReduce();
  const [draft, setDraft] = useState<string>();
  const query = search?.value.trim();
  const matches = search?.matches;
  const order = sort?.value;
  const compare = columns.find(column => column.key === order?.column)?.compare;
  const filtered = useMemo(() => {
    const result = matches && query ? rows.filter(row => matches(row, query)) : rows;
    if (!compare) return result;
    const sign = order?.direction === "descending" ? -1 : 1;
    return [...result].sort((a, b) => sign * compare(a, b));
  }, [rows, matches, query, compare, order?.direction]);

  const size = Math.max(1, pagination?.pageSize ?? filtered.length);
  const page = Math.max(1, Math.min(pagination?.page ?? 1, Math.ceil(filtered.length / size)));
  const start = (page - 1) * size;
  const visible = pagination ? filtered.slice(start, start + size) : filtered;
  const multiple = selection?.mode === "multiple" ? selection : undefined;
  const selectable = multiple ? visible.filter(row => !multiple.disabled?.(row)).map(rowKey) : [];
  const checked = selectable.filter(key => multiple?.selected.has(key)).length;
  const all = selectable.length > 0 && checked === selectable.length;
  const count = selection?.mode === "single" ? Number(selection.selected !== null) : multiple?.selected.size ?? 0;

  useLayoutEffect(() => {
    const entries = table.current?.tBodies[0].rows;
    if (!entries) return;
    for (let index = 0; index < entries.length; index++) {
      const row = entries[index];
      row.classList.add("ui-table-initial");
      row.style.animationDelay = `${Math.min(index, 4) * 25}ms`;
    }
  }, []);

  function clear() {
    table.current?.querySelector<HTMLInputElement>("input:enabled")?.focus();
    if (selection?.mode === "single") selection.onChange(null);
    else selection?.onChange(new Set());
  }

  function changeQuery(value: string) {
    if (!search || value === search.value) return;
    search.onChange(value);
    if (pagination && pagination.page !== 1) pagination.onPageChange(1);
  }

  function changeSort(column: string) {
    const descending = order?.column === column && order.direction === "ascending";
    sort?.onChange({ column, direction: descending ? "descending" : "ascending" });
    if (pagination && pagination.page !== 1) pagination.onPageChange(1);
  }

  return <div className="ui-kit ui-data-table" data-reduced={reduce || undefined}>
    {(search || actions || count > 0) && <div className="ui-table-toolbar">
      {count > 0 ? <>
        <span role="status">{t("已选 {0} 项", count)}</span>
        <button type="button" className="ui-table-clear" onClick={clear}>{t("取消选择")}</button>
      </> : search && <div className="ui-kit ui-field ui-table-search">
        <Search size={16} aria-hidden />
        <input type="search" aria-label={search.placeholder ?? t("搜索")} placeholder={search.placeholder ?? t("搜索")}
          value={draft ?? search.value} onCompositionStart={event => setDraft(event.currentTarget.value)}
          onCompositionEnd={event => { setDraft(undefined); changeQuery(event.currentTarget.value); }}
          onChange={event => {
            if (draft === undefined) changeQuery(event.currentTarget.value);
            else setDraft(event.currentTarget.value);
          }} />
      </div>}
      <div className="ui-table-actions">{count ? selection?.actions : actions}</div>
    </div>}
    <TableScroll className="ui-table-scroll">
      <div style={pagination ? { minHeight: `calc(40px + ${Math.min(rows.length, size)} * var(--table-row-height))` } : undefined}>
        <table id={id} ref={table} aria-label={label} aria-labelledby={labelledBy} style={{ minWidth, tableLayout: columns.some(column => column.width) ? "fixed" : "auto" }}>
          <colgroup>
            {selection && <col className="ui-table-check-column" />}
            {columns.map(column => <col key={column.key} style={{ width: column.width }} />)}
            {rowActions && <col className="ui-table-action-column" />}
          </colgroup>
          <thead><tr>
            {selection && <th scope="col">
              {multiple ? <RowSelector label={t("全选本页")} checked={all} disabled={!selectable.length}
                mixed={checked > 0 && !all} onChange={() => updateChecks(multiple, selectable, all)} /> :
                <span className="sr-only">{t("选择")}</span>}
            </th>}
            {columns.map(column => {
              const direction = column.key === order?.column ? order.direction : undefined;
              const Arrow = direction === "descending" ? ArrowDown : ArrowUp;
              return <th key={column.key} scope="col" aria-sort={direction} style={{ textAlign: column.align }}>
                {sort && column.compare ?
                  <button type="button" className="ui-table-sort" onClick={() => changeSort(column.key)}>
                    {column.header}
                    {direction && <Arrow size={15} strokeWidth={1.5} aria-hidden />}
                  </button> : column.header}
              </th>;
            })}
            {rowActions && <th scope="col"><span className="sr-only">{t("操作")}</span></th>}
          </tr></thead>
          <tbody>
            {visible.map(row => {
              const key = rowKey(row);
              const selected = selection?.mode === "single" ? selection.selected === key : multiple?.selected.has(key);
              return <tr key={key} aria-selected={selected}>
                {selection && <td>
                  <RowSelector name={selection.mode === "single" ? radioName : undefined} label={selection.label(row)}
                    disabled={selection.disabled?.(row)} checked={!!selected} onChange={() => {
                      if (selection.mode === "single") selection.onChange(key);
                      else updateChecks(selection, [key], !!selected);
                    }} />
                </td>}
                {columns.map(column => {
                  const Cell = column.rowHeader ? "th" : "td";
                  return <Cell key={column.key} scope={column.rowHeader ? "row" : undefined}
                    style={{ textAlign: column.align }}>{column.cell(row)}</Cell>;
                })}
                {rowActions && <td className="ui-table-row-actions">{rowActions(row)}</td>}
              </tr>;
            })}
            {!visible.length && <tr><td colSpan={columns.length + Number(!!selection) + Number(!!rowActions)}>
              <span role="status">{empty}</span>
            </td></tr>}
          </tbody>
        </table>
      </div>
    </TableScroll>
    {pagination && <div className="ui-table-footer">
      <span role="status">{t("{0}，{1}", `${filtered.length ? start + 1 : 0}–${start + visible.length}`,
        pageTotal(filtered.length, pagination.itemLabel))}</span>
      <Pagination className="ui-table-pager" pageSizes={[]} showRange={false} page={page} pageSize={size} total={filtered.length} onPageChange={pagination.onPageChange} />
    </div>}
  </div>;
}
