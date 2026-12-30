import type { Anchor } from "./preview";

export function lineStarts(text: string) {
  const starts = [0];
  for (let i = 0; i < text.length; i++) if (text[i] === "\n") starts.push(i + 1);
  return starts;
}

export function lineAt(starts: number[], offset: number) {
  let lo = 0;
  let hi = starts.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (starts[mid] <= offset) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

export function textAnchor(text: string, starts: number[], start: number, end: number, kind: "line" | "paragraph" | "text"): Anchor {
  const line = lineAt(starts, start);
  const endLine = lineAt(starts, Math.max(start, end - 1));
  const label = line === endLine ? `第 ${line} 行` : `第 ${line} 至 ${endLine} 行`;
  const quote = text.slice(start, Math.min(end, start + 256));
  return {
    fingerprint: quote && text.indexOf(quote) !== text.lastIndexOf(quote) ? "repeated" : undefined,
    kind, start, end, line, endLine, label,
    quote,
    before: text.slice(Math.max(0, start - 48), start),
    after: text.slice(end, end + 48),
  };
}

export function lineAnchor(text: string, starts: number[], line: number, to = line) {
  const from = starts[Math.min(line, to) - 1];
  const next = starts[Math.max(line, to)];
  const end = next === undefined ? text.length : next - (text[next - 2] === "\r" ? 2 : 1);
  return textAnchor(text, starts, from, Math.max(from, end), "line");
}

export function locateText(text: string, starts: number[], anchor: Anchor, original: boolean) {
  if (original) return anchor;
  const { quote, before, after, start, end } = anchor;
  if (!quote?.trim() || start === undefined || end === undefined || quote.length !== end - start) return;
  let at = text.indexOf(quote);
  if (at < 0) return;
  if (anchor.fingerprint === "repeated" || at !== text.lastIndexOf(quote) || quote.trim().length < 4) {
    if (!before?.trim() && !after?.trim()) return;
    const context = (before ?? "") + quote + (after ?? "");
    const pos = text.indexOf(context);
    if (pos < 0 || pos !== text.lastIndexOf(context)) return;
    at = pos + (before?.length ?? 0);
  }
  const stop = at + quote.length;
  if (anchor.kind === "line" && ((at > 0 && text[at - 1] !== "\n") || (stop < text.length && !/[\n\r]/.test(text[stop])))) return;
  return { ...anchor, start: at, end: stop, line: lineAt(starts, at), endLine: lineAt(starts, stop - 1) };
}

function bound(container: HTMLElement, node: Node, offset: number, end: boolean) {
  const element = node instanceof Element ? node : node.parentElement;
  const wrapper = element?.closest<HTMLElement>("[data-source-start]");
  if (!wrapper || !container.contains(wrapper)) return;
  const from = Number(wrapper.dataset.sourceStart);
  const to = Number(wrapper.dataset.sourceEnd);
  if (!Number.isInteger(from) || !Number.isInteger(to)) return;
  if (!wrapper.hasAttribute("data-source-exact")) return end ? to : from;
  const range = document.createRange();
  range.setStart(wrapper, 0);
  range.setEnd(node, offset);
  return from + range.toString().length;
}

export function selectedText(container: HTMLElement, text: string, starts: number[]) {
  const selection = window.getSelection();
  if (!selection?.rangeCount || selection.isCollapsed) return;
  const range = selection.getRangeAt(0);
  const start = bound(container, range.startContainer, range.startOffset, false);
  const end = bound(container, range.endContainer, range.endOffset, true);
  if (start === undefined || end === undefined || end <= start || end > text.length) return;
  const anchor = textAnchor(text, starts, start, end, "text");
  const visible = selection.toString().trim();
  if (visible && visible !== anchor.quote) anchor.label += `「${visible.slice(0, 48)}」`;
  return anchor;
}
