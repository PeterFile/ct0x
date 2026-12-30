import { useEffect, useEffectEvent, useMemo, useState } from "react";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { OfficeSheet } from "./OfficePage";
import { readOffice, type OfficeDocument } from "./officeDocument";
import { checkedAnchor, locateOffice, pageBlocks, slideTitle } from "./officeLocation";
import type { Anchor, PreviewProps, PreviewSource } from "./preview";

type Props = Omit<PreviewProps, "compare"> & { comparing: boolean; otherText?: ReadonlySet<string> };

function Reader({ doc, version, comparing, otherText, focus, onLocation, onAnnotate, marks, onSelectMark }: Props & { doc: OfficeDocument }) {
  const [page, setPage] = useState(1);
  const [reading, setReading] = useState(false);
  const [mode, setMode] = useState<"read" | "element" | "region">("read");
  const [selection, setSelection] = useState<Anchor>();
  const current = doc.pages[page - 1];
  const layout = reading ? undefined : current.layout;
  const paper = reading ? undefined : doc.paper;
  const original = focus?.version_id === version.id;
  const location = useMemo(() => focus && locateOffice(doc, focus.anchor, original), [doc, focus, original]);
  const notify = useEffectEvent((status: "original" | "located" | "uncertain") => onLocation?.(status));
  const label = doc.slides ? `第 ${page} 页` : `第 ${page} 节`;
  const visible = marks?.filter(m => m.version_id === version.id && m.anchor.page === page) ?? [];
  const pageName = doc.slides ? "幻灯片" : "章节";
  const change = (n: number) => {
    setPage(n);
    setMode("read");
    setSelection(undefined);
  };

  useEffect(() => {
    if (!focus) return;
    notify(location ? original ? "original" : "located" : "uncertain");
    if (location) {
      change(location.page);
      if (location.anchor.kind === "region") setReading(location.anchor.target === "article");
    }
  }, [focus?.id, location, original]);

  function annotate(anchor: Anchor) {
    onAnnotate(checkedAnchor(doc, anchor), version.id);
    setSelection(undefined);
    setMode("read");
  }

  return <section className="office-pane" aria-label={`第 ${version.version} 版${doc.slides ? "演示文稿" : "文档"}`}
    onKeyDown={event => {
      if (event.key === "Escape" && mode !== "read") {
        event.stopPropagation();
        event.preventDefault();
        setMode("read");
      }
    }}>
    <div className="office-controls">
      {comparing && <strong>第 {version.version} 版</strong>}
      {(doc.slides || doc.pages.length > 1) && <>
        <Button size="xs" variant="ghost" disabled={page === 1} onClick={() => change(page - 1)}>{doc.slides ? "上一页" : "上一节"}</Button>
        <Select aria-label={`选择${pageName}`} value={page} onChange={e => change(Number(e.target.value))}>
          {doc.pages.map(({ title }, i) => <option key={i} value={i + 1}>{i + 1} / {doc.pages.length} {title.slice(0, 28)}</option>)}
        </Select>
        <Button size="xs" variant="ghost" disabled={page === doc.pages.length} onClick={() => change(page + 1)}>{doc.slides ? "下一页" : "下一节"}</Button>
      </>}
      {(current.layout || doc.paper) && <Button size="xs" variant="outline" onClick={() => {
        setReading(!reading);
        change(page);
      }}>{reading ? "版式视图" : "阅读视图"}</Button>}
      {doc.slides && <Button size="xs" variant="ghost" onClick={() => annotate({
        kind: "slide", page, label: `${label} · ${current.title.slice(0, 48) || "整页"}`,
        quote: current.title.slice(0, 256), fingerprint: slideTitle(doc, current),
      })}>批注本页</Button>}
      <Button size="xs" variant={mode === "element" ? "secondary" : "ghost"} aria-pressed={mode === "element"}
        onClick={() => setMode(mode === "element" ? "read" : "element")}>
        {mode === "element" ? "取消选择" : doc.slides ? "选择元素" : "选择段落"}
      </Button>
      <Button size="xs" variant={mode === "region" ? "secondary" : "ghost"} aria-pressed={mode === "region"}
        onClick={() => setMode(mode === "region" ? "read" : "region")}>{mode === "region" ? "取消框选" : "区域批注"}</Button>
      {selection && mode === "read" && <Button size="xs" onPointerDown={e => e.preventDefault()}
        onClick={() => annotate(selection)}>批注选文</Button>}
    </div>
    <div className="office-hint">
      {mode === "element" ? "选择要批注的内容" : mode === "region" ? "拖动框选要修改的区域" :
        doc.slides ? (layout ? "按文件坐标排版，字体、母版和复杂效果可能不同" : "按内容顺序阅读，不还原原页布局") :
          "按正文结构阅读，分页、编号和复杂排版可能不同"}
      {doc.incomplete && "，部分对象或图片无法显示"}
      {otherText && "。底色标出另一版中未出现的完整文本块"}
    </div>
    <OfficeSheet key={page} doc={doc} otherText={otherText} page={page} label={label} mode={mode} layout={layout} paper={paper}
      focus={location?.page === page ? location.anchor : undefined} marks={visible} onSelectMark={onSelectMark}
      onSelection={setSelection} onAnnotate={annotate} />
    {visible.length > 0 && <div className="office-mark-list" aria-label="当前内容的批注">
      {visible.map((m, i) => <Button key={m.id} variant="ghost" size="xs" onClick={() => onSelectMark?.(m.id)}
        aria-label={m.anchor.label}>{i + 1} · {m.anchor.label.slice(0, 26)}</Button>)}
    </div>}
  </section>;
}

