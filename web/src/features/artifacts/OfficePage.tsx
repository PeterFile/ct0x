import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type PointerEvent } from "react";
import type { Anchor, PreviewMark, PreviewProps } from "./preview";
import type { OfficeBlock, OfficeDocument, OfficePage, OfficeRun } from "./officeDocument";
import { blockAnchor, selectionAnchor } from "./officeLocation";
import "./office.css";

type Props = Pick<PreviewProps, "onSelectMark"> & {
  doc: OfficeDocument;
  page: number;
  label: string;
  layout?: OfficePage["layout"];
  paper?: OfficeDocument["paper"];
  otherText?: ReadonlySet<string>;
  mode: "read" | "element" | "region";
  marks: PreviewMark[];
  focus?: Anchor;
  onSelection: (anchor?: Anchor) => void;
  onAnnotate: (anchor: Anchor) => void;
};

function Picture({ blob, image }: { blob?: Blob; image: NonNullable<OfficeRun["image"]> }) {
  const [source, setSource] = useState("");
  useEffect(() => {
    if (!blob) return;
    const url = URL.createObjectURL(blob);
    setSource(url);
    return () => URL.revokeObjectURL(url);
  }, [blob]);
  if (!blob) return <span role="img" aria-label={image.alt} className="office-image-missing" />;
  return source ? <img src={source} alt={image.alt} style={{ width: image.width }} /> : null;
}

function Block({ block, offset, ...props }: Props & { block: OfficeBlock; offset: number }) {
  const { mode, focus, layout, page, label, doc } = props;
  const select = () => props.onAnnotate(blockAnchor(block, page, label, doc.slides));
  const box = layout && block.box;
  const unique = !!block.text && props.otherText && !props.otherText.has(block.text);
  const selected = focus && focus.kind !== "text" && focus.target === block.id;
  const selecting = mode === "element";
  const style: CSSProperties | undefined = box && {
    left: percent(box.left), top: percent(box.top), width: percent(box.width), height: percent(box.height),
    backgroundColor: box.fill, clipPath: box.ellipse ? "ellipse()" : undefined,
  };
  function span(run: OfficeRun, i: number) {
    if (run.image) {
      const path = run.image.path;
      return <Picture key={i} blob={path ? doc.images.get(path) : undefined} image={run.image} />;
    }
    const relative = offset;
    offset += run.text.length;
    const start = Math.max(0, (focus?.start ?? 0) - relative);
    const end = Math.min(run.text.length, (focus?.end ?? 0) - relative);
    const fontSize = layout ? `${(run.size || 18) * 1270000 / layout.width}cqw` :
      !doc.slides && run.size ? `${run.size}pt` : undefined;
    return <span key={i} style={{
      fontWeight: run.bold ? 600 : undefined, fontStyle: run.italic ? "italic" : undefined,
      textDecoration: run.underline ? "underline" : undefined, fontSize,
      color: layout || !doc.slides ? run.color : undefined,
    }}>
      {focus?.kind === "text" && start < end ?
        <>{run.text.slice(0, start)}<mark>{run.text.slice(start, end)}</mark>{run.text.slice(end)}</> : run.text}
    </span>;
  }
  const paragraph = (p: OfficeBlock["paragraphs"][number], i: number) =>
    <p key={i} data-marker={p.marker} role={p.heading ? "heading" : undefined} aria-level={p.heading}
      style={{ textAlign: p.align }}>{p.runs.map(span)}</p>;
  return <div data-office-block={block.id} data-office-name={block.label} data-focused={selected || undefined} data-unique={unique || undefined}
    style={style} role={selecting ? "button" : undefined} tabIndex={selecting ? 0 : undefined}
    aria-label={selecting ? `批注${block.label}` : undefined}
    onClick={selecting ? select : undefined}
    onKeyDown={event => {
      if (selecting && (event.key === "Enter" || event.key === " ")) {
        event.preventDefault();
        select();
      }
    }}>
    {block.rows ? <table><tbody>{block.rows.map((row, i) =>
      <tr key={i}>{row.map((cell, j) => <td key={j}>{cell.map(paragraph)}</td>)}</tr>
    )}</tbody></table> : block.paragraphs.map(paragraph)}
  </div>;
}

const percent = (n = 0) => `${n * 100}%`;

function regionStyle(a: Pick<Anchor, "x" | "y" | "width" | "height">) {
  return { left: percent(a.x), top: percent(a.y), width: percent(a.width), height: percent(a.height) };
}

