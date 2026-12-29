import { t } from "../../i18n/chat";
import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { createPortal } from "react-dom";
import { Button } from "../../ui/Button";
import { useReduce } from "../../ui/useReduce";
import "./selection-toolbar.css";

type Excerpt = { text: string; rect: DOMRect };

export function SelectionToolbar({ list, onCopy }: {
  list: RefObject<HTMLElement | null>;
  onCopy: (text: string) => void;
}) {
  const [excerpt, setExcerpt] = useState<Excerpt>();
  const toolbar = useRef<HTMLDivElement>(null);
  const reduce = useReduce();

  useEffect(() => {
    const viewport = list.current;
    if (!viewport) return;
    const controller = new AbortController();
    const options = { signal: controller.signal };

    function show() {
      const selection = window.getSelection();
      if (!selection || selection.rangeCount !== 1 || selection.isCollapsed) return;
      const range = selection.getRangeAt(0);
      const root = range.commonAncestorContainer;
      const element = root instanceof Element ? root : root.parentElement;
      if (!element || !viewport?.contains(element) || element.closest("button, input, textarea, [contenteditable], .chat-code-header")) return;
      const body = element.closest("[data-message] > .message-body > .chat-markdown");
      const id = body?.closest<HTMLElement>("[data-message]")?.dataset.message;
      const text = selection.toString();
      if (!id || !text.trim()) return;
      const rect = range.getBoundingClientRect();
      if (rect.height && rect.width) setExcerpt({ text, rect });
    }

    viewport.addEventListener("pointerup", event => {
      if (event.pointerType === "mouse" && event.button === 0) show();
    }, options);
    document.addEventListener("keyup", event => {
      if (event.target !== document.body && !(event.target instanceof Node && viewport.contains(event.target))) return;
      if (!event.isComposing && event.shiftKey && /^(Arrow|Home|End)/.test(event.key)) show();
    }, options);
    return () => controller.abort();
  }, [list]);

  useLayoutEffect(() => {
    const bar = toolbar.current;
    if (!excerpt || !bar) return;
    const { rect } = excerpt;
    const left = rect.left + (rect.width - bar.offsetWidth) / 2;
    const above = rect.top - bar.offsetHeight - 8;
    bar.style.left = Math.max(8, Math.min(left, window.innerWidth - bar.offsetWidth - 8)) + "px";
    bar.style.top = Math.max(8, above >= 8 ? above : Math.min(rect.bottom + 8, window.innerHeight - bar.offsetHeight - 8)) + "px";

    const controller = new AbortController();
    const options = { capture: true, signal: controller.signal };
    const close = () => setExcerpt(undefined);
    const outside = (event: Event) => {
      if (event.target instanceof Node && !bar.contains(event.target)) close();
    };
    document.addEventListener("pointerdown", outside, options);
    document.addEventListener("focusin", outside, options);
    document.addEventListener("selectionchange", () => {
      if (!bar.contains(document.activeElement) && window.getSelection()?.toString() !== excerpt.text) close();
    }, options);
    document.addEventListener("keydown", event => {
      if (event.isComposing) return;
      const inside = bar.contains(document.activeElement);
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        if (inside) list.current?.focus({ preventScroll: true });
        close();
      } else if (!inside && event.key === "Tab" && !event.shiftKey) {
        event.preventDefault();
        bar.querySelector("button")?.focus({ preventScroll: true });
      }
    }, options);
    window.addEventListener("scroll", event => {
      const target = event.target;
      if (target instanceof Node && (target.contains(list.current) || list.current?.contains(target))) close();
    }, options);
    window.addEventListener("resize", close, options);
    window.addEventListener("blur", close, { signal: controller.signal });
    return () => controller.abort();
  }, [excerpt, list]);

  if (!excerpt) return null;
  const { text } = excerpt;
  function copy(content: string) {
    if (toolbar.current?.contains(document.activeElement)) list.current?.focus({ preventScroll: true });
    setExcerpt(undefined);
    onCopy(content);
  }
  return createPortal(<div ref={toolbar} role="toolbar" aria-label={t("选文操作")} className="selection-toolbar"
    data-animate={!reduce || undefined} onMouseDown={event => event.preventDefault()}
    onKeyDown={event => {
      if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
      event.preventDefault();
      event.currentTarget.querySelector<HTMLButtonElement>("button:not(:focus)")?.focus({ preventScroll: true });
    }}>
    <Button variant="ghost" shape="rounded" size="xs" onClick={() => copy(text)}>{t("复制选文")}</Button>
    <Button variant="ghost" shape="rounded" size="xs"
      onClick={() => copy(text.replace(/\r\n?/g, "\n").replace(/^/gm, "> "))}>{t("复制为引用")}</Button>
  </div>, list.current?.closest("dialog[open]") ?? document.body);
}
