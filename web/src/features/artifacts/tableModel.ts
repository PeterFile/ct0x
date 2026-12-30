import type { Anchor } from "./preview";

export type Cell = string | { text: string; raw: string; formula?: string; format?: string; type: string };
export type Area = { row: number; col: number; endRow: number; endCol: number };
export type Selection = Area & { kind: "cell" | "range" | "column" | "row" | "sheet" };
export type Sheet = {
  name: string;
  rows: Cell[][];
  columns: number;
  merges: Map<number, Area>;
  hidden?: boolean;
  decoding?: string;
};
export type TableBook = { sheets: Sheet[]; info: string; warning?: string };
export type TextOptions = { encoding?: string; delimiter?: string };

export function cellText(value?: Cell) {
  return typeof value === "string" ? value : value?.text ?? "";
}

export function columnName(col: number): string {
  return (col < 26 ? "" : columnName(Math.floor(col / 26) - 1)) + String.fromCharCode(65 + col % 26);
}

export function address(area: Area) {
  const first = columnName(area.col) + (area.row + 1);
  if (area.row === area.endRow && area.col === area.endCol) return first;
  return first + ":" + columnName(area.endCol) + (area.endRow + 1);
}

export function cellAt(row: number, col: number): Selection {
  return { kind: "cell", row, col, endRow: row, endCol: col };
}

export function parseArea(value: string): Selection | undefined {
  const match = /^([a-z]{1,3})([1-9]\d{0,6})(?::([a-z]{1,3})([1-9]\d{0,6}))?$/i.exec(value.trim());
  if (!match) return;
  const column = (s: string) => Array.from(s.toUpperCase()).reduce((n, c) => n * 26 + c.charCodeAt(0) - 64, 0) - 1;
  const first = cellAt(+match[2] - 1, column(match[1]));
  return match[3] ? extend(first, cellAt(+match[4] - 1, column(match[3]))) : first;
}

export function extend(a: Area, b: Area): Selection {
  return {
    kind: "range", row: Math.min(a.row, b.row), endRow: Math.max(a.endRow, b.endRow),
    col: Math.min(a.col, b.col), endCol: Math.max(a.endCol, b.endCol),
  };
}

export function contains(a: Area, row: number, col: number) {
  return a.row <= row && row <= a.endRow && a.col <= col && col <= a.endCol;
}

export function indexOf(row: number, col: number) {
  return row * 16384 + col;
}

export function checkSize(rows: number, columns: number) {
  if (rows > 300000 || columns > 16384 || rows * columns > 2000000) {
    throw new Error("表格超出预览范围，最多支持 30 万行、16384 列和 200 万个单元格");
  }
}

export function cellDetails(value?: Cell) {
  if (value === undefined) return "无此值";
  if (typeof value === "string") return value === "" ? "空字符串" : value;
  const formula = value.formula === undefined ? "" : value.formula ? "=" + value.formula : "共享公式";
  const text = value.raw !== value.text ? value.text + "（原值 " + value.raw + "）" : value.text;
  if (formula) return formula + (value.raw === "" ? " · 无缓存结果" : " · 缓存结果 " + text);
  return text || "空单元格";
}

function headings(sheet: Sheet) {
  const row = sheet.rows.findIndex(values => values && values.filter(v => typeof v === "string" && v).length >= 2);
  const labels = Array.from(sheet.rows[row] || [], cellText);
  const counts = new Map<string, number>();
  for (const label of labels) counts.set(label, (counts.get(label) ?? 0) + 1);
  const names = labels.map(label => counts.get(label) === 1 && label.length <= 100 ? label : "");
  return { row, names };
}

function uniqueRows(sheet: Sheet, header: number, col: number) {
  const keys = new Map<string, number>();
  for (let row = header + 1; row < sheet.rows.length; row++) {
    const value = sheet.rows[row]?.[col];
    const key = typeof value === "string" ? value : value?.raw;
    if (!key || key.length > 120 || keys.has(key)) return;
    keys.set(key, row);
  }
  return keys;
}

type Identity = { key: string; keys: string[]; columns: string[] };

function identity(sheet: Sheet, pick: Selection): Identity | undefined {
  const { row, names } = headings(sheet);
  if (row < 0 || pick.kind === "sheet") return;
  const columns = pick.kind === "row" ? [] : names.slice(pick.col, pick.endCol + 1);
  if (pick.kind !== "row" && (columns.length !== pick.endCol - pick.col + 1 || columns.some(name => !name))) return;
  if (pick.kind === "column") return { key: "", keys: [], columns };
  if (pick.row <= row || pick.endRow - pick.row > 40 || columns.length > 40) return;
  const keyCol = names.findIndex(name => /^(?:id|编号|订单号|编码|名称|城市|姓名|.*[ _-]id)$/i.test(name));
  if (!names[keyCol] || !uniqueRows(sheet, row, keyCol)) return;
  const keys = sheet.rows.slice(pick.row, pick.endRow + 1).map(values => {
    const value = values[keyCol];
    return typeof value === "string" ? value : value.raw;
  });
  return { key: names[keyCol], keys, columns };
}

