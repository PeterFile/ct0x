import { useCallback, useEffect, useRef, useState, type CSSProperties } from "react";
import type { PDFDocumentProxy, RenderTask } from "pdfjs-dist";
import { loadPdf, TextLayer } from "./pdfDocument";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import type { Anchor } from "./preview";
import { Regions, ScaleControls, usePan, useViewport, type Pane } from "./mediaRegions";

type Hit = { page: number; start: number; end: number };
type DocumentInfo = { doc: PDFDocumentProxy; width: number; height: number };
type PageOptions = {
  document: DocumentInfo;
  pane: Pane;
  page: number;
  scale: number;
  active: boolean;
  finish: () => void;
  hit?: Hit;
};

function highlight(layer: HTMLElement, hit: Hit) {
  const walker = document.createTreeWalker(layer, NodeFilter.SHOW_TEXT);
  const range = document.createRange();
  let offset = 0;
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const next = offset + node.textContent!.length;
    if (offset <= hit.start && hit.start < next) range.setStart(node, hit.start - offset);
    if (offset < hit.end && hit.end <= next) {
      range.setEnd(node, hit.end - offset);
      return Array.from(range.getClientRects(), rect => {
        const parent = layer.getBoundingClientRect();
        return { left: rect.left - parent.left, top: rect.top - parent.top, width: rect.width, height: rect.height };
      });
    }
    offset = next;
  }
  return [];
}

function Page({ document: pdf, pane, page, scale, active, finish, hit }: PageOptions) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const layer = useRef<HTMLDivElement>(null);
  const [painted, setPainted] = useState<{ scale: number; textReady: boolean }>();
  const [error, setError] = useState("");
  const [boxes, setBoxes] = useState<CSSProperties[]>([]);
  const marker = useRef<HTMLSpanElement>(null);

  useEffect(() => {
    const target = canvas.current!;
    const text = layer.current!;
    let cancelled = false;
    let render: RenderTask | undefined;
    let textLayer: TextLayer | undefined;
    let release: (() => void) | undefined;
    async function draw() {
      const sheet = await pdf.doc.getPage(page);
      if (cancelled) return;
      release = () => sheet.cleanup();
      const viewport = sheet.getViewport({ scale });
      const { width, height } = viewport;
      if (!(width > 0 && height > 0 && Math.max(width, height) <= 32_768)) throw Error();
      const ratio = Math.min(window.devicePixelRatio || 1, 8192 / Math.max(width, height), Math.sqrt(6_000_000 / (width * height)));
      target.width = Math.ceil(width * ratio);
      target.height = Math.ceil(height * ratio);
      target.style.width = `${width}px`;
      target.style.height = `${height}px`;
      render = sheet.render({ canvas: target, viewport, transform: [ratio, 0, 0, ratio, 0, 0] });
      await render.promise;
      if (cancelled) return;
      setPainted({ scale, textReady: false });
      text.style.setProperty("--total-scale-factor", String(scale * viewport.userUnit));
      textLayer = new TextLayer({ textContentSource: sheet.streamTextContent(), container: text, viewport });
      await textLayer.render();
      if (!cancelled) setPainted({ scale, textReady: true });
    }
    setError("");
    setPainted(undefined);
    void draw().catch(() => {
      if (!cancelled) setError("此页或文字层无法读取，请核对原件。");
    });
    return () => {
      cancelled = true;
      render?.cancel();
      textLayer?.cancel();
      release?.();
      text.replaceChildren();
      target.width = 0;
    };
  }, [pdf, page, scale]);

  useEffect(() => {
    setBoxes(hit && painted?.scale === scale && painted.textReady ? highlight(layer.current!, hit) : []);
  }, [hit, painted, scale]);

  useEffect(() => {
    if (boxes.length) marker.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [boxes]);

  const visible = painted?.scale === scale;
  return <div className="media-surface" style={visible ? undefined : { width: pdf.width * scale, height: pdf.height * scale }}>
    <canvas ref={canvas} aria-label={`第 ${page} 页`} />
    {!visible && !error && <span className="media-page-hint">第 {page} 页加载中…</span>}
    {error && <span className="media-page-hint" role="alert">{error}</span>}
    <div className="media-text" data-page={page} ref={layer} />
    {boxes.map((style, index) => <span key={index} ref={index === 0 ? marker : null} className="media-hit" style={style} />)}
    {visible && <Regions pane={pane} page={page} active={active} finish={finish} prefix={`第 ${page} 页`} />}
  </div>;
}

