import { createElement, memo, useMemo, type ReactNode } from "react";
import type { Element, ElementContent, Root, RootContent } from "hast";
import { common, createLowlight } from "lowlight";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import rehypeHighlight from "rehype-highlight";
import { TableScroll } from "../../ui/TableScroll";
import type { Anchor, PreviewSource } from "./preview";
import ReviewDiagram from "./ReviewDiagram";

const syntax = createLowlight(common);
const aliases: Record<string, string> = {
  tsx: "ts", jsx: "js", mjs: "js", cjs: "js", rs: "rust", h: "c", hpp: "cpp",
  sh: "bash", toml: "ini", mdx: "md", mmd: "txt", ipynb: "json", html: "xml",
};

function token(node: RootContent, i: number): ReactNode {
  if (node.type === "text") return node.value;
  if (node.type === "element") return <span key={i} className={Array.isArray(node.properties.className) ? node.properties.className.join(" ") : ""}>
    {node.children.map(token)}
  </span>;
}

export const Highlight = memo(function Highlight({ text, language }: { text: string; language: string }) {
  const name = Object.hasOwn(aliases, language) ? aliases[language] : language;
  if (text.length <= 5000 && syntax.registered(name)) {
    try {
      return <>{syntax.highlight(name, text).children.map(token)}</>;
    } catch {}
  }
  return <>{text}</>;
});

type MarkdownProps = {
  text: string;
  source: PreviewSource;
  onAnnotate: (anchor: Anchor) => void;
  diagram?: Anchor;
  original?: boolean;
  onLocate?: (found: boolean) => void;
  changed?: Set<number>;
  selected?: Anchor;
  allowGraphs?: boolean;
};

function relativeURL(source: PreviewSource, url: string) {
  if (!url || /^[a-z][\w+.-]*:|^[\\/]|[\\\u0000-\u001f]/i.test(url)) return;
  try {
    const file = source.version.path.split("/").map(encodeURIComponent).join("/");
    const path = decodeURIComponent(new URL(url, "https://snapshot.invalid/" + file).pathname.slice(1));
    if (source.version.resources?.some(r => r.path === path && !r.unavailable)) return source.resourceURL(path);
  } catch {}
}

function annotateSource(text: string, changed?: Set<number>, selected?: Anchor) {
  return () => (tree: Root) => {
    let diagrams = 0;
    function index(child: RootContent) {
      if (child.type !== "element") return;
      const pos = child.position;
      if (pos && /^(p|li|h[1-6]|th|td|pre|blockquote)$/.test(child.tagName)) {
        Object.assign(child.properties, {
          "data-block": pos.start.line, "data-last": pos.end.line, "data-source-start": pos.start.offset,
          "data-source-end": pos.end.offset, tabIndex: 0,
        });
        if (changed) {
          for (let i = pos.start.line; i <= pos.end.line; i++) {
            if (changed.has(i)) {
              child.properties["data-changed"] = "true";
              break;
            }
          }
        }
      }
      if (child.tagName === "code" || child.tagName === "pre") {
        const code = child.tagName === "pre" ? child.children[0] : child;
        if (code?.type === "element" && Array.isArray(code.properties.className) && code.properties.className.includes("language-mermaid")) {
          child.properties["data-diagram-index"] = ++diagrams;
        } else if (code?.type === "element" && code.children[0]?.type === "text" && pos?.start.offset !== undefined) {
          const value = code.children[0].value;
          const raw = text.slice(pos.start.offset, pos.end.offset);
          const offset = raw.indexOf(value);
          if (offset !== -1 && offset === raw.lastIndexOf(value)) {
            code.properties["data-source-exact"] = "true";
            code.properties["data-source-start"] = pos.start.offset + offset;
            code.properties["data-source-end"] = pos.start.offset + offset + value.length;
          }
        }
        return;
      }
      child.children = child.children.map((item): ElementContent => {
        const from = item.position?.start.offset;
        const to = item.position?.end.offset;
        if (item.type === "text" && from !== undefined && to !== undefined && item.value) {
          const raw = text.slice(from, to);
          const offset = raw.indexOf(item.value);
          const exact = offset !== -1 && raw.lastIndexOf(item.value) === offset;
          const children: ElementContent[] = [item];
          if (exact && selected?.kind === "text" && selected.start !== undefined && selected.end !== undefined) {
            const start = Math.max(0, selected.start - from - offset);
            const end = Math.min(item.value.length, selected.end - from - offset);
            if (end > start) {
              children.splice(0, 1,
                { type: "text", value: item.value.slice(0, start) },
                { type: "element", tagName: "mark", properties: {}, children: [{ type: "text", value: item.value.slice(start, end) }] },
                { type: "text", value: item.value.slice(end) });
            }
          }
          return { type: "element", tagName: "span", properties: {
            "data-source-start": exact ? from + offset : from, "data-source-end": exact ? from + offset + item.value.length : to,
            "data-source-exact": exact ? "true" : undefined,
          }, children };
        }
        index(item);
        return item;
      });
    }
    tree.children.forEach(index);
  };
}

