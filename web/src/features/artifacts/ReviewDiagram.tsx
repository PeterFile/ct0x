import { useEffect, useRef, useState, type PointerEvent } from "react";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import scriptURL from "mermaid/dist/mermaid.min.js?url";
import worker from "./mermaidFrame.js?raw";
import type { Anchor } from "./preview";

type Target = { kind: "edge" | "node"; id: string; label: string; x: number; y: number; width: number; height: number };
type Graph = { url: string; targets: Target[] };
type Point = { x: number; y: number };
type Props = {
  text: string;
  line: number;
  onAnnotate: (anchor: Anchor) => void;
  focus?: Anchor;
  original?: boolean;
  onLocate?: (found: boolean) => void;
};

function validTarget(value: Target) {
  return (value?.kind === "node" || value?.kind === "edge") && typeof value.id === "string" && value.id.length <= 128 &&
    typeof value.label === "string" && value.label.length <= 90 &&
    [value.x, value.y, value.width, value.height].every(n => Number.isFinite(n) && n >= 0 && n <= 1);
}

function drawDiagram(container: HTMLElement, text: string, onReady: (result: Graph | number) => void) {
  const nonce = crypto.randomUUID();
  const frame = document.createElement("iframe");
  frame.setAttribute("sandbox", "allow-scripts");
  frame.title = "图表隔离渲染";
  frame.tabIndex = -1;
  frame.srcdoc = `<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-${nonce}'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'"><main></main>
    <script nonce="${nonce}" src="${scriptURL}"></script><script nonce="${nonce}">${worker}</script>`;
  const { port1, port2 } = new MessageChannel();
  const timer = window.setTimeout(() => {
    dispose();
    onReady(0);
  }, 15000);
  function dispose() {
    clearTimeout(timer);
    port1.close();
    frame.remove();
  }
  port1.onmessage = ({ data }) => {
    dispose();
    if (typeof data?.svg !== "string" || data.svg.length > 4_000_000 || !Array.isArray(data.targets) || data.targets.length > 1000) {
      onReady(Number.isInteger(data?.line) ? Math.min(text.split("\n").length, data.line) : 0);
      return;
    }
    try {
      const url = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(data.svg);
      onReady({ url, targets: data.targets.filter(validTarget) });
    } catch {
      onReady(0);
    }
  };
  frame.onload = () => frame.contentWindow?.postMessage(text, "*", [port2]);
  container.append(frame);
  return dispose;
}

function point(event: PointerEvent<HTMLElement>): Point {
  const box = event.currentTarget.getBoundingClientRect();
  const clamp = (n: number) => Math.min(1, Math.max(0, n));
  return { x: clamp((event.clientX - box.x) / box.width), y: clamp((event.clientY - box.y) / box.height) };
}