function selection(view: HTMLElement): Anchor | undefined {
  const selected = window.getSelection();
  if (!selected?.rangeCount || selected.isCollapsed) return;
  const range = selected.getRangeAt(0);
  const start = (range.startContainer instanceof Element ? range.startContainer : range.startContainer.parentElement)?.closest<HTMLElement>(".media-text");
  if (!start || !view.contains(start) || !start.contains(range.endContainer)) return;
  const before = document.createRange();
  before.selectNodeContents(start);
  before.setEnd(range.startContainer, range.startOffset);
  const offset = before.toString().length;
  const quote = range.toString();
  if (!quote.trim()) return;
  const page = Number(start.dataset.page);
  return {
    kind: "text", page, label: `第 ${page} 页 · ${quote.slice(0, 36)}`,
    quote: quote.slice(0, 320), start: offset, end: offset + quote.length,
  };
}

async function matches(doc: PDFDocumentProxy, text: string, limit: number, cancelled: () => boolean, first?: (hit: Hit) => void) {
  const hits: Hit[] = [];
  for (let page = 1; page <= doc.numPages; page++) {
    if (cancelled()) break;
    const sheet = await doc.getPage(page);
    if (cancelled()) break;
    const { items } = await sheet.getTextContent();
    if (cancelled()) break;
    const source = items.map(item => "str" in item ? item.str : "").join("");
    for (let at = source.indexOf(text); at >= 0; at = source.indexOf(text, at + 1)) {
      hits.push({ page, start: at, end: at + text.length });
      if (hits.length === 1) first?.(hits[0]);
      if (hits.length === limit) return hits;
    }
  }
  return hits;
}

