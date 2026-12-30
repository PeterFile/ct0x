import { Component, type ReactNode, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createTwoFilesPatch } from "diff";
import { computeNewLineNumber, computeOldLineNumber, Decoration, Diff, Hunk, parseDiff, type HunkData } from "react-diff-view";
import { Input } from "../../ui/Input";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Highlight, MarkdownText } from "./TextContent";
import { artifactKind } from "./artifactKind";
import { lineAnchor, lineAt, lineStarts, locateText, selectedText, textAnchor } from "./textAnchor";
import NotebookReview, { readBook } from "./NotebookReview";
import ReviewDiagram from "./ReviewDiagram";
import type { Anchor, PreviewProps, PreviewSource } from "./preview";
import "react-diff-view/style/index.css";
import "../operations/worktree-review.css";
import "./text-preview.css";

type Mode = "read" | "source" | "diff";
type Props = PreviewProps & { mode?: "source" };
type Format = "markdown" | "graph" | "notebook" | "plain";
type FileView = PreviewSource & { text: string; starts: number[]; format: Format; language: string; book?: ReturnType<typeof readBook> };

const windowSize = 400;

async function loadFile(source: PreviewSource, signal: AbortSignal): Promise<FileView> {
  const ext = source.version.path.split(".").pop()!.toLowerCase();
  const kind = artifactKind(source.version.path);
  const format = kind === "markdown" ? "markdown" : kind === "mermaid" ? "graph" : kind === "notebook" ? "notebook" : "plain";
  const limit = (format === "notebook" ? 16 : 4) * 1024 * 1024;
  if (source.version.size > limit) throw new Error("文件过大，请下载原文件查看。");
  const response = await fetch(source.url, { signal, mode: "same-origin", redirect: "error" });
  if (!response.ok) throw new Error("无法打开此版本。请检查文件是否仍可访问。");
  const bytes = await response.arrayBuffer();
  if (bytes.byteLength > limit) throw new Error("文件过大，请下载原文件查看。");
  let text: string;
  try {
    text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    throw new Error("此文件不是 UTF-8 文本，请下载原文件查看。");
  }
  if (text.includes("\0")) throw new Error("此文件包含二进制内容，请下载原文件查看。");
  if (text.length > 250000 && text.split("\n", 250001).length > 250000) throw new Error("行数超过 25 万，请下载原文件查看。");
  const { version, resourceURL, url } = source;
  return { version, resourceURL, url, text, starts: lineStarts(text), format, language: ext, book: format === "notebook" ? readBook(text) : undefined };
}

function delta(old: FileView, current: FileView) {
  if (old.text.length + current.text.length > 2_000_000 || old.starts.length + current.starts.length > 80000) return;
  const patch = createTwoFilesPatch("a/version", "b/version", old.text, current.text, "", "", { maxEditLength: 2500, timeout: 250 });
  if (!patch) return;
  const previous = new Set<number>();
  const next = new Set<number>();
  let hunks: HunkData[] | undefined;
  try {
    hunks = parseDiff("diff --git a/version b/version\n" + patch)[0]?.hunks;
  } catch {
    return;
  }
  if (!hunks || hunks.reduce((count, hunk) => count + hunk.changes.length, 0) > 5000) return;
  for (const hunk of hunks) {
    for (const line of hunk.changes) {
      if (line.type === "delete") previous.add(line.lineNumber);
      if (line.type === "insert") next.add(line.lineNumber);
    }
  }
  if (!previous.size && !next.size && old.text !== current.text) return;
  return { previous, next, hunks };
}

function ReviewDiff({ old, current, hunks, onAnnotate }: {
  old: FileView; current: FileView; hunks: HunkData[]; onAnnotate: PreviewProps["onAnnotate"];
}) {
  if (!hunks.length) return <p>两个版本的源码相同。</p>;
  return <div className="workspace-file-diff worktree-review-diff artifact-review-diff">
    <Diff diffType="modify" viewType="unified" hunks={hunks} renderGutter={({ change, side }) => {
      const file = side === "old" ? old : current;
      const line = side === "old" ? computeOldLineNumber(change) : computeNewLineNumber(change);
      return line > 0 && line <= file.starts.length ?
        <button type="button" aria-label={`批注 v${file.version.version} 第 ${line} 行`}
          onClick={() => onAnnotate(lineAnchor(file.text, file.starts, line), file.version.id)}>{line}</button> : null;
    }}>
      {items => items.flatMap((hunk, index) => [
        <Decoration key={"heading" + index} contentClassName="worktree-review-range">
          <span>v{old.version.version} 第 {hunk.oldStart} 行 · v{current.version.version} 第 {hunk.newStart} 行</span>
        </Decoration>,
        <Hunk key={index} hunk={hunk} />,
      ])}
    </Diff>
  </div>;
}

