import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { Highlight, MarkdownText, StaticHTML } from "./TextContent";
import { lineStarts, locateText, selectedText } from "./textAnchor";
import type { Anchor, PreviewSource } from "./preview";

type Output = { kind: "text" | "html" | "markdown" | "image" | "unknown"; value: string };
type Cell = { id: string; kind: string; index: number; source: string; outputs: Output[]; execution?: number };
type Book = { cells: Cell[]; language: string };
type CellObject = { cell_type?: unknown; source?: unknown; outputs?: unknown; id?: unknown; execution_count?: unknown };

function sourceText(value: unknown) {
  if (typeof value === "string") return value;
  if (Array.isArray(value) && value.every(part => typeof part === "string")) return value.join("");
  throw new Error();
}

function output(item: Record<string, unknown>): Output {
  if (item.output_type === "stream") return { kind: "text", value: sourceText(item.text) };
  if (item.output_type === "error") return { kind: "text", value: Array.isArray(item.traceback) ? item.traceback.join("\n") : String(item.evalue ?? "") };
  const data = item.data as Record<string, unknown>;
  if (data && typeof data === "object") {
    for (const mime of ["image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml"]) {
      if (Object.hasOwn(data, mime)) {
        const raw = sourceText(data[mime]);
        const value = mime === "image/svg+xml" ? "data:image/svg+xml," + encodeURIComponent(raw) : `data:${mime};base64,${raw}`;
        return { kind: "image", value };
      }
    }
    if ("text/html" in data) {
      const value = sourceText(data["text/html"]);
      if (value.length <= 256000) return { kind: "html", value };
    }
    if ("text/markdown" in data) {
      const value = sourceText(data["text/markdown"]);
      if (value.length <= 256000) return { kind: "markdown", value };
    }
    if ("text/plain" in data) return { kind: "text", value: sourceText(data["text/plain"]) };
    if ("application/json" in data) return { kind: "text", value: JSON.stringify(data["application/json"], null, 2) };
  }
  return { kind: "unknown", value: "此输出格式需要交互环境，请查看已保存的源码。" };
}

export function readBook(text: string): Book | undefined {
  try {
    const book = JSON.parse(text);
    if (book.nbformat !== 4 || !Array.isArray(book.cells) || book.cells.length > 1500) return;
    const ids = new Set<string>();
    const cells = book.cells.map((item: CellObject, index: number): Cell => {
      if (typeof item.cell_type !== "string" || !["markdown", "code", "raw"].includes(item.cell_type)) throw new Error();
      const id = typeof item.id === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(item.id) ? item.id : "#" + (index + 1);
      if (ids.has(id)) throw new Error();
      ids.add(id);
      const outputs = item.outputs ?? [];
      if (!Array.isArray(outputs) || outputs.length > 300) throw new Error();
      const source = sourceText(item.source);
      if (source.length > 512000) throw new Error();
      return { id, index, kind: item.cell_type, source, outputs: outputs.map(output),
        execution: typeof item.execution_count === "number" ? item.execution_count : undefined };
    });
    const language = book.metadata?.language_info?.name || book.metadata?.kernelspec?.language;
    return { cells, language: typeof language === "string" ? language.toLowerCase() : "" };
  } catch {
    return;
  }
}

function cellDelta(cell: Cell, other: Book, older: boolean) {
  if (cell.id.startsWith("#")) return "缺少稳定标识，请人工核对";
  const peer = other.cells.find(c => c.id === cell.id);
  if (!peer) return older ? "已删除" : "新增";
  const changes = [];
  if (cell.index !== peer.index) changes.push(older ? `移至第 ${peer.index + 1} 格` : `原第 ${peer.index + 1} 格`);
  if (cell.kind !== peer.kind || cell.source !== peer.source) changes.push("内容变化");
  if (JSON.stringify(cell.outputs) !== JSON.stringify(peer.outputs)) changes.push("输出变化");
  return changes.join(" · ");
}

function renderOutput(item: Output, source: PreviewSource, annotate: (anchor: Anchor) => void): ReactNode {
  switch (item.kind) {
    case "image": return <img src={item.value} alt="已保存的图表输出" loading="lazy" />;
    case "html": return <StaticHTML html={item.value} />;
    case "markdown": return <MarkdownText text={item.value} source={source} allowGraphs={false} onAnnotate={annotate} />;
    case "text": return <pre>{item.value}</pre>;
    case "unknown": return <p>{item.value}</p>;
  }
}

type Props = {
  source: PreviewSource;
  book: Book;
  peer?: Book;
  older: boolean;
  focus?: Anchor;
  original: boolean;
  onLocate?: (found: boolean) => void;
  annotate: (anchor: Anchor) => void;
};

const group = 30;

