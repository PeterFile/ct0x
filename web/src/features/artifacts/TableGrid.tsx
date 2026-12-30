import { useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import type { PreviewProps } from "./preview";
import {
  address, anchorFor, cellAt, cellDetails, cellText, columnName, contains, extend, indexOf, parseArea, relocate,
  type Area, type Selection, type Sheet,
} from "./tableModel";

const rowSize = 32, colSize = 136, gutter = 66;
const initialWindow = { first: 0, left: 0, height: 24, width: 8 };

function indices(start: number, length: number, max: number) {
  return Array.from({ length: Math.max(0, Math.min(length, max - start)) }, (_, i) => i + start);
}

interface GridProps extends Pick<PreviewProps, "marks" | "onSelectMark" | "onAnnotate"> {
  sheet: Sheet;
  version: PreviewProps["version"];
  changes?: readonly number[];
  locate?: Selection;
  previous?: boolean;
}

export function TableGrid({ sheet, version, changes, locate, previous, marks, onSelectMark, onAnnotate }: GridProps) {
  const viewport = useRef<HTMLDivElement>(null);
  const [window, setWindow] = useState(initialWindow);
  const [pick, setPick] = useState(() => cellAt(0, 0));
  const [extendNext, setExtendNext] = useState(false);
  const [query, setQuery] = useState<string>();
  const [invalid, setInvalid] = useState(false);
  const pivot = useRef(pick);
  const cursor = useRef(pick);
  const gridId = "table-" + version.id;
  const panes = useMemo(() => (marks ?? []).flatMap(mark => {
    const area = mark.version_id === version.id && relocate(sheet, mark.anchor, true);
    return area ? [{ id: mark.id, area }] : [];
  }), [marks, version.id, sheet]);

  useLayoutEffect(() => {
    const el = viewport.current!;
    const resize = () => {
      const next = {
        first: Math.max(0, Math.floor(el.scrollTop / rowSize) - 5),
        left: Math.max(0, Math.floor(el.scrollLeft / colSize) - 2),
        height: Math.ceil(el.clientHeight / rowSize) + 11,
        width: Math.ceil(el.clientWidth / colSize) + 5,
      };
      setWindow(previous => previous.first === next.first && previous.left === next.left &&
        previous.height === next.height && previous.width === next.width ? previous : next);
    };
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(el);
    el.addEventListener("scroll", resize);
    return () => { el.removeEventListener("scroll", resize); observer.disconnect(); };
  }, []);

  function select(area: Selection, accumulate = false, reveal = false) {
    const el = viewport.current!;
    if (!accumulate) pivot.current = area;
    cursor.current = area;
    setPick(accumulate ? extend(pivot.current, area) : area);
    setExtendNext(false);
    setQuery(undefined);
    setInvalid(false);
    if (!reveal) return;
    const y = area.row * rowSize, x = area.col * colSize;
    if (y < el.scrollTop || y + 2 * rowSize > el.scrollTop + el.clientHeight) el.scrollTop = Math.max(0, y - rowSize * 2);
    if (x < el.scrollLeft || x + gutter + colSize > el.scrollLeft + el.clientWidth) el.scrollLeft = x;
  }

  useLayoutEffect(() => {
    if (locate) select(locate, false, true);
  }, [locate]);

  function move(e: KeyboardEvent<HTMLDivElement>) {
    if (e.nativeEvent.isComposing || e.target !== viewport.current) return;
    let { row, col } = cursor.current;
    switch (e.key) {
      case "ArrowUp": row--; break;
      case "ArrowDown": row++; break;
      case "ArrowLeft": col--; break;
      case "ArrowRight": col++; break;
      case "PageUp": row -= Math.max(1, window.height - 12); break;
      case "PageDown": row += Math.max(1, window.height - 12); break;
      case "Home": col = 0; if (e.ctrlKey || e.metaKey) row = 0; break;
      case "End": col = sheet.columns - 1; if (e.ctrlKey || e.metaKey) row = sheet.rows.length - 1; break;
      default: return;
    }
    e.preventDefault();
    select(cellAt(Math.max(0, Math.min(row, sheet.rows.length - 1)), Math.max(0, Math.min(col, sheet.columns - 1))), e.shiftKey, true);
  }

  function click(area: Selection, shift = false) {
    select(area, shift || extendNext);
    viewport.current?.focus({ preventScroll: true });
  }

  const visibleRows = indices(window.first, window.height, sheet.rows.length);
  const visibleCols = indices(window.left, window.width, sheet.columns);
  const drawn = new Set<Area>();
  const body: ReactNode[] = [];
  for (const r of visibleRows) {
    for (const c of visibleCols) {
      const merge = sheet.merges.get(indexOf(r, c));
      if (merge && drawn.has(merge)) continue;
      if (merge) drawn.add(merge);
      const area: Selection = merge ? { ...merge, kind: "range" } : cellAt(r, c);
      const { row, col, endRow, endCol } = area;
      const key = indexOf(row, col);
      const text = cellText(sheet.rows[row]?.[col]);
      const selected = pick.row <= endRow && row <= pick.endRow && pick.col <= endCol && col <= pick.endCol;
      const marked = panes.some(p => contains(p.area, row, col));
      body.push(<button type="button" key={key} tabIndex={-1} role="gridcell" id={gridId + "-" + key}
        aria-rowindex={row + 2} aria-colindex={col + 2} aria-rowspan={endRow - row + 1} aria-colspan={endCol - col + 1}
        aria-label={address(area) + " " + text.slice(0, 160)} aria-selected={selected}
        data-diff={changes && changed(changes, key) ? previous ? "old" : "new" : undefined} data-mark={marked || undefined}
        style={{ top: rowSize * (row + 1), left: gutter + colSize * col, width: colSize * (endCol - col + 1), height: rowSize * (endRow - row + 1) }}
        onClick={event => click(area, event.shiftKey)}>{text.slice(0, 512)}</button>);
    }
  }
  const last = { endRow: sheet.rows.length - 1, endCol: sheet.columns - 1 };
  const current = indexOf(pick.row, pick.col);
  const label = address(pick);
  const selectedMarks = panes.filter(p => contains(p.area, pick.row, pick.col));
  return <section className="artifact-sheet" aria-label={"第 " + version.version + " 版 " + sheet.name}>
    <div className="artifact-sheet-controls">
      <form onSubmit={event => {
        event.preventDefault();
        const area = parseArea(query ?? label);
        if (!area || area.endRow > last.endRow || area.endCol > last.endCol) {
          setInvalid(true);
          return;
        }
        select(area, false, true);
        viewport.current?.focus({ preventScroll: true });
      }}>
        <Input size="sm" aria-label="单元格或区域" value={query ?? label} aria-invalid={invalid} maxLength={24}
          onFocus={e => e.target.select()} onValueChange={value => { setQuery(value); setInvalid(false); }}
          onKeyDown={event => { if (event.key === "Enter" && (event.nativeEvent.isComposing || event.keyCode === 229)) event.preventDefault(); }} />
        <Button size="xs" variant="ghost" type="submit">定位</Button>
      </form>
      <Button size="xs" variant="ghost" aria-pressed={extendNext} onClick={() => setExtendNext(!extendNext)}>
        {extendNext ? "选取终点" : "选区域"}
      </Button>
      <Button size="xs" variant="secondary" onClick={() => onAnnotate(anchorFor(sheet, pick), version.id)}>批注</Button>
      {selectedMarks.map((mark, i) => <Button key={mark.id} size="xs" variant="link" onClick={() => onSelectMark?.(mark.id)}>意见 {i + 1}</Button>)}
    </div>
    {invalid && <div role="alert">请输入表内地址，例如 A1 或 A1:C3</div>}
    <div className="artifact-sheet-detail" tabIndex={0}>
      <strong>v{version.version}</strong> {cellDetails(sheet.rows[pick.row]?.[pick.col])}
    </div>
    <div ref={viewport} className="artifact-sheet-window" role="grid" aria-label={sheet.name} tabIndex={0} onKeyDown={move}
      aria-rowcount={sheet.rows.length + 1} aria-colcount={sheet.columns + 1} aria-activedescendant={gridId + "-" + current}>
      <div className="artifact-sheet-body" style={{ width: gutter + sheet.columns * colSize, height: (sheet.rows.length + 1) * rowSize }}>
        <div className="artifact-sheet-columns" role="row">
          <button type="button" aria-label="选择工作表" tabIndex={-1} onClick={() => click({ ...last, row: 0, col: 0, kind: "sheet" })}>全表</button>
          {visibleCols.map(col => <button type="button" key={col} tabIndex={-1} role="columnheader"
            aria-label={columnName(col) + " 列"} style={{ left: gutter + col * colSize, width: colSize }}
            onClick={() => click({ ...last, row: 0, col, endCol: col, kind: "column" })}>{columnName(col)}</button>)}
        </div>
        <div className="artifact-sheet-rows">
          {visibleRows.map(row => <button type="button" key={row} tabIndex={-1} role="rowheader"
            aria-label={"第 " + (row + 1) + " 行"} style={{ top: row * rowSize }}
            onClick={() => click({ ...last, row, col: 0, endRow: row, kind: "row" })}>{row + 1}</button>)}
        </div>
        {body}
      </div>
    </div>
  </section>;
}

function changed(changes: readonly number[], key: number) {
  let from = 0, to = changes.length;
  while (from < to) {
    const mid = Math.floor((from + to) / 2);
    if (changes[mid] < key) from = mid + 1;
    else to = mid;
  }
  return changes[from] === key;
}
