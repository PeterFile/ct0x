function review(port, send) {
  let mode = "browse";
  let outline;
  let start;
  let focus;
  const path = element => {
    const parts = [];
    for (let node = element; node && node !== document.documentElement; node = node.parentElement) {
      if (node.id) {
        parts.unshift("#" + CSS.escape(node.id));
        break;
      }
      const index = Array.prototype.indexOf.call(node.parentElement.children, node);
      parts.unshift(node.localName + ":nth-child(" + (index + 1) + ")");
    }
    return parts.join(" > ") || "html";
  };
  const dimensions = () => {
    const root = document.documentElement;
    return { w: root.scrollWidth, h: root.scrollHeight };
  };
  function clear() {
    outline?.remove();
    outline = undefined;
  }
  function draw(x, y, w, h) {
    if (!outline) {
      outline = document.createElement("div");
      outline.style.cssText = "position:absolute;pointer-events:none;z-index:2147483647;outline:2px solid Highlight;background:color-mix(in srgb, Highlight 14%, transparent)";
      document.documentElement.append(outline);
    }
    Object.assign(outline.style, { left: x + "px", top: y + "px", width: w + "px", height: h + "px" });
  }
  function highlight(box) {
    draw(box.left + scrollX, box.top + scrollY, box.width, box.height);
  }
  const describe = el => (el.innerText || el.getAttribute("aria-label") || el.getAttribute("alt") || "").trim().slice(0, 160);
  function elementAnchor(el) {
    const target = path(el);
    const quote = describe(el);
    return { kind: "element", target, quote, fingerprint: el.localName,
      label: "网页元素 · " + (quote.slice(0, 36) || target.slice(0, 56)) };
  }
  function uniqueOffset(text, quote) {
    const first = text.indexOf(quote);
    return first >= 0 && text.indexOf(quote, first + 1) < 0 ? first : -1;
  }
  function selectText() {
    const selection = getSelection();
    if (!selection.rangeCount || selection.isCollapsed) return;
    const range = selection.getRangeAt(0);
    const node = range.commonAncestorContainer;
    const root = node.nodeType === Node.ELEMENT_NODE ? node : node.parentElement;
    const quote = range.toString();
    if (!root || !quote.trim()) return;
    const prefix = range.cloneRange();
    prefix.selectNodeContents(root);
    prefix.setEnd(range.startContainer, range.startOffset);
    const start = prefix.toString().length;
    const text = root.textContent;
    const target = path(root);
    const unique = root.id && document.querySelectorAll(target).length === 1 && uniqueOffset(text, quote) === start;
    highlight(range.getBoundingClientRect());
    send({ type: "anchor", anchor: { kind: "text", label: "网页选文 · " + quote.slice(0, 36), target,
      fingerprint: unique ? root.localName + ":unique" : root.localName, quote: quote.slice(0, 512), start, end: start + quote.length,
      before: text.slice(Math.max(0, start - 48), start), after: text.slice(start + quote.length, start + quote.length + 48) } });
  }

  function findText(el, anchor, same) {
    const { quote, start, end, before, after, fingerprint } = anchor;
    if (!quote || quote.length !== end - start) return;
    const unique = fingerprint === el.localName + ":unique";
    if (!unique && (!same || fingerprint !== el.localName)) return;
    const text = el.textContent;
    const begin = same ? start : uniqueOffset(text, quote);
    if (begin < 0 || !text.startsWith(quote, begin)) return;
    const limit = begin + quote.length;
    if (before ? !text.endsWith(before, begin) : begin !== 0) return;
    if (after ? !text.startsWith(after, limit) : limit !== text.length) return;
    const range = document.createRange();
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    let offset = 0;
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const next = offset + node.length;
      if (offset <= begin && begin < next) range.setStart(node, begin - offset);
      if (offset < limit && limit <= next) {
        range.setEnd(node, limit - offset);
        return range;
      }
      offset = next;
    }
  }
  function locate(anchor, same) {
    if (anchor.kind === "region") {
      const { w, h } = dimensions();
      if (!same || anchor.fingerprint !== w + "x" + h) return false;
      const y = anchor.y * h;
      scrollTo(anchor.x * w - innerWidth / 3, y - innerHeight / 3);
      draw(anchor.x * w, y, anchor.width * w, anchor.height * h);
      return true;
    }
    if (!anchor.target || (!same && (!anchor.target.startsWith("#") || anchor.target.includes(" > ")))) return false;
    const nodes = document.querySelectorAll(anchor.target);
    if (nodes.length !== 1) return false;
    const el = nodes[0];
    if (anchor.kind === "element" && (el.localName !== anchor.fingerprint || !same && !anchor.quote || describe(el) !== anchor.quote)) return false;
    const target = anchor.kind === "text" ? findText(el, anchor, same) : el;
    if (!target || !target.getClientRects().length) return false;
    el.scrollIntoView({ block: "center", inline: "center" });
    highlight(target.getBoundingClientRect());
    return true;
  }
  function reposition() {
    if (!focus) return;
    clear();
    let found = false;
    try {
      found = locate(focus.anchor, focus.same);
    } catch {
      clear();
    }
    send({ type: "location", ticket: focus.ticket, status: found ? (focus.same ? "original" : "located") : "uncertain" });
  }
  addEventListener("resize", reposition);
  port.onmessage = ({ data }) => {
    focus = undefined;
    clear();
    if (data.type === "mode") {
      if (mode === "text") getSelection().removeAllRanges();
      mode = data.mode;
      start = undefined;
      document.documentElement.style.touchAction = mode === "region" ? "none" : "";
      document.documentElement.style.cursor = mode === "region" ? "crosshair" : mode === "text" ? "text" : "";
      document.documentElement.style.userSelect = mode === "text" ? "text" : "";
      if (mode === "text") getSelection().removeAllRanges();
    } else if (data.type === "focus") {
      focus = data;
      reposition();
    }
  };
  function intercept(event) {
    event.stopImmediatePropagation();
    event.preventDefault();
  }
  addEventListener("keydown", event => {
    if (!event.isTrusted || event.isComposing || event.keyCode === 229) return;
    if (event.key === "Escape" && mode !== "browse") {
      intercept(event);
      send({ type: "cancel" });
    } else if (event.key === "Enter" && mode === "text") {
      intercept(event);
      selectText();
    }
  }, true);
  addEventListener("click", event => {
    if (mode === "browse") return;
    intercept(event);
    if (event.isTrusted && mode === "element") {
      highlight(event.target.getBoundingClientRect());
      send({ type: "anchor", anchor: elementAnchor(event.target) });
    }
  }, true);
  for (const type of ["mousedown", "mouseup", "touchstart", "touchend"]) {
    addEventListener(type, event => {
      if (mode !== "browse") event.stopImmediatePropagation();
    }, true);
  }
  addEventListener("pointerdown", event => {
    if (!event.isTrusted || mode === "browse") return;
    event.stopImmediatePropagation();
    if (mode === "region") {
      event.preventDefault();
      clear();
      start = { x: event.pageX, y: event.pageY };
      document.documentElement.setPointerCapture(event.pointerId);
    }
  }, true);
  function region(event) {
    const { w, h } = dimensions();
    const dx = Math.min(w, Math.max(0, event.pageX));
    const dy = Math.min(h, Math.max(0, event.pageY));
    const x = Math.min(start.x, dx);
    const y = Math.min(start.y, dy);
    const width = Math.abs(start.x - dx);
    const height = Math.abs(start.y - dy);
    draw(x, y, width, height);
    if (width < 2 || height < 2) return;
    return { kind: "region", label: "网页区域 · " + Math.round(width) + " × " + Math.round(height),
      x: x / w, y: y / h, width: width / w, height: height / h, fingerprint: w + "x" + h };
  }
  addEventListener("pointermove", event => {
    if (!event.isTrusted || mode === "browse") return;
    event.stopImmediatePropagation();
    if (mode === "region" && start) region(event);
    if (mode === "element") highlight(event.target.getBoundingClientRect());
  }, true);
  addEventListener("pointercancel", () => { start = undefined; }, true);
  addEventListener("pointerup", event => {
    if (!event.isTrusted || mode === "browse") return;
    event.stopImmediatePropagation();
    if (mode === "text") selectText();
    if (mode === "region" && start) {
      const anchor = region(event);
      if (anchor) send({ type: "anchor", anchor });
      start = undefined;
    }
  }, true);
}
