import { SaxesParser } from "saxes";
import { format } from "ssf";
import { checkSize, delimiters, indexOf, parseArea, type Cell, type Sheet, type TableBook, type TextOptions } from "./tableModel";
import { OfficeZip } from "./zip";

const damaged = "工作簿的数据结构不完整，无法可靠预览";
const oversized = "数据量超出安全预览范围";

function decode(bytes: Uint8Array, encoding?: string) {
  const bom = bytes[0] === 0xff && bytes[1] === 0xfe ? "utf-16le" : bytes[0] === 0xfe && bytes[1] === 0xff ? "utf-16be" : "";
  for (const name of encoding ? [encoding] : bom ? [bom] : ["utf-8", "gb18030"]) {
    try {
      const text = new TextDecoder(name, { fatal: true }).decode(bytes);
      if (!text.includes("\0")) return { text, name };
    } catch {
      continue;
    }
  }
  throw new Error("无法解码表格，请检查文件或选择其他编码");
}

function guessDelimiter(text: string, fallback: string) {
  const counts = new Map<string, number>();
  let quoted = false;
  for (let i = 0; i < Math.min(text.length, 65536); i++) {
    const char = text[i];
    if (char === '"') quoted = !quoted;
    else if (!quoted && (char === "\n" || char === "\r")) break;
    else if (!quoted && delimiters.has(char)) counts.set(char, (counts.get(char) || 0) + 1);
  }
  if (counts.has(fallback)) return fallback;
  return Array.from(counts.keys()).sort((a, b) => counts.get(b)! - counts.get(a)!)[0] ?? fallback;
}

export function readDelimited(bytes: Uint8Array, tsv: boolean, options: TextOptions = {}): TableBook {
  const { text, name } = decode(bytes, options.encoding);
  const delimiter = options.delimiter || guessDelimiter(text, tsv ? "\t" : ",");
  const rows: string[][] = [];
  let i = 0, columns = 0, irregular = 0;
  const badQuote = () => new Error("第 " + (rows.length + 1) + " 条记录的引号或分隔符有误");
  while (i < text.length) {
    const fields: string[] = [];
    for (;;) {
      const quoted = text[i] === '"';
      if (quoted) i++;
      const start = i;
      if (quoted) {
        for (;;) {
          i = text.indexOf('"', i);
          if (i === -1) throw new Error("第 " + (rows.length + 1) + " 条记录的引号未闭合");
          if (text[i + 1] !== '"') break;
          i += 2;
        }
      } else {
        while (i < text.length && text[i] !== delimiter && text[i] !== "\r" && text[i] !== "\n") {
          if (text[i] === '"') throw badQuote();
          i++;
        }
      }
      if (i - start > 262144) throw new Error("单元格文本过长，无法预览");
      const field = text.slice(start, i);
      fields.push(quoted ? field.replaceAll('""', '"') : field);
      if (fields.length > 16384) checkSize(rows.length + 1, fields.length);
      if (quoted) i++;
      if (text[i] !== delimiter) break;
      i++;
    }
    if (i < text.length && text[i] !== "\r" && text[i] !== "\n") throw badQuote();
    if (text[i] === "\r") i++;
    if (text[i] === "\n") i++;
    columns = Math.max(columns, fields.length);
    if (rows.length && fields.length !== rows[0].length) irregular++;
    rows.push(fields);
    checkSize(rows.length, columns);
  }
  return {
    sheets: [{ name: "数据", rows, columns, merges: new Map(), decoding: name + ":" + delimiter }],
    info: (name === "gb18030" ? "GBK / GB18030" : name.toUpperCase()) + " · " + delimiters.get(delimiter),
    warning: irregular ? irregular + " 行的列数与首行不同，已按原始记录显示" : undefined,
  };
}

type Attributes = Record<string, string>;
type Visit = (name: string, attrs: Attributes, parent: string, value: string) => void;

function parseXML(xml: string, visit: Visit) {
  const stack: { name: string; attrs: Attributes; value: string }[] = [];
  const parser = new SaxesParser();
  parser.on("error", () => { throw new Error(damaged); });
  parser.on("doctype", () => { throw new Error("无法加载包含文档类型声明的工作簿"); });
  parser.on("opentag", tag => {
    if (stack.length > 64) throw new Error(oversized);
    stack.push({ name: tag.name.split(":").pop()!, attrs: tag.attributes, value: "" });
  });
  const append = (text: string) => {
    if (!stack.length) return;
    const node = stack[stack.length - 1];
    node.value += text;
    if (node.value.length > 262144) throw new Error(oversized);
  };
  parser.on("text", append);
  parser.on("cdata", append);
  parser.on("closetag", () => {
    const { name, attrs, value } = stack.pop()!;
    const parent = stack.at(-1)?.name ?? "";
    visit(name, attrs, parent, value);
    if ((name === "t" && parent !== "rPh") || name === "r") append(value);
  });
  parser.write(xml).close();
}

