import { runInNewContext } from "node:vm";
import { expect, it } from "vitest";
import review from "./htmlReview.js?raw";
import type { Anchor } from "./preview";

function page() {
  const doc = document.implementation.createHTMLDocument();
  const paragraph = doc.createElement("p");
  paragraph.id = "requirements";
  paragraph.scrollIntoView = () => {};
  doc.body.append(paragraph);
  const range = doc.createRange.bind(doc);
  doc.createRange = () => Object.assign(range(), {
    getClientRects: () => [{}],
    getBoundingClientRect(this: Range) {
      return { left: this.startOffset, top: 0, width: this.toString().length, height: 1 };
    },
  });
  const selected = doc.createRange();
  const port = {} as MessagePort;
  const events: { anchor?: Anchor; status?: string }[] = [];
  let confirm: (event: object) => void;
  runInNewContext(review + "\nreview(port, send)", {
    port, send: (event: object) => events.push(event),
    document: doc, Node, NodeFilter, CSS: { escape: String }, scrollX: 0, scrollY: 0,
    getSelection: () => ({ rangeCount: 1, getRangeAt: () => selected, removeAllRanges: () => {} }),
    addEventListener(name: string, listener: typeof confirm) {
      if (name === "keydown") confirm = listener;
    },
  });
  const dispatch = (data: object) => port.onmessage!(new MessageEvent("message", { data }));
  return {
    select(text: string, quote: string) {
      paragraph.textContent = text;
      const start = text.lastIndexOf(quote);
      selected.setStart(paragraph.firstChild!, start);
      selected.setEnd(paragraph.firstChild!, start + quote.length);
      dispatch({ type: "mode", mode: "text" });
      confirm({ isTrusted: true, key: "Enter", preventDefault() {}, stopImmediatePropagation() {} });
      return events.at(-1)!.anchor!;
    },
    locate(anchor: Anchor, text: string, same = false) {
      paragraph.textContent = text;
      dispatch({ type: "focus", same, anchor });
      return { status: events.at(-1)?.status, left: doc.querySelector<HTMLElement>("html > div")?.style.left };
    },
  };
}

it("原版可回到第二处相同选文，新版只剩第一处时不迁移批注", () => {
  const html = page();
  const original = "第一项需修改，第二项需修改。";
  const anchor = html.select(original, "需修改");
  expect(html.locate(anchor, original, true)).toEqual({ status: "original", left: original.lastIndexOf("需修改") + "px" });
  expect(html.locate(anchor, "第一项需修改。")).toEqual({ status: "uncertain", left: undefined });
  expect(html.locate(anchor, "第一项需修改。", true)).toEqual({ status: "uncertain", left: undefined });
});

it("仅迁移两版均唯一、上下文一致的完整网页选文", () => {
  const html = page();
  const original = "第一项需修改。";
  const anchor = html.select(original, "需修改");
  expect(html.locate(anchor, "上文。" + original)).toEqual({ status: "located", left: "6px" });
  for (const text of ["第二项需修改。", "第一项需修改！", original + original]) {
    expect(html.locate(anchor, text)).toEqual({ status: "uncertain", left: undefined });
  }
  const legacy = { ...anchor, fingerprint: "p" };
  expect(html.locate(legacy, original, true).status).toBe("original");
  expect(html.locate(legacy, original).status).toBe("uncertain");
  const long = "前".repeat(530);
  expect(html.locate(html.select(long, long), long.slice(0, -1) + "后", true).status).toBe("uncertain");
});
