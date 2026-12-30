import { Component, lazy, Suspense, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { artifactKind } from "./artifactKind";
import type { PreviewProps, PreviewSource } from "./preview";

const TextPreview = lazy(() => import("./TextPreview"));
const HtmlPreview = lazy(() => import("./HtmlPreview"));
const TablePreview = lazy(() => import("./TablePreview"));
const OfficePreview = lazy(() => import("./OfficePreview"));
const MediaPreview = lazy(() => import("./MediaPreview"));

class PreviewBoundary extends Component<{ children: ReactNode }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    if (this.state.failed) return <EmptyState title="无法显示此版本" description="预览出错，仍可查看来源、下载文件和添加整份文件的批注。" />;
    return this.props.children;
  }
}

function Download({ source }: { source: PreviewSource }) {
  return <a className="text-link" href={source.url} download={source.version.path.split("/").at(-1)}>
    下载 v{source.version.version} · {source.version.size.toLocaleString("zh-CN")} 字节
  </a>;
}

function Viewer(props: PreviewProps) {
  const anchor = props.focus?.anchor;
  const sourceTarget = anchor?.kind === "line" || anchor?.kind === "text" && !!anchor.line;
  const [source, setSource] = useState(sourceTarget);
  const selected = useRef(props.focus);
  useLayoutEffect(() => {
    if (selected.current === props.focus) return;
    selected.current = props.focus;
    if (anchor && anchor.kind !== "file") setSource(sourceTarget);
  }, [sourceTarget, props.focus]);
  const kind = artifactKind(props.version.path);
  const otherKind = props.compare && artifactKind(props.compare.version.path);
  if (otherKind && otherKind !== kind) return <div className="artifact-mixed">
    <div className="artifact-preview"><Viewer {...props} {...props.compare} compare={undefined} onAnnotate={anchor => props.onAnnotate(anchor, props.compare?.version.id)} /></div>
    <div className="artifact-preview"><Viewer {...props} compare={undefined} /></div>
  </div>;
  switch (kind) {
    case "html":
      return <>
        <div className="artifact-web-mode">
          <Button size="xs" variant="ghost" aria-pressed={!source} onClick={() => setSource(false)}>页面</Button>
          <Button size="xs" variant="ghost" aria-pressed={source} onClick={() => setSource(true)}>源码</Button>
        </div>
        {source ? <TextPreview {...props} mode="source" /> : <HtmlPreview {...props} />}
      </>;
    case "table": return <TablePreview {...props} />;
    case "word": case "slides": return <OfficePreview {...props} />;
    case "pdf": case "image": case "audio": case "video": return <MediaPreview {...props} />;
    case "markdown": case "text": case "notebook": case "mermaid": return <TextPreview {...props} />;
    case "other": return <EmptyState title="此格式暂不支持在线预览" description="可下载原文件，或直接对整个文件添加批注。" />;
  }
}

export default function Preview(props: PreviewProps) {
  return <>
    <PreviewBoundary>
      <Suspense fallback={<p role="status">正在准备预览…</p>}>
        <Viewer {...props} />
      </Suspense>
    </PreviewBoundary>
    <div className="artifact-downloads">
      {props.compare && <Download source={props.compare} />}
      <Download source={props} />
    </div>
  </>;
}
