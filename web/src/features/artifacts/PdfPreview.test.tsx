import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import PdfPreview from "./PdfPreview";
import type { PreviewMark, PreviewSource } from "./preview";

vi.mock("./pdfDocument", () => ({
  loadPdf(url: string) {
    const first = url === "/unique" ? "退款订单单独列示。" : "订单金额";
    const pages = [first, "", url === "/unique" ? "总额明细" : "退款订单单独列示。", "订单金额"];
    return {
      promise: url === "/bad" ? Promise.reject(new Error("bad file")) : Promise.resolve({
        numPages: pages.length,
        getPage: async (number: number) => ({
          getViewport: () => ({ width: 620, height: 880, userUnit: 1 }),
          getTextContent: async () => ({ items: [{ str: pages[number - 1] }] }),
          streamTextContent: () => pages[number - 1],
          render: () => ({ promise: Promise.resolve(), cancel() {} }),
          cleanup() {},
        }),
      }),
      destroy: async () => {},
    };
  },
  TextLayer: class {
    constructor({ container, textContentSource }: { container: HTMLElement; textContentSource: string }) {
      container.textContent = textContentSource;
    }
    render() { return Promise.resolve(); }
    cancel() {}
  },
}));

const sample: PreviewSource = {
  version: {
    id: "v2", version: 2, path: "报告.pdf", digest: "v2-digest", size: 200,
    artifact_id: "asset", project_id: "p", channel_id: "c", member_id: "m",
    run_id: "r", source: "native", created_at: "2026-01-03",
  },
  url: "/v2", resourceURL: () => "",
};

function note(quote: string): PreviewMark {
  return { id: quote, version_id: "v1", anchor: { kind: "text", target: "unique", page: 1, label: quote, start: 0, end: quote.length, quote } };
}

describe("审阅 PDF", () => {
  beforeEach(() => {
    const createRange = document.createRange.bind(document);
    if (!("getClientRects" in Range.prototype)) {
      vi.spyOn(document, "createRange").mockImplementation(() => Object.assign(createRange(), { getClientRects: () => [] }));
    }
    vi.stubGlobal("IntersectionObserver", class {
      observe() {}
      disconnect() {}
    });
  });
  afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); });

  it("唯一选文跨页移动后定位到新页，重复内容保留原位置并报告不确定", async () => {
    const onLocation = vi.fn();
    const props = { ...sample, onLocation, onAnnotate: vi.fn() };
    const { rerender } = render(<PdfPreview {...props} focus={note("退款订单单独列示。")} />);
    await waitFor(() => expect(onLocation).toHaveBeenLastCalledWith("located"));
    expect(screen.getByLabelText("页码")).toHaveValue(3);
    rerender(<PdfPreview {...props} focus={note("订单金额")} />);
    await waitFor(() => expect(onLocation).toHaveBeenLastCalledWith("uncertain"));
    expect(screen.getByLabelText("页码")).toHaveValue(3);
  });

  it("原版选文唯一时记录依据，再到另一个版本核对", async () => {
    const onAnnotate = vi.fn();
    const onLocation = vi.fn();
    const { unmount } = render(<PdfPreview {...sample} url="/unique" onAnnotate={onAnnotate} />);
    const range = document.createRange();
    range.selectNodeContents(await screen.findByText("退款订单单独列示。"));
    const selected = window.getSelection()!;
    selected.removeAllRanges();
    selected.addRange(range);
    fireEvent(document, new Event("selectionchange"));
    fireEvent.click(await screen.findByRole("button", { name: "批注选文" }));
    await waitFor(() => expect(onAnnotate).toHaveBeenCalledTimes(1));
    const anchor = onAnnotate.mock.calls[0][0];
    expect(anchor).toMatchObject({ target: "unique", page: 1, start: 0, quote: "退款订单单独列示。" });
    selected.removeAllRanges();
    unmount();
    render(<PdfPreview {...sample} version={{ ...sample.version, id: "v3", digest: "changed" }}
      focus={{ id: "saved", version_id: "v2", anchor }} onAnnotate={onAnnotate} onLocation={onLocation} />);
    await waitFor(() => expect(onLocation).toHaveBeenLastCalledWith("located"));
    expect(screen.getByLabelText("页码")).toHaveValue(3);
  });

  it("原文重复或选文来源未证实时，不把新版唯一剩余文本视为目标", async () => {
    const onAnnotate = vi.fn();
    const onLocation = vi.fn();
    const { rerender } = render(<PdfPreview {...sample} onAnnotate={onAnnotate} />);
    const layer = (await screen.findAllByText("订单金额"))[0];
    const range = document.createRange();
    range.selectNodeContents(layer);
    const selection = window.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
    fireEvent(document, new Event("selectionchange"));
    fireEvent.click(await screen.findByRole("button", { name: "批注选文" }));
    await waitFor(() => expect(onAnnotate).toHaveBeenCalledTimes(1));
    expect(onAnnotate.mock.calls[0][0]).toMatchObject({ kind: "text", quote: "订单金额", page: 1 });
    expect(onAnnotate.mock.calls[0][0].target).toBeUndefined();
    selection.removeAllRanges();
    const unverified = note("退款订单单独列示。");
    delete unverified.anchor.target;
    rerender(<PdfPreview {...sample} onAnnotate={onAnnotate} onLocation={onLocation} focus={unverified} />);
    await waitFor(() => expect(onLocation).toHaveBeenLastCalledWith("uncertain"));
    expect(screen.getByLabelText("页码")).toHaveValue(1);
  });

  it("搜索跳到下一处命中，无文字层的页面也可整页批注", async () => {
    const onAnnotate = vi.fn();
    render(<PdfPreview {...sample} onAnnotate={onAnnotate} />);
    fireEvent.change(await screen.findByLabelText("搜索 PDF"), { target: { value: "订单金额" } });
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
    fireEvent.click(await screen.findByRole("button", { name: "下一处" }));
    const page = screen.getByLabelText("页码");
    expect(page).toHaveValue(4);
    fireEvent.change(page, { target: { value: "2" } });
    fireEvent.blur(page);
    fireEvent.click(screen.getByRole("button", { name: "批注此页" }));
    expect(onAnnotate).toHaveBeenCalledWith(expect.objectContaining({ page: 2, kind: "page" }), "v2");
  });

  it("区分文档不可读与没有匹配内容", async () => {
    render(<PdfPreview {...sample} url="/bad" onAnnotate={vi.fn()} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("PDF 无法读取");
    expect(screen.queryByLabelText("页码")).not.toBeInTheDocument();
  });
});