export function anchorFor(sheet: Sheet, pick: Selection): Anchor {
  const labels = { cell: address(pick), range: address(pick), column: columnName(pick.col) + " 列", row: "第 " + (pick.row + 1) + " 行", sheet: "整个工作表" };
  const ref = identity(sheet, pick);
  const target = ref && JSON.stringify(ref);
  const quote = (pick.kind === "row" ? sheet.rows[pick.row]?.slice(0, 8).map(cellText).join(" | ") :
    pick.kind === "sheet" ? "" : cellDetails(sheet.rows[pick.row]?.[pick.col]))?.slice(0, 240);
  return {
    kind: pick.kind, label: sheet.name + " · " + labels[pick.kind], sheet: sheet.name,
    row: pick.row + 1, col: pick.col + 1, endRow: pick.endRow + 1, endCol: pick.endCol + 1,
    fingerprint: sheet.decoding, quote, target: target && target.length < 2400 ? target : undefined,
  };
}

export function relocate(sheet: Sheet, anchor: Anchor, original: boolean): Selection | undefined {
  const { kind, sheet: name } = anchor;
  if (sheet.name !== name || !(kind === "sheet" || kind === "cell" || kind === "range" || kind === "column" || kind === "row")) return;
  const last = { endRow: Math.max(0, sheet.rows.length - 1), endCol: Math.max(0, sheet.columns - 1) };
  if (kind === "sheet") return { kind, row: 0, col: 0, ...last };
  if (original && anchor.fingerprint && anchor.fingerprint !== sheet.decoding) return;
  if (original && anchor.row && anchor.col && anchor.endRow && anchor.endCol) {
    if (anchor.row < 1 || anchor.col < 1 || anchor.endRow > sheet.rows.length || anchor.endCol > sheet.columns) return;
    return { kind, row: anchor.row - 1, col: anchor.col - 1, endRow: anchor.endRow - 1, endCol: anchor.endCol - 1 };
  }
  if (!anchor.target) return;
  const { row: header, names } = headings(sheet);
  try {
    const ref: Identity = JSON.parse(anchor.target);
    const columns = ref.columns.map(name => names.indexOf(name));
    if (columns.some((c, i) => !names[c] || c < 0 || c !== columns[0] + i)) return;
    const col = columns[0] ?? 0, endCol = columns.at(-1) ?? last.endCol;
    if (kind === "column" && columns.length === 1) return { kind, col, endCol, row: 0, endRow: last.endRow };
    const keyCol = names.indexOf(ref.key);
    if (keyCol < 0 || !ref.key || !ref.keys.length || (kind !== "row" && !columns.length)) return;
    const keys = uniqueRows(sheet, header, keyCol);
    if (!keys) return;
    const rows = ref.keys.map(key => keys.get(key) ?? -1);
    if (rows.some((r, i) => r < 0 || r !== rows[0] + i)) return;
    return { kind, col, endCol, row: rows[0], endRow: rows[rows.length - 1] };
  } catch {
    return;
  }
}

function sameCell(a?: Cell, b?: Cell) {
  if (a === b) return true;
  if (!a || !b || typeof a === "string" || typeof b === "string") return false;
  return a.raw === b.raw && a.formula === b.formula && a.format === b.format && a.text === b.text && a.type === b.type;
}

export function compareSheets(a: Sheet, b: Sheet) {
  const addresses: number[] = [];
  const rows = Math.max(a.rows.length, b.rows.length);
  const oldHeader = headings(a).names.filter(Boolean);
  const newHeader = headings(b).names.filter(Boolean);
  const earlier = new Set(oldHeader), later = new Set(newHeader);
  const additions = newHeader.filter(name => !earlier.has(name)).length;
  const deletions = oldHeader.filter(name => !later.has(name)).length;
  const retained = newHeader.filter(name => earlier.has(name));
  const moved = oldHeader.filter(name => later.has(name)).some((name, i) => name !== retained[i]);
  const structure = oldHeader.length && newHeader.length ? [
    additions ? "新增表头 " + additions + " · " : "",
    deletions ? "移除表头 " + deletions + " · " : "",
    moved ? "表头顺序变化 · " : "",
  ].join("") : "";
  let mergeChanged = false;
  for (let row = 0; row < rows; row++) {
    const left = a.rows[row], right = b.rows[row];
    const width = Math.max(
      a.merges.size && row < a.rows.length ? a.columns : left?.length ?? 0,
      b.merges.size && row < b.rows.length ? b.columns : right?.length ?? 0,
    );
    for (let col = 0; col < width; col++) {
      const key = indexOf(row, col);
      const x = a.merges.get(key), y = b.merges.get(key);
      const changed = x !== y && (!x || !y || x.row !== y.row || x.col !== y.col || x.endRow !== y.endRow || x.endCol !== y.endCol);
      if (changed) mergeChanged = true;
      if (changed || !sameCell(left?.[col], right?.[col])) addresses.push(key);
    }
  }
  return { addresses, mergeChanged, structure };
}

export const delimiters = new Map([[",", "逗号"], ["\t", "制表符"], [";", "分号"], ["|", "竖线"]]);