function diagramCode(node?: Element) {
  const code = node?.children[0];
  if (code?.type !== "element" || !Array.isArray(code.properties.className) || !code.properties.className.includes("language-mermaid")) return;
  const raw = code.children[0];
  if (raw?.type === "text") return raw.value;
}

export function MarkdownText({ text, source, onAnnotate, diagram, original, onLocate, changed, selected, allowGraphs = true }: MarkdownProps) {
  const plugins = useMemo(() => [annotateSource(text, changed, selected), rehypeHighlight], [text, changed, selected]);
  const components = useMemo(() => ({
    pre: ({ node, children, ...props }: React.ComponentProps<"pre"> & { node?: Element }) => {
      const code = diagramCode(node);
      const index = Number(node?.properties["data-diagram-index"]);
      if (code && allowGraphs && index <= 8) {
        const line = (node?.position?.start.line ?? 0) + 1;
        return <ReviewDiagram text={code} line={line} onAnnotate={onAnnotate}
          focus={original && diagram?.line !== line ? undefined : diagram} original={original} onLocate={onLocate} />;
      }
      return <pre {...props}>{children}</pre>;
    },
  }), [onAnnotate, diagram, onLocate, original, allowGraphs]);

  return <div className="chat-markdown artifact-prose">
    <ReactMarkdown skipHtml remarkPlugins={[remarkGfm]} rehypePlugins={plugins} components={{
      ...components,
      img({ src, alt }) {
        const url = typeof src === "string" && relativeURL(source, src);
        return url ? <img loading="lazy" src={url} alt={alt || "文档图片"} /> : <span>{alt || "图片"}（未留存）</span>;
      },
      a({ href, children }) {
        if (href && /^https?:\/\//i.test(href)) return <a href={href} target="_blank" rel="noreferrer noopener">{children}</a>;
        const url = href && relativeURL(source, href);
        return url ? <a href={url} download>{children}</a> : <span>{children}{href ? "（链接未留存）" : ""}</span>;
      },
      table({ children }) {
        return <TableScroll className="chat-table"><table>{children}</table></TableScroll>;
      },
    }}>{text}</ReactMarkdown>
  </div>;
}

const safeTags = new Set("p h1 h2 h3 h4 h5 h6 pre code em strong i b u small sub sup br hr blockquote ol ul li div span table caption thead tbody tfoot tr th td".split(" "));

export function StaticHTML({ html }: { html: string }) {
  const body = useMemo(() => {
    const template = document.createElement("template");
    template.innerHTML = html;
    let count = 0;
    function render(node: Node, i: number, depth: number): ReactNode {
      if (++count > 5000 || depth > 35) throw new Error();
      if (node.nodeType === Node.TEXT_NODE) return node.nodeValue;
      if (!(node instanceof HTMLElement)) return;
      const tag = node.localName;
      if (!safeTags.has(tag)) return;
      return createElement(tag, { key: i }, tag === "br" || tag === "hr" ? undefined :
        Array.from(node.childNodes, (child, index) => render(child, index, depth + 1)));
    }
    try {
      return Array.from(template.content.childNodes, (el, i) => render(el, i, 0));
    } catch {
      return "HTML 输出过于复杂，请查看源码。";
    }
  }, [html]);
  return <div className="artifact-prose">{body}</div>;
}