export default function NotebookReview({ book, source, peer, older, focus, original, onLocate, annotate }: Props) {
  const area = useRef<HTMLDivElement>(null);
  const [page, setPage] = useState(0);
  const [selection, setSelection] = useState<Anchor>();
  const [jump, setJump] = useState(0);
  const location = useMemo(() => {
    if (!focus?.cell || (!original && focus.cell.startsWith("#"))) return;
    const cell = book.cells.find(c => c.id === focus.cell);
    if (!cell || (!original && focus.target?.startsWith("output:"))) return;
    if (focus.kind === "text" && !focus.target?.startsWith("output:") &&
      !locateText(cell.source, lineStarts(cell.source), focus, original)) return;
    return cell;
  }, [focus, original, book]);

  useEffect(() => {
    if (!focus?.cell) return;
    onLocate?.(!!location);
    if (location) {
      setPage(Math.floor(location.index / group));
      setJump(location.index + 1);
    }
  }, [location, focus, onLocate]);
  useEffect(() => {
    if (!jump) return;
    const cell = area.current?.querySelector<HTMLElement>(`[data-cell-index="${jump}"]`);
    const target = Array.from(cell?.querySelectorAll<HTMLElement>("[data-output]") ?? []).find(el => el.dataset.output === focus?.target);
    (target ?? cell)?.scrollIntoView?.({ block: "center" });
  }, [jump, focus, page]);

  return <>
    <div className="artifact-read-tools">
      <Select aria-label="定位单元格" value={jump || ""} onChange={event => {
        const value = Number(event.target.value);
        setSelection(undefined);
        setPage(Math.floor((value - 1) / group));
        setJump(value);
      }} options={[{ value: "", label: `${book.cells.length} 个单元格`, disabled: true },
        ...book.cells.map(c => ({ value: String(c.index + 1), label: `${c.index + 1} · ${c.source.slice(0, 32) || "空白"}` }))]} />
      {selection && <Button size="xs" onClick={() => { annotate(selection); setSelection(undefined); }}>批注选区</Button>}
      <span>只读 · 仅显示已保存的静态输出</span>
    </div>
    <div className="artifact-read-scroll" ref={area}>
      {book.cells.slice(page * group, (page + 1) * group).map(cell => {
        const title = `第 ${cell.index + 1} 格`;
        const whole: Anchor = { kind: "notebook", cell: cell.id, label: title, quote: cell.source.slice(0, 140) };
        const delta = peer && cellDelta(cell, peer, older);
        const note = (anchor: Anchor) => annotate({ ...anchor, cell: cell.id, label: `${title} · ${anchor.label}` });
        const select = (el: HTMLElement) => {
          const anchor = selectedText(el, cell.source, lineStarts(cell.source));
          setSelection(anchor && { ...anchor, cell: cell.id, label: `${title} · ${anchor.label}` });
        };
        return <section key={cell.id} className="artifact-cell" data-cell-index={cell.index + 1} data-located={location === cell || undefined}>
          <div className="artifact-read-tools">
            <Button variant="ghost" size="xs" onClick={() => annotate(whole)}>批注{title}</Button>
            <span>{cell.kind === "code" ? `代码 [${cell.execution ?? " "}]` : cell.kind === "raw" ? "原文" : "Markdown"}</span>
            {delta && <strong>{delta}</strong>}
          </div>
          <div onPointerUp={event => select(event.currentTarget)} onKeyUp={event => select(event.currentTarget)}>
            {cell.kind === "markdown" ? <MarkdownText source={source} text={cell.source} onAnnotate={note} allowGraphs={false} /> :
              <pre className="chat-markdown" data-source-start={0} data-source-end={cell.source.length} data-source-exact>
                <Highlight language={book.language} text={cell.source} />
              </pre>}
          </div>
          {cell.outputs.map((item, index) => {
            const target = "output:" + (index + 1);
            const label = `${title} · 输出 ${index + 1}`;
            return <div key={index} className="artifact-output" data-output={target} data-located={(location === cell && focus?.target === target) || undefined}>
              <Button variant="ghost" size="xs" aria-label={`批注${label}`} onClick={() => annotate({ ...whole, label, target })}>输出 {index + 1}</Button>
              <div onPointerUp={event => {
                const s = window.getSelection();
                if (!s?.rangeCount || s.isCollapsed || !event.currentTarget.contains(s.anchorNode) || !event.currentTarget.contains(s.focusNode)) return;
                const r = s.getRangeAt(0);
                const prefix = r.cloneRange();
                prefix.setStart(event.currentTarget, 0);
                prefix.setEnd(r.startContainer, r.startOffset);
                const start = prefix.toString().length;
                const quote = r.toString();
                setSelection({ kind: "text", label, target, start, end: start + quote.length, quote: quote.slice(0, 200), cell: cell.id });
              }}>{renderOutput(item, source, note)}</div>
            </div>;
          })}
        </section>;
      })}
      {!book.cells.length && <p>此 Notebook 没有单元格。</p>}
    </div>
  </>;
}