function point(event: PointerEvent<HTMLDivElement>) {
  const rect = event.currentTarget.getBoundingClientRect();
  return {
    x: Math.max(0, Math.min(1, (event.clientX - rect.left) / rect.width)),
    y: Math.max(0, Math.min(1, (event.clientY - rect.top) / rect.height)),
  };
}

function Region({ onAnnotate, page, label, layout, paper }: Props) {
  const start = useRef<{ x: number; y: number; id: number } | null>(null);
  const [draft, setDraft] = useState<CSSProperties>();
  function drag(event: PointerEvent<HTMLDivElement>, finish: boolean) {
    const origin = start.current;
    if (!origin || origin.id !== event.pointerId) return;
    const p = point(event);
    const x = Math.min(origin.x, p.x), y = Math.min(origin.y, p.y);
    const width = Math.abs(p.x - origin.x), height = Math.abs(p.y - origin.y);
    if (!finish) {
      setDraft(regionStyle({ x, y, width, height }));
      return;
    }
    start.current = null;
    setDraft(undefined);
    if (width <= 0 || height <= 0) return;
    onAnnotate({
      kind: "region", page, target: layout ? "canvas" : paper ? "paper" : "article", x, y, width, height,
      label: `${label} · ${layout || paper ? "版式" : "正文"}区域（左 ${Math.round(x * 100)}%，上 ${Math.round(y * 100)}%）`,
    });
  }
  return <div className="office-select-region" aria-label="拖动框选批注区域"
    onPointerDown={event => {
      if (event.button !== 0 || start.current) return;
      start.current = { ...point(event), id: event.pointerId };
      event.currentTarget.setPointerCapture(event.pointerId);
    }}
    onPointerMove={event => drag(event, false)} onPointerUp={event => drag(event, true)}
    onLostPointerCapture={() => { start.current = null; setDraft(undefined); }}>
    {draft && <span className="office-region" style={draft} />}
  </div>;
}

export function OfficeSheet(props: Props) {
  const { doc, page, layout, paper, marks, mode, focus, onSelection } = props;
  const { blocks, notes } = doc.pages[page - 1];
  const area = useRef<HTMLDivElement>(null);
  const sheet = useRef<HTMLDivElement>(null);
  const [scale, setScale] = useState(1);
  useEffect(() => {
    const parent = sheet.current;
    if (!parent || layout || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => setScale(Math.min(1, entry.contentRect.width / (paper?.width ?? 680))));
    observer.observe(parent);
    return () => observer.disconnect();
  }, [layout, paper]);
  useLayoutEffect(() => {
    const update = () => {
      if (area.current) onSelection(selectionAnchor(area.current, page, props.label));
    };
    if (mode !== "read") return;
    document.addEventListener("selectionchange", update);
    return () => document.removeEventListener("selectionchange", update);
  }, [mode, page, props.label, onSelection]);
  useEffect(() => {
    if (!focus) return;
    const target = area.current?.querySelector<HTMLElement>("mark, [data-focused], .office-region");
    target?.scrollIntoView?.({ block: "nearest" });
  }, [focus, scale]);
  const isRegion = (a: Anchor) => a.kind === "region" && a.target === (layout ? "canvas" : paper ? "paper" : "article");
  const fixed = !layout && (!!paper || mode === "region" || !!(focus && isRegion(focus)) || marks.some(m => isRegion(m.anchor)));
  let offset = 0;
  return <div className="office-reader" data-mode={mode} ref={area}>
    <div className="office-sheet-size" ref={sheet}>
      <div className={layout ? "office-canvas" : "office-article"} data-fixed={fixed || undefined}
        style={layout ? { aspectRatio: layout.width / layout.height, backgroundColor: layout.background } :
          fixed ? { width: paper?.width ?? 680, padding: paper?.padding, zoom: scale } : undefined}>
        {blocks.map((block, i) => {
          const at = offset;
          offset += block.text.length;
          return <Block key={i} {...props} block={block} offset={at} />;
        })}
        {mode === "region" && <Region {...props} />}
        {focus && isRegion(focus) && <span data-focused="true" className="office-region" style={regionStyle(focus)} />}
        {mode === "read" && marks.filter(m => isRegion(m.anchor)).map((m, i) =>
          <button type="button" key={m.id} className="office-region" style={regionStyle(m.anchor)}
            onClick={() => props.onSelectMark?.(m.id)} aria-label={`查看区域批注 ${i + 1}`} />)}
      </div>
    </div>
    {notes && <section className="office-notes"><h3>演讲者备注</h3>
      <Block {...props} layout={undefined} block={notes} offset={offset} /></section>}
  </div>;
}