function TextReader({ file, peer, older, changed, mode, props }: {
  file: FileView; peer?: FileView; older: boolean; changed?: Set<number>; mode: Mode; props: Props;
}) {
  const { text, starts, format, version, book } = file;
  const reading = mode === "read";
  const notebook = reading && format === "notebook";
  const markdown = reading && format === "markdown";
  const graph = reading && format === "graph";
  const scroll = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState("");
  const [match, setMatch] = useState(0);
  const [page, setPage] = useState(0);
  const [target, setTarget] = useState<Anchor>();
  const [headings, setHeadings] = useState<{ title: string; line: string }[]>([]);
  const [extend, setExtend] = useState(false);
  const active = props.focus;
  const original = active?.version_id === version.id;
  const focus = active?.anchor;
  const diagram = focus && ["node", "edge", "region"].includes(focus.kind) ? focus : undefined;
  useLayoutEffect(() => { setTarget(undefined); setExtend(false); }, [active?.id]);
  const location = useMemo(() => focus && !diagram && !focus.cell ? locateText(text, starts, focus, original) : undefined,
    [text, starts, focus, original, diagram]);
  const events = useRef(props);
  events.current = props;
  const annotate = useCallback((anchor: Anchor) => events.current.onAnnotate(anchor, version.id), [version.id]);
  const report = useCallback((found: boolean) => {
    if (!older) events.current.onLocation?.(found ? original ? "original" : "located" : "uncertain");
  }, [older, original]);

  const matches = useMemo(() => {
    const offsets: number[] = [];
    if (!query) return offsets;
    let at = text.indexOf(query);
    while (at >= 0 && offsets.length < 10000) {
      offsets.push(at);
      at = text.indexOf(query, at + query.length);
    }
    return offsets;
  }, [query, text]);
  const hit = matches[match];
  const hitLine = hit === undefined ? undefined : lineAt(starts, hit);
  const goTo = useCallback((line: number) => {
    if (!scroll.current) return;
    if (!markdown) setPage(Math.floor((line - 1) / windowSize));
    requestAnimationFrame(() => {
      const blocks = scroll.current?.querySelectorAll<HTMLElement>("[data-block]");
      const el = blocks && Array.from(blocks).find(item => Number(item.dataset.block) <= line && line <= Number(item.dataset.last));
      el?.scrollIntoView?.({ block: "center", inline: "nearest" });
    });
  }, [markdown]);

  useEffect(() => {
    if (!focus) return;
    if (diagram) {
      if (!graph && !markdown || markdown && !original && scroll.current?.querySelectorAll("[data-diagram]").length !== 1) report(false);
      return;
    }
    if (focus.cell && !notebook) report(false);
    if (focus.cell || focus.kind === "file") return;
    if (!["text", "paragraph", "line"].includes(focus.kind)) { report(false); return; }
    report(!!location);
    if (location?.line) goTo(location.line);
  }, [location, focus, goTo, report, diagram, markdown, original, graph, notebook]);
  useEffect(() => {
    if (!markdown) return;
    const container = scroll.current!;
    setHeadings(Array.from(container.querySelectorAll<HTMLElement>(":is(h1,h2,h3,h4,h5,h6)[data-block]"),
      el => ({ line: el.dataset.block!, title: el.textContent?.slice(0, 100) ?? "" })));
  }, [markdown, text]);
  useEffect(() => {
    if (hitLine) goTo(hitLine);
  }, [hit, hitLine, goTo]);
  const selected = target ?? location;
  useEffect(() => {
    if (!markdown) return;
    for (const el of scroll.current?.querySelectorAll<HTMLElement>("[data-block]") ?? []) {
      const from = Number(el.dataset.block);
      const to = Number(el.dataset.last);
      el.toggleAttribute("data-located", !!selected?.line && selected.line <= to && (selected.endLine ?? selected.line) >= from);
      el.toggleAttribute("data-match", !!hitLine && hitLine >= from && hitLine <= to);
    }
  }, [selected, markdown, hitLine]);

  function chooseLine(line: number, shift: boolean) {
    setTarget(lineAnchor(text, starts, (shift || extend) && target?.line ? target.line : line, line));
    setExtend(false);
  }
  function onSelect() {
    if (!scroll.current) return;
    const selection = selectedText(scroll.current, text, starts);
    if (selection) {
      setTarget(markdown ? { ...selection, target: "rendered" } : selection);
      setExtend(false);
    }
  }
  const stableDiagram = !diagram || original || graph || (text.match(/^[ \t]*(?:`{3,}|~{3,})\s*mermaid\b/gmi)?.length ?? 0) === 1;
  const lineMarks = useMemo(() => {
    const lines = new Map<number, NonNullable<Props["marks"]>>();
    for (const mark of props.marks ?? []) {
      const { line, cell } = mark.anchor;
      if (line && !cell && mark.version_id === version.id) {
        const group = lines.get(line) ?? [];
        group.push(mark);
        lines.set(line, group);
      }
    }
    return lines;
  }, [props.marks, version.id]);
  const first = page * windowSize;
  const pages = Math.ceil(starts.length / windowSize);
  return <section className="artifact-reader" aria-label={`v${version.version} 内容`} data-side={older ? "old" : "new"}>
    {peer && <div className="artifact-version-label">v{version.version} · {version.path}</div>}
    {graph ? <div className="artifact-read-scroll"><ReviewDiagram text={text} line={1} focus={diagram} original={original} onLocate={report} onAnnotate={annotate} /></div> :
      notebook ? book ? <NotebookReview source={file} book={book} peer={peer?.book} older={older} original={original} annotate={annotate}
        onLocate={report} focus={focus} /> : <p role="alert">无法解析 Notebook。请检查 v4 文件格式、单元格标识与内容大小，或查看源码。</p> :
      <>
        <div className="artifact-read-tools">
          {markdown && headings.length > 0 && <Select aria-label="章节目录" value="" onChange={e => goTo(Number(e.target.value))}
            options={[{ value: "", label: "章节", disabled: true }, ...headings.map(h => ({ value: h.line, label: h.title }))]} />}
          <div className="artifact-read-search">
            <Input aria-label="搜索内容" placeholder="搜索内容" size="sm" ref={search} value={query} clearable
              onValueChange={value => { setQuery(value); setMatch(0); }}
              onKeyDown={event => {
                if (event.key === "Enter" && !event.nativeEvent.isComposing && matches.length) {
                  event.preventDefault();
                  setMatch((match + (event.shiftKey ? -1 : 1) + matches.length) % matches.length);
                }
              }} />
          </div>
          {query && <Button size="xs" variant="ghost" aria-label="下一个匹配" disabled={!matches.length}
            onClick={() => setMatch((match + 1) % matches.length)}>{matches.length ? `${match + 1} / ${matches.length}${matches.length === 10000 ? "+" : ""}` : "无匹配"}</Button>}
          {!markdown && pages > 1 && <Select aria-label="行号范围" value={page} onChange={event => { setPage(Number(event.target.value)); scroll.current?.scrollTo?.(0, 0); }}
            options={Array.from({ length: pages }, (_, i) => ({ value: String(i), label: `第 ${i * windowSize + 1} 至 ${Math.min((i + 1) * windowSize, starts.length)} 行` }))} />}
          {target && <Button size="xs" onClick={() => { annotate(target); setTarget(undefined); setExtend(false); }}>
            {target.kind === "paragraph" ? "批注段落" : target.kind === "text" ? "批注选区" : "批注" + target.label}
          </Button>}
          {target?.kind === "line" && <Button size="xs" variant="ghost" aria-pressed={extend} onClick={() => setExtend(!extend)}>{extend ? "选择结束行" : "扩展范围"}</Button>}
        </div>
        <div className="artifact-read-scroll" ref={scroll} onPointerUp={onSelect} onKeyUp={onSelect}
          onKeyDown={event => {
            if ((event.ctrlKey || event.metaKey) && event.key === "f") {
              event.preventDefault();
              event.stopPropagation();
              search.current?.focus();
            }
            if (!markdown || event.key !== "Enter" || !(event.target instanceof HTMLElement) || !event.target.dataset.block) return;
            event.target.click();
          }}
          onClick={event => {
            if (!markdown || !window.getSelection()?.isCollapsed || !(event.target instanceof Element)) return;
            if (event.target.closest("a, button, select, .artifact-diagram")) return;
            const block = event.target.closest<HTMLElement>("[data-block]");
            if (block) setTarget(textAnchor(text, starts, Number(block.dataset.sourceStart), Number(block.dataset.sourceEnd), "paragraph"));
          }}>
          {markdown ? <MarkdownText text={text} source={file} onAnnotate={annotate} changed={changed}
            diagram={stableDiagram ? diagram : undefined} original={original} onLocate={report} selected={location} /> :
            <div className="chat-markdown artifact-code">
              {starts.slice(first, first + windowSize).map((start, index) => {
                const line = first + index + 1;
                const end = starts[line] === undefined ? text.length : starts[line] - 1;
                const content = text.slice(start, end).replace(/\r$/, "");
                const marks = lineMarks.get(line);
                const located = selected?.line && selected.line <= line && (selected.endLine ?? selected.line) >= line;
                const selection = selected?.kind === "text" && located ? selected : undefined;
                const from = hitLine === line ? hit - start : Math.max(0, (selection?.start ?? 0) - start);
                const to = hitLine === line ? from + query.length : (selection?.end ?? 0) - start;
                return <div key={line} data-block={line} data-last={line} data-changed={changed?.has(line) || undefined}
                  data-match={hitLine === line || undefined} data-located={located || undefined}>
                  <button type="button" aria-label={`选择第 ${line} 行`} aria-pressed={!!located} onClick={event => chooseLine(line, event.shiftKey)}>{line}</button>
                  <span data-source-start={start} data-source-end={end} data-source-exact>
                    {to > from ? <>{content.slice(0, from)}<mark>{content.slice(from, to)}</mark>{content.slice(to)}</> :
                      <Highlight language={file.language} text={content} />}
                  </span>
                  {marks?.map((mark, i) => <button type="button" key={mark.id} aria-label={`查看第 ${line} 行批注 ${i + 1}`} onClick={() => props.onSelectMark?.(mark.id)}>批注 {i + 1}</button>)}
                </div>;
              })}
            </div>}
        </div>
      </>}
  </section>;
}

function LoadedText({ files, props }: { files: FileView[]; props: Props }) {
  const [file, older] = files;
  const canRead = props.mode !== "source" && (!older || file.format === older.format) && file.format !== "plain" && (file.format !== "markdown" || Math.max(file.text.length, older?.text.length ?? 0) <= 512000);
  const diff = useMemo(() => older ? delta(older, file) : undefined, [older, file]);
  const [mode, setMode] = useState<Mode>(canRead ? "read" : diff ? "diff" : "source");
  useEffect(() => {
    if (!props.focus) return;
    const { kind, cell } = props.focus.anchor;
    if (kind === "file") return;
    setMode(canRead && (cell || props.focus.anchor.target === "rendered" || ["paragraph", "node", "edge", "region"].includes(kind)) ? "read" : "source");
  }, [props.focus, canRead]);
  return <div className="artifact-text">
    {(canRead || older) && <div className="artifact-read-tools">
      <SegmentedControl<Mode> label="阅读方式" compact value={mode} onChange={setMode}
        items={[...(canRead ? [{ value: "read" as const, label: "预览" }] : []), { value: "source", label: "源码" },
          ...(older ? [{ value: "diff" as const, label: "差异", disabled: !diff }] : [])]} />
      {older && <span>{diff ? `+${diff.next.size} · −${diff.previous.size} 行` : "内容较多，已改用双版阅读。"}</span>}
    </div>}
    {!canRead && file.format === "markdown" && <p>文档较大或版本格式不同，仅展示源码。</p>}
    {mode === "diff" && older && diff ?
      <ReviewDiff old={older} current={file} hunks={diff.hunks} onAnnotate={props.onAnnotate} /> :
      <div className="artifact-text-panes">
        {older && <TextReader key={older.version.id + mode + "old"} file={older} peer={file} older changed={diff?.previous} mode={mode} props={props} />}
        <TextReader key={file.version.id + mode} file={file} peer={older} older={false} changed={diff?.next} mode={mode} props={props} />
      </div>}
  </div>;
}

class ReadBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() { return { failed: true }; }

  render() {
    return this.state.failed ? <p role="alert">内容过于复杂或格式异常，请下载原文件查看。</p> : this.props.children;
  }
}

function OpenText(props: Props) {
  const [files, setFiles] = useState<FileView[]>();
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    Promise.all([props, ...(props.compare ? [props.compare] : [])].map(item => loadFile(item, controller.signal))).then(items => {
      if (!controller.signal.aborted) setFiles(items);
    }).catch(reason => {
      if (!controller.signal.aborted) setError(reason instanceof TypeError ? "无法读取文件内容，请重新打开。" : reason.message);
    });
    return () => controller.abort();
  }, []);
  if (error) return <p role="alert">{error}</p>;
  if (!files) return <p role="status">正在读取内容…</p>;
  return <ReadBoundary><LoadedText files={files} props={props} /></ReadBoundary>;
}

export default function TextPreview(props: Props) {
  return <OpenText key={JSON.stringify([props.url, props.compare?.url, props.mode])} {...props} />;
}