export default function ReviewDiagram({ text, line, onAnnotate, focus, original, onLocate }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const drag = useRef<Point | undefined>(undefined);
  const [graph, setGraph] = useState<Graph | number>();
  const [scale, setScale] = useState(1);
  const [select, setSelect] = useState(false);
  const [area, setArea] = useState<Anchor>();
  const rejected = text.length > 32000 || /%%\s*\{|^\s*---/m.test(text);
  useEffect(() => {
    if (!rejected && box.current) return drawDiagram(box.current, text, setGraph);
  }, [text, rejected]);

  const targets = typeof graph === "object" ? graph.targets : [];
  const matching = focus && targets.filter(t => t.kind === focus.kind && (original
    ? t.x === focus.x && t.y === focus.y || !!t.id && t.id === focus.target
    : !!t.id && t.id === focus.target && t.label === focus.quote));
  const picked = matching?.length === 1 ? matching[0] : undefined;
  const shown = area ?? (focus?.kind === "region" && original ? focus : undefined);
  useEffect(() => {
    if (focus && (graph !== undefined || rejected)) {
      const found = !!picked || !!(original && focus.kind === "region" && typeof graph === "object");
      onLocate?.(found);
      if (found) box.current?.querySelector("[data-picked], .artifact-diagram-image > span")?.scrollIntoView?.({ block: "center", inline: "center" });
    }
  }, [focus, graph, picked, original, onLocate, rejected]);

  function choose(t: Target) {
    onAnnotate({ kind: t.kind, line, target: t.id || undefined, quote: t.label, x: t.x, y: t.y,
      label: `第 ${line} 行图表 · ${t.kind === "edge" ? "连接" : "节点"} ${t.label || t.id}` });
  }
  return <div className="artifact-diagram" ref={box} data-diagram={line}>
    {rejected ? <p>图表包含配置指令或超出安全预览上限，请查看第 {line} 行源码。</p> :
      graph === undefined ? <p role="status">正在绘图…</p> :
      typeof graph === "number" ? <p role="alert">图表无法绘制，请检查第 {line + Math.max(0, graph - 1)} 行附近的语法。</p> :
      <>
        <div className="artifact-read-tools">
          <Button size="xs" variant="ghost" aria-label="缩小图表" disabled={scale <= .5} onClick={() => setScale(scale - .25)}>−</Button>
          <Button size="xs" variant="ghost" aria-label="适应宽度" onClick={() => setScale(1)}>{Math.round(scale * 100)}%</Button>
          <Button size="xs" variant="ghost" aria-label="放大图表" disabled={scale >= 4} onClick={() => setScale(scale + .25)}>+</Button>
          <Button size="xs" variant="ghost" aria-pressed={select} onClick={() => { setSelect(!select); setArea(undefined); }}>框选区域</Button>
          {!!targets.length && <Select aria-label="批注图表对象" value="" onChange={event => choose(targets[Number(event.target.value)])}
            options={[{ value: "", label: "节点和连接", disabled: true }, ...targets.map((t, i) => ({ value: String(i), label: (t.kind === "edge" ? "连接 " : "节点 ") + (t.label || t.id) }))]} />}
        </div>
        <div className="artifact-diagram-canvas">
          <div className="artifact-diagram-image" style={{ width: scale * 100 + "%" }} data-select={select}
            onPointerDown={event => {
              if (event.button !== 0 || (event.target as Element).closest("button")) return;
              event.currentTarget.setPointerCapture(event.pointerId);
              drag.current = point(event);
            }}
            onPointerMove={event => {
              const d = drag.current;
              if (!d) return;
              const p = point(event);
              const el = event.currentTarget;
              if (!select) {
                el.parentElement!.scrollLeft += (d.x - p.x) * el.clientWidth;
                el.parentElement!.scrollTop += (d.y - p.y) * el.clientHeight;
              } else setArea({ kind: "region", label: `第 ${line} 行图表区域`, line, x: Math.min(d.x, p.x), y: Math.min(d.y, p.y),
                width: Math.abs(d.x - p.x), height: Math.abs(d.y - p.y) });
            }}
            onPointerCancel={() => { drag.current = undefined; setArea(undefined); }}
            onPointerUp={() => {
              if (drag.current && select && area?.width && area.height) {
                onAnnotate(area);
                setSelect(false);
              }
              drag.current = undefined;
              setArea(undefined);
            }}>
            <img src={graph.url} alt="Mermaid 图表" draggable={false} onError={() => setGraph(0)} />
            {!select && targets.map((t, index) => <button key={index} type="button" aria-label={`批注${t.kind === "node" ? "节点" : "连接"} ${t.label}`}
              data-picked={t === picked || undefined} data-edge={t.kind === "edge" || undefined}
              style={{ left: t.x * 100 + "%", top: t.y * 100 + "%", width: t.width * 100 + "%", height: t.height * 100 + "%" }} onClick={() => choose(t)} />)}
            {shown && <span style={{ left: shown.x! * 100 + "%", top: shown.y! * 100 + "%", width: shown.width! * 100 + "%", height: shown.height! * 100 + "%" }} />}
          </div>
        </div>
      </>}
  </div>;
}