export default function PdfPreview(pane: Pane) {
  const { version, focus, align, destination, onAnnotate, onLocation, url } = pane;
  const view = useRef<HTMLDivElement>(null);
  const size = useViewport(view);
  const [pdf, setPdf] = useState<DocumentInfo>();
  const [error, setError] = useState("");
  const [page, setPage] = useState(1);
  const [pageText, setPageText] = useState<string>();
  const [zoom, setZoom] = useState<number | null>(null);
  const [mode, setMode] = useState<"read" | "pan" | "region">("read");
  const [visible, setVisible] = useState(new Set([1]));
  const [chosen, setChosen] = useState<Anchor>();
  const [query, setQuery] = useState("");
  const [hits, setHits] = useState<Hit[]>([]);
  const [index, setIndex] = useState(0);
  const [hit, setHit] = useState<Hit>();
  const [status, setStatus] = useState("");
  const generation = useRef(0);
  const annotation = useRef(0);
  const [checking, setChecking] = useState(false);
  const pan = usePan(mode === "pan");
  const scale = zoom ?? (pdf ? Math.min(2, Math.max(.03, (size.width - 16) / pdf.width)) : 1);

  useEffect(() => {
    const task = loadPdf(url);
    let active = true;
    void task.promise.then(async doc => {
      if (!active) return;
      if (doc.numPages > 3000) return setError("此 PDF 超过 3000 页，暂不支持在线阅读。");
      const { width, height } = (await doc.getPage(1)).getViewport({ scale: 1 });
      if (!Number.isFinite(width + height) || Math.min(width, height) < 1 || Math.max(width, height) > 16384) throw Error();
      if (active) setPdf({ doc, width, height });
    }).catch(reason => {
      if (active) setError(reason.name === "PasswordException" ? "此文档已加密，无法直接预览。" : "PDF 无法读取，请核对原文件。");
    });
    return () => {
      active = false;
      annotation.current++;
      generation.current++;
      void task.destroy().catch(() => {});
    };
  }, [url]);

  useEffect(() => {
    if (!pdf) return;
    const root = view.current!;
    const observer = new IntersectionObserver(entries => {
      setVisible(previous => {
        const next = new Set(previous);
        for (const entry of entries) {
          const number = Number((entry.target as HTMLElement).dataset.number);
          if (entry.isIntersecting) next.add(number);
          else next.delete(number);
        }
        return next;
      });
    }, { root, rootMargin: "240px 0px" });
    for (const element of root.children) observer.observe(element);
    const update = () => setChosen(selection(root));
    document.addEventListener("selectionchange", update);
    return () => {
      document.removeEventListener("selectionchange", update);
      observer.disconnect();
    };
  }, [pdf]);

  useEffect(() => {
    if (mode === "read") return;
    function cancel(event: KeyboardEvent) {
      if (event.key !== "Escape" || event.isComposing || !view.current?.parentElement?.contains(document.activeElement)) return;
      event.preventDefault();
      event.stopPropagation();
      setMode("read");
    }
    document.addEventListener("keydown", cancel, true);
    return () => document.removeEventListener("keydown", cancel, true);
  }, [mode]);

  const jump = useCallback((number: number, match?: Hit) => {
    const node = view.current?.children[number - 1] as HTMLElement | undefined;
    if (!node) return setStatus("此版本没有对应页。");
    view.current!.scrollTop = node.offsetTop;
    setPageText(undefined);
    setPage(number);
    setHit(match);
    setStatus("");
  }, []);

  useEffect(() => {
    if (pdf && destination) jump(destination.at);
  }, [pdf, destination, jump]);

  useEffect(() => {
    const anchor = focus?.anchor;
    generation.current++;
    setStatus("");
    setHit(undefined);
    if (!pdf || !focus || !anchor?.page) return;
    const original = focus.version_id === version.id;
    if (original || anchor.fingerprint && anchor.fingerprint === version.digest) {
      jump(anchor.page, anchor.kind === "text" && anchor.start != null && anchor.end != null ?
        { page: anchor.page, start: anchor.start, end: anchor.end } : undefined);
      onLocation?.(original ? "original" : "located");
      return;
    }
    if (anchor.target !== "unique" || !anchor.quote || anchor.quote.trim().length < 4 || anchor.start == null || anchor.end == null || anchor.end - anchor.start !== anchor.quote.length) {
      onLocation?.("uncertain");
      return;
    }
    const run = ++generation.current;
    const stale = () => run !== generation.current;
    setStatus("正在核对批注位置…");
    void matches(pdf.doc, anchor.quote, 2, stale).then(results => {
      if (stale()) return;
      if (results.length === 1) {
        jump(results[0].page, results[0]);
        onLocation?.("located");
      } else {
        setStatus("");
        onLocation?.("uncertain");
      }
    }).catch(() => {
      if (!stale()) {
        setStatus("");
        onLocation?.("uncertain");
      }
    });
    return () => { generation.current++; };
  }, [pdf, focus, version.id, version.digest, jump, onLocation]);

  async function annotate() {
    if (!pdf || checking) return;
    const anchor: Anchor = { ...(chosen ?? { kind: "page", page, label: `第 ${page} 页` }), fingerprint: version.digest };
    if (anchor.quote && anchor.quote.trim().length >= 4 && anchor.start != null && anchor.end === anchor.start + anchor.quote.length) {
      const run = ++annotation.current;
      setChecking(true);
      const hits = await matches(pdf.doc, anchor.quote, 2, () => run !== annotation.current).catch(() => []);
      if (run !== annotation.current) return;
      setChecking(false);
      if (hits.length === 1 && hits[0].page === anchor.page && hits[0].start === anchor.start) anchor.target = "unique";
    }
    onAnnotate(anchor, version.id);
  }

  async function find() {
    const text = query.trim();
    if (!pdf || !text) return;
    const run = ++generation.current;
    const stale = () => run !== generation.current;
    if (hits.length) {
      const next = (index + 1) % hits.length;
      setIndex(next);
      jump(hits[next].page, hits[next]);
      return;
    }
    setStatus("正在搜索…");
    try {
      const results = await matches(pdf.doc, text, 2000, stale, hit => {
        jump(hit.page, hit);
        setStatus("正在搜索其余页面…");
      });
      if (stale()) return;
      setHits(results);
      setIndex(0);
      if (!results.length) setStatus("未找到文字。扫描页可框选。");
      else setStatus("");
    } catch {
      if (!stale()) setStatus("部分页面无法读取，搜索未完成。");
    }
  }

  if (error) return <p role="alert">{error}</p>;
  return <>
    {pdf ? <div className="media-controls">
      <form onSubmit={event => { event.preventDefault(); jump(Number(pageText ?? page)); }}>
        <Button variant="icon" aria-label="上一页" disabled={page === 1} onClick={() => jump(page - 1)}><Icon name="back" size={16} /></Button>
        <Input className="media-page" aria-label="页码" type="number" min={1} max={pdf.doc.numPages} size="sm"
          value={pageText ?? page} onValueChange={setPageText} onBlur={() => pageText && jump(Number(pageText))} />
        <span>/ {pdf.doc.numPages}</span>
        <Button variant="icon" aria-label="下一页" disabled={page === pdf.doc.numPages} onClick={() => jump(page + 1)}><Icon name="chevronRight" size={16} /></Button>
      </form>
      {align && <Button variant="ghost" size="xs" onClick={() => align(page)}>对齐另一版</Button>}
      <ScaleControls value={scale} change={setZoom} />
      <Button variant="ghost" size="xs" aria-pressed={mode === "pan"} onClick={() => setMode(mode === "pan" ? "read" : "pan")}>平移</Button>
      <Button variant="ghost" size="xs" aria-pressed={mode === "region"} onClick={() => setMode(mode === "region" ? "read" : "region")}>
        {mode === "region" ? "取消标注" : "框选批注"}
      </Button>
      <Button variant="ghost" size="xs" disabled={checking} onMouseDown={event => event.preventDefault()} onClick={() => void annotate()}>
        {checking ? "核对选文中…" : chosen ? "批注选文" : "批注此页"}
      </Button>
      <form onSubmit={event => { event.preventDefault(); void find(); }}>
        <Input className="media-search" type="search" size="sm" aria-label="搜索 PDF" placeholder="搜索文字" value={query}
          onValueChange={value => { generation.current++; setQuery(value); setHits([]); setHit(undefined); setStatus(""); }} />
        <Button variant="ghost" type="submit" size="xs" disabled={!query.trim()}>{hits.length ? "下一处" : "搜索"}</Button>
        {hits.length > 0 && <span>{index + 1}/{hits.length}{hits.length === 2000 && "（前 2000 处）"}</span>}
      </form>
      {status && <span role="status">{status}</span>}
    </div> : <p role="status">正在读取 PDF…</p>}
    <div className="media-pdf-scroll" tabIndex={0} ref={view} {...pan} onScroll={event => {
      const root = event.currentTarget;
      const offset = root.scrollTop + Math.min(50, root.clientHeight / 4);
      let low = 0, high = root.children.length;
      while (low < high) {
        const middle = Math.floor((low + high) / 2);
        if ((root.children[middle] as HTMLElement).offsetTop <= offset) low = middle + 1;
        else high = middle;
      }
      setPage(Math.max(1, low));
    }}>
      {pdf && Array.from({ length: pdf.doc.numPages }, (_, index) => {
        const number = index + 1;
        return <div key={number} className="media-page-row" data-number={number}>
          {visible.has(number) ? <Page page={number} document={pdf} pane={pane} active={mode === "region"} scale={scale}
            finish={() => setMode("read")} hit={hit?.page === number ? hit : undefined} /> :
            <div className="media-placeholder" style={{ width: pdf.width * scale, height: pdf.height * scale }}>第 {number} 页</div>}
        </div>;
      })}
    </div>
  </>;
}
