import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Button } from "../../ui/Button";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { loadHtmlBundle, type HtmlBundle } from "./htmlBundle";
import frameScript from "./htmlFrame.js?raw";
import reviewScript from "./htmlReview.js?raw";
import type { Anchor, PreviewProps } from "./preview";
import "./html-preview.css";

const choices = [
  { label: "操作", value: "browse" },
  { label: "选元素", value: "element" },
  { label: "选文字", value: "text" },
  { label: "框选", value: "region" },
] as const;
type Mode = typeof choices[number]["value"];

function header(frames: string) {
  return `<!doctype html><meta charset="utf-8"><meta name="referrer" content="no-referrer">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; frame-src ${frames};
      script-src blob: 'unsafe-inline'; style-src blob: 'unsafe-inline'; font-src data: blob:; img-src data: blob:;
      media-src data: blob:; connect-src data: blob:; worker-src 'none'; form-action 'none'; base-uri https://snapshot.invalid">`;
}

const documentSource = header("'none'") + "<script>" + reviewScript + frameScript + "</script>";
const sandbox = header("blob:") + `
  <style>html, body, iframe { width: 100%; height: 100%; border: none; margin: 0; display: block }</style>
  <iframe title="网页内容" sandbox="allow-scripts" referrerpolicy="no-referrer"></iframe>
  <script>
    addEventListener("message", event => {
      if (event.source === parent) frames[0].postMessage(event.data, "*", event.ports);
    }, { once: true });
    const content = ${JSON.stringify(documentSource).replaceAll("<", "\\u003c")};
    document.querySelector("iframe").src = URL.createObjectURL(new Blob([content], { type: "text/html" }));
  </script>`;

function validAnchor(value: Anchor | undefined, mode: Mode): value is Anchor {
  if (!value || mode === "browse" || value.kind !== mode || typeof value.label !== "string" || value.label.length > 100) return false;
  if (value.kind === "region") {
    const { x, y, width, height } = value;
    return [x, y, width, height].every(n => n !== undefined && Number.isFinite(n) && n >= 0 && n <= 1);
  }
  return typeof value.target === "string" && value.target.length <= 512 &&
    typeof value.quote === "string" && value.quote.length <= 512;
}

type PageProps = PreviewProps & { mode: Mode; reset: () => void };

function HtmlPage(props: PageProps) {
  const { mode, version, focus } = props;
  const [bundle, setBundle] = useState<HtmlBundle>();
  const [ready, setReady] = useState(false);
  const [failure, setFailure] = useState("");
  const [incomplete, setIncomplete] = useState(false);
  const [retry, setRetry] = useState(0);
  const port = useRef<MessagePort | null>(null);
  const latest = useRef(props);
  const ticket = useRef(0);
  useLayoutEffect(() => { latest.current = props; });

  useEffect(() => {
    const controller = new AbortController();
    loadHtmlBundle(latest.current, controller.signal).then(result => {
      if (!controller.signal.aborted) setBundle(result);
    }, error => {
      if (!controller.signal.aborted) setFailure(error instanceof Error && error.constructor === Error
        ? error.message : "无法读取网页，请重试。");
    });
    return () => {
      controller.abort();
      port.current?.close();
      port.current = null;
    };
  }, [retry]);

  useEffect(() => {
    if (!bundle || ready) return;
    const timer = window.setTimeout(() => setFailure("网页未能启动，请重试或查看源码。"), 20000);
    return () => clearTimeout(timer);
  }, [bundle, ready]);

  useEffect(() => {
    if (ready) port.current?.postMessage({ type: "mode", mode });
  }, [mode, ready]);

  useEffect(() => {
    ticket.current++;
    if (!ready) return;
    if (!focus) {
      port.current?.postMessage({ type: "clear" });
      return;
    }
    const same = version.id === focus.version_id;
    if (!["element", "region", "text"].includes(focus.anchor.kind) || !focus.anchor.fingerprint) {
      port.current?.postMessage({ type: "clear" });
      latest.current.onLocation?.("uncertain");
      return;
    }
    port.current?.postMessage({ type: "focus", ticket: ticket.current, same, anchor: focus.anchor });
  }, [version.id, focus, ready]);

  function connect(frame: HTMLIFrameElement) {
    if (!frame.contentWindow || !bundle || port.current) return;
    const { port1, port2 } = new MessageChannel();
    port.current = port1;
    port1.onmessage = ({ data }) => {
      if (port.current !== port1) return;
      const current = latest.current;
      switch (data?.type) {
        case "ready": setReady(true); break;
        case "failed": setFailure("网页无法运行，请检查文件内容。"); break;
        case "incomplete": setIncomplete(true); break;
        case "cancel": current.reset(); break;
        case "anchor":
          if (validAnchor(data.anchor, current.mode)) {
            current.reset();
            current.onAnnotate(data.anchor, version.id);
          }
          break;
        case "location":
          if (data.ticket === ticket.current && ["original", "located", "uncertain"].includes(data.status)) {
            current.onLocation?.(data.status);
          }
      }
    };
    frame.contentWindow.postMessage(bundle, "*", [port2]);
  }

  return <section className="artifact-html-page" aria-label={`网页第 ${version.version} 版`}>
    {props.compare && <small>第 {version.version} 版</small>}
    {failure ? <div role="alert">
      {failure}
      <Button variant="outline" size="sm" onClick={() => {
        setFailure("");
        setReady(false);
        setIncomplete(false);
        setBundle(undefined);
        setRetry(n => n + 1);
      }}>重试</Button>
    </div> : <>
      {!ready && <span role="status">正在打开网页…</span>}
      {(incomplete || bundle?.incomplete) && <span role="status">部分资源缺失、已阻止联网或脚本未能运行。</span>}
      {bundle && <iframe title={`网页预览 · 第 ${version.version} 版`} sandbox="allow-scripts" referrerPolicy="no-referrer"
        allow="camera 'none'; microphone 'none'; geolocation 'none'; clipboard-read 'none'; clipboard-write 'none'; fullscreen 'none'"
        srcDoc={sandbox} onLoad={e => connect(e.currentTarget)} />}
    </>}
  </section>;
}

export default function HtmlPreview(props: PreviewProps) {
  const [mode, setMode] = useState<Mode>("browse");
  const { compare, focus, marks, onSelectMark } = props;
  const oldFocus = compare && focus?.version_id === compare.version.id;
  const reset = () => setMode("browse");
  const pageMarks = marks?.filter(mark => ["element", "region", "text"].includes(mark.anchor.kind) && mark.anchor.fingerprint &&
    (mark.version_id === props.version.id || mark.version_id === compare?.version.id));

  return <div className="artifact-html">
    <div className="artifact-html-actions">
      <SegmentedControl compact label="网页批注方式" items={choices} value={mode} onChange={setMode} />
      {onSelectMark && pageMarks && pageMarks.length > 0 &&
        <select aria-label="定位网页批注" value={focus?.id ?? ""} onChange={e => onSelectMark(e.target.value)}>
          <option value="" disabled>网页批注</option>
          {pageMarks.map(mark => <option key={mark.id} value={mark.id}>
            {compare && (mark.version_id === compare.version.id ? "旧版 · " : "新版 · ")}{mark.anchor.label}
          </option>)}
        </select>}
    </div>
    <div className="artifact-html-pages">
      {compare && <HtmlPage key={compare.url} {...props} {...compare} mode={mode} reset={reset} focus={oldFocus ? focus : undefined} />}
      <HtmlPage key={props.url} {...props} mode={mode} reset={reset} focus={oldFocus ? undefined : focus} />
    </div>
  </div>;
}