async function workbookMetadata(zip: OfficeZip) {
  const strings: string[] = [], styles: number[] = [];
  const formats = new Map<number, string>();
  if (zip.has("xl/sharedStrings.xml")) {
    parseXML(await zip.text("xl/sharedStrings.xml"), (name, _, parent, value) => {
      if (name === "si" && parent === "sst") strings.push(value);
      if (strings.length > 500000) throw new Error(oversized);
    });
  }
  if (zip.has("xl/styles.xml")) {
    parseXML(await zip.text("xl/styles.xml", 4 << 20), (name, attrs, parent) => {
      if (name === "numFmt" && parent === "numFmts") formats.set(+attrs.numFmtId, attrs.formatCode);
      if (name === "xf" && parent === "cellXfs") styles.push(+attrs.numFmtId || 0);
    });
  }
  const rels = new Map<string, string>();
  parseXML(await zip.text("xl/_rels/workbook.xml.rels", 1 << 20), (name, attrs) => {
    if (name !== "Relationship" || !attrs.Type?.endsWith("/worksheet") || attrs.TargetMode === "External") return;
    const path = attrs.Target.startsWith("/") ? attrs.Target.slice(1) : "xl/" + attrs.Target.replace(/^\.\//, "");
    if (!/^xl\/worksheets\/[^/\\]+\.xml$/.test(path) || rels.has(attrs.Id)) throw new Error(damaged);
    rels.set(attrs.Id, path);
  });
  const sheets: { name: string; path: string; hidden: boolean }[] = [];
  let date1904 = false, omitted = false;
  parseXML(await zip.text("xl/workbook.xml", 2 << 20), (name, attrs, parent) => {
    if (name === "workbookPr") date1904 = ["true", "1"].includes(attrs.date1904);
    if (name !== "sheet" || parent !== "sheets") return;
    const path = rels.get(attrs["r:id"]);
    if (!path) { omitted = true; return; }
    if (sheets.length >= 100 || !attrs.name || attrs.name.length > 128 || sheets.some(s => s.name === attrs.name)) throw new Error(damaged);
    sheets.push({ name: attrs.name, path, hidden: !!attrs.state && attrs.state !== "visible" });
  });
  if (!sheets.length) throw new Error(damaged);
  return { strings, styles, formats, sheets, date1904, omitted };
}

export async function readWorkbook(bytes: Uint8Array): Promise<TableBook> {
  const zip = new OfficeZip(bytes);
  const { strings, styles, formats, sheets, date1904, omitted } = await workbookMetadata(zip);
  const result: Sheet[] = [];
  let cells = 0, characters = 0, merged = 0, total = 0, unsupported = false;
  for (const { name, path, hidden } of sheets) {
    const rows: Cell[][] = [];
    const merges: Sheet["merges"] = new Map();
    let columns = 0, rowCount = 0, stored: string | undefined, formula: string | undefined;
    const size = (row: number, col: number) => {
      rowCount = Math.max(rowCount, row + 1);
      columns = Math.max(columns, col + 1);
      checkSize(rowCount, columns);
    };
    parseXML(await zip.text(path), (node, attrs, parent, value) => {
      if (node === "mergeCell") {
        const area = parseArea(attrs.ref);
        if (!area) throw new Error(damaged);
        size(area.endRow, area.endCol);
        merged += (area.endRow - area.row + 1) * (area.endCol - area.col + 1);
        if (merged > 100000) throw new Error(oversized);
        for (let r = area.row; r <= area.endRow; r++) {
          for (let c = area.col; c <= area.endCol; c++) {
            if (merges.has(indexOf(r, c))) throw new Error(damaged);
            merges.set(indexOf(r, c), area);
          }
        }
      }
      if ((node === "v" || node === "is") && parent === "c") stored = value;
      if (node === "f" && parent === "c") formula = value;
      if (node !== "c") return;
      if (parent !== "row") throw new Error(damaged);
      const pos = parseArea(attrs.r);
      if (!pos || pos.kind !== "cell") throw new Error(damaged);
      const { row, col } = pos;
      size(row, col);
      const type = attrs.t || "n";
      let raw = stored ?? "";
      if (type === "s") {
        if (!stored || strings[+stored] === undefined) throw new Error(damaged);
        raw = strings[+stored];
      }
      let text = raw;
      const style = styles[Number(attrs.s || 0)] ?? 0;
      const pattern = formats.get(style) ?? style;
      if (type === "b" && raw !== "") text = raw === "1" || raw === "true" ? "TRUE" : "FALSE";
      if (type === "n" && raw !== "" && style !== 0) {
        if (String(pattern).length > 256) throw new Error(oversized);
        if ((typeof pattern === "number" && pattern > 81) || !Number.isFinite(+raw)) unsupported = true;
        else {
          try {
            text = format(pattern, +raw, { date1904 });
          } catch {
            unsupported = true;
          }
        }
      }
      characters += text.length + raw.length + (formula?.length ?? 0) + String(pattern).length;
      if (++cells > 500000 || characters > 32 << 20) throw new Error(oversized);
      const line = rows[row] ??= [];
      if (line[col] !== undefined) throw new Error(damaged);
      line[col] = formula === undefined && ["s", "inlineStr", "str"].includes(type) ? raw :
        { raw, text, formula, format: String(pattern), type };
      formula = stored = undefined;
    });
    total += rowCount * columns;
    if (total > 2000000) throw new Error(oversized);
    rows.length = rowCount;
    result.push({ name, rows, columns, merges, hidden });
  }
  return {
    sheets: result, info: "仅显示数据和缓存结果，不计算公式或运行宏，复杂排版、图表与隐藏设置未还原",
    warning: [omitted ? "部分页面不是可读取的工作表" : "", unsupported ? "部分格式无法还原，显示原值" : ""].filter(Boolean).join("。"),
  };
}