async function load({ url, version }: PreviewSource, signal: AbortSignal) {
  if (version.size > (64 << 20)) throw new Error("文档超过 64 MiB，无法在线预览");
  const response = await fetch(url, { signal, mode: "same-origin", redirect: "error" });
  if (!response.ok) throw new Error("读取历史文档失败，请检查访问权限或稍后重试");
  const bytes = new Uint8Array(await response.arrayBuffer());
  if (bytes.length !== version.size) throw new Error("文档长度与历史版本不符，请重新读取");
  return readOffice(bytes, /\.pptx$/i.test(version.path), signal);
}

function useOffice(source?: PreviewSource) {
  type Load = { url: string; data: OfficeDocument | string };
  const [state, setState] = useState<Load>();
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!source) {
      setState(undefined);
      return;
    }
    const controller = new AbortController();
    const done = (data: Load["data"]) => {
      if (!controller.signal.aborted) setState({ url: source.url, data });
    };
    load(source, controller.signal).then(done, error => done(
      error instanceof Error && /[\u4e00-\u9fff]/.test(error.message) ? error.message : "无法读取文档，请检查文件或网络连接"
    ));
    return () => controller.abort();
  }, [source?.url, attempt]);
  const data = state?.url === source?.url ? state?.data : undefined;
  const text = useMemo(() => typeof data === "object" ?
    new Set(data.pages.flatMap(p => pageBlocks(p).map(b => b.text))) : undefined, [data]);
  return { data, text, retry: () => { setState(undefined); setAttempt(n => n + 1); } };
}

function Version({ result, ...props }: Props & { result: ReturnType<typeof useOffice> }) {
  if (!result.data) return <p className="office-status" role="status">正在读取文档…</p>;
  if (typeof result.data === "string") return <p className="office-status" role="alert">第 {props.version.version} 版 · {result.data}
    <Button size="sm" variant="outline" onClick={result.retry}>重新读取</Button></p>;
  return <Reader {...props} doc={result.data} />;
}

export default function OfficePreview({ compare, ...props }: PreviewProps) {
  const current = useOffice(props);
  const previous = useOffice(compare);
  return <div className="office-preview"><div className="office-panels">
    {compare && <Version key={compare.version.id} {...props} {...compare} comparing onLocation={undefined}
      result={previous} otherText={current.text} />}
    <Version key={props.version.id} {...props} comparing={!!compare} result={current} otherText={previous.text} />
  </div></div>;
}
