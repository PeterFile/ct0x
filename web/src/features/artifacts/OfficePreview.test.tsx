import { Profiler } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { officeZip } from "../../test/officeZip";
import { readOffice } from "./officeDocument";
import OfficePreview from "./OfficePreview";
import type { Anchor, PreviewSource } from "./preview";

const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";

function word(text: string) {
  return officeZip({
    "word/document.xml": `<document xmlns:r="${rel}"><body>
      <p><pPr><pStyle val="Heading1"/></pPr><r><t>订单</t></r></p>
      ${text}
      <p><pPr><pStyle val="ListBullet"/></pPr><r><t>核对渠道</t></r></p>
      <p><r><drawing><blip r:embed="r1"/></drawing></r></p>
      <tbl><tr><tc><p><r><t>上海</t></r></p></tc><tc><p><r><t>120</t></r></p></tc></tr></tbl>
    </body></document>`,
    "word/_rels/document.xml.rels": '<Relationships><Relationship Id="r1" TargetMode="External" Target="https://example.invalid/image.png"/></Relationships>',
  });
}

function slides(titles: string[], content = "") {
  const parts: Record<string, string> = {};
  const ids = titles.map((_, i) => titles.length - i);
  parts["ppt/presentation.xml"] = `<presentation xmlns:r="${rel}"><sldIdLst>
    ${ids.map(i => `<sldId id="${i + 256}" r:id="slide${i}"/>`).join("")}</sldIdLst>
    <sldSz cx="12192000" cy="6858000"/></presentation>`;
  parts["ppt/_rels/presentation.xml.rels"] = `<Relationships>${ids.map(i =>
    `<Relationship Id="slide${i}" Target="slides/slide${i}.xml"/>`).join("")}</Relationships>`;
  titles.forEach((name, at) => {
    const i = ids[at];
    parts[`ppt/slides/slide${i}.xml`] = `<sld><spTree><sp><cNvPr id="1" name="标题"/>
      <xfrm><off x="0" y="0"/><ext cx="4200000" cy="460000"/></xfrm>
      <p><r><t>${name}</t></r></p></sp>${content}</spTree></sld>`;
    parts[`ppt/slides/_rels/slide${i}.xml.rels`] = `<Relationships><Relationship Id="notes" Target="../notesSlides/n${i}.xml"/></Relationships>`;
    parts[`ppt/notesSlides/n${i}.xml`] = `<notes><sp><ph type="body"/><p><r><t>${name}的备注</t></r></p></sp>
      <sp><ph type="sldNum"/><p><r><t>不计入备注</t></r></p></sp></notes>`;
  });
  return officeZip(parts);
}

function fixtures(files: Record<string, Uint8Array<ArrayBuffer>>) {
  const request = vi.fn(async (url: string) => new Response(files[url]));
  vi.stubGlobal("fetch", request);
  const source = (version: number, path = "report.docx"): PreviewSource => {
    const id = String(version);
    return {
      version: { id, version, path, size: files[id].length, project_id: "p", channel_id: "c", member_id: "m",
        artifact_id: "a", run_id: "r", source: "native", created_at: "" },
      url: id, resourceURL: () => "",
    };
  };
  return { source, request };
}

afterEach(() => vi.unstubAllGlobals());

describe("审阅 Word 和演示文稿", () => {
  it("显示 Word 正文、列表和表格，不请求外部图片，比较时保留批注的原版", async () => {
    const { source, request } = fixtures({
      "1": word("<p><r><t>旧口径</t></r></p>"),
      "4": word("<p><r><t>新口径</t></r></p>"),
    });
    const annotate = vi.fn();
    render(<OfficePreview {...source(4)} compare={source(1)} onAnnotate={annotate} />);
    const old = within(await screen.findByRole("region", { name: "第 1 版文档" }));
    const current = within(await screen.findByRole("region", { name: "第 4 版文档" }));
    expect(old.getByRole("heading", { name: "订单" })).toBeVisible();
    expect(current.getByRole("table")).toHaveTextContent("上海120");
    expect(current.getByText("核对渠道")).toBeVisible();
    expect(current.getByText("新口径")).toBeVisible();
    expect(current.getByText(/部分对象或图片无法显示/)).toBeVisible();
    expect(request).toHaveBeenCalledTimes(2);
    fireEvent.click(old.getByRole("button", { name: "选择段落" }));
    fireEvent.click(old.getByText("旧口径"));
    expect(annotate).toHaveBeenCalledWith(expect.objectContaining({ kind: "paragraph", quote: "旧口径", page: 1 }), "1");
  });

  it("Word 选区按唯一原文重定位，重复或删去时不附到其他位置", async () => {
    const text = "<p><r><t>退款订单</t></r><r><t>单独列示。</t></r></p>";
    const { source } = fixtures({ "1": word(text), "2": word("<p><r><t>插入</t></r></p>" + text),
      "3": word(text + text), "4": word(""),
      "5": word("<p><r><t>退款订单</t></r></p><p><r><t>单独列示。</t></r></p>"),
      "6": word("<tbl><tr><tc><p><r><t>退款订单</t></r></p></tc><tc><p><r><t>单独列示。</t></r></p></tc></tr></tbl>") });
    const annotate = vi.fn(), location = vi.fn();
    const view = render(<OfficePreview {...source(1)} onAnnotate={annotate} />);
    const range = document.createRange();
    range.setStart((await screen.findByText("退款订单")).firstChild!, 2);
    range.setEnd(screen.getByText("单独列示。").firstChild!, 4);
    const sel = document.getSelection()!;
    sel.removeAllRanges();
    sel.addRange(range);
    fireEvent(document, new Event("selectionchange"));
    fireEvent.click(screen.getByRole("button", { name: "批注选文" }));
    const anchor: Anchor = annotate.mock.calls[0][0];
    expect(anchor.quote).toBe("订单单独列示");
    for (const v of [2, 3, 4, 5, 6]) {
      location.mockClear();
      view.rerender(<OfficePreview {...source(v)} onAnnotate={annotate} onLocation={location}
        focus={{ id: "n", version_id: "1", anchor }} />);
      await waitFor(() => expect(location).toHaveBeenCalledWith(v === 2 ? "located" : "uncertain"));
      expect(Array.from(view.container.querySelectorAll("mark")).map(m => m.textContent).join("")).toBe(v === 2 ? anchor.quote : "");
    }
  });

  it("幻灯片表格按单元格显示文字，整表批注不落到同文的普通形状", async () => {
    const table = `<graphicFrame><cNvPr id="2" name="城市表"/><graphic><graphicData>
      <a:tbl xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:tr>
        <a:tc><a:txBody><a:p><a:r><a:t>上海</a:t></a:r></a:p></a:txBody></a:tc>
        <a:tc><a:txBody><a:p><a:r><a:t>120</a:t></a:r></a:p></a:txBody></a:tc>
      </a:tr></a:tbl></graphicData></graphic></graphicFrame>`;
    const { source } = fixtures({ "1": slides(["概况"], table), "2": slides(["上海120"]) });
    const annotate = vi.fn(), location = vi.fn();
    const view = render(<OfficePreview {...source(1, "report.pptx")} onAnnotate={annotate} />);
    const cells = within(await screen.findByRole("table")).getAllByRole("cell");
    expect(cells.map(c => c.textContent)).toEqual(["上海", "120"]);
    fireEvent.click(screen.getByRole("button", { name: "选择元素" }));
    fireEvent.click(cells[0]);
    const anchor: Anchor = annotate.mock.calls[0][0];
    expect(anchor).toMatchObject({ kind: "element", quote: "上海120", page: 1 });
    view.rerender(<OfficePreview {...source(2, "report.pptx")} onAnnotate={annotate}
      focus={{ id: "n", version_id: "1", anchor }} onLocation={location} />);
    await waitFor(() => expect(location).toHaveBeenCalledWith("uncertain"));
  });

  it("跨正文和演讲者备注的选文只在原版高亮", async () => {
    const shape = "<sp><cNvPr id=\"2\"/><p><r><t>概况概况的备注</t></r></p></sp>";
    const { source } = fixtures({ "1": slides(["概况"]), "2": slides(["新标题"], shape) });
    const annotate = vi.fn(), location = vi.fn();
    const view = render(<OfficePreview {...source(1, "report.pptx")} onAnnotate={annotate} />);
    const range = document.createRange();
    range.setStart((await screen.findByText("概况")).firstChild!, 0);
    range.setEnd(screen.getByText("概况的备注").firstChild!, 5);
    const sel = document.getSelection()!;
    sel.removeAllRanges();
    sel.addRange(range);
    fireEvent(document, new Event("selectionchange"));
    fireEvent.click(screen.getByRole("button", { name: "批注选文" }));
    const anchor: Anchor = annotate.mock.calls[0][0];
    expect(anchor.quote).toBe("概况概况的备注");
    for (const v of [1, 2]) {
      view.rerender(<OfficePreview {...source(v, "report.pptx")} onAnnotate={annotate}
        focus={{ id: "n", version_id: "1", anchor }} onLocation={location} />);
      await waitFor(() => expect(location).toHaveBeenCalledWith(v === 1 ? "original" : "uncertain"));
      expect(Array.from(view.container.querySelectorAll("mark")).map(m => m.textContent).join("")).toBe(v === 1 ? anchor.quote : "");
    }
  });

  it("按演示顺序显示备注，复核移页后的意见，多个同名标题时不猜测", async () => {
    const { source } = fixtures({ "1": slides(["概况", "城市"]), "2": slides(["新增", "概况", "城市"]), "3": slides(["城市", "城市"]) });
    const annotate = vi.fn(), location = vi.fn();
    const view = render(<OfficePreview {...source(1, "report.pptx")} onAnnotate={annotate} />);
    expect(await screen.findByText("概况的备注")).toBeVisible();
    expect(screen.queryByText("不计入备注")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    expect(screen.getByText("城市的备注")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "批注本页" }));
    const anchor: Anchor = annotate.mock.calls[0][0];
    expect(anchor).toMatchObject({ page: 2, kind: "slide", quote: "城市" });
    for (const v of [2, 3]) {
      view.rerender(<OfficePreview {...source(v, "report.pptx")} onAnnotate={annotate}
        focus={{ id: "n", version_id: "1", anchor }} onLocation={location} />);
      await waitFor(() => expect(location).toHaveBeenCalledWith(v === 2 ? "located" : "uncertain"));
      expect(screen.getByRole("combobox", { name: "选择幻灯片" })).toHaveValue(v === 2 ? "3" : "1");
    }
  });

  it("拒绝带外部实体的 XML，损坏文件保留重试入口", async () => {
    const entity = officeZip({ "word/document.xml": '<!DOCTYPE root [<!ENTITY value SYSTEM "file:///none">]><root>&value;</root>' });
    await expect(readOffice(entity, false)).rejects.toThrow("文档结构");
    const { source } = fixtures({ "1": new Uint8Array([0, 1]) });
    render(<OfficePreview {...source(1)} onAnnotate={vi.fn()} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("损坏");
    expect(screen.getByRole("button", { name: "重新读取" })).toBeVisible();
  });
});

it("Word 段落刚显示时就能批注首次选区", async () => {
  const { source } = fixtures({ "1": word("<p><r><t>本期选区</t></r></p>") });
  let readOnFirstEvent: boolean | undefined;
  const annotate = vi.fn();
  const select = () => {
    const current = screen.queryByText("本期选区");
    if (!current || readOnFirstEvent !== undefined) return;
    const range = document.createRange();
    range.selectNodeContents(current);
    const selection = document.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
    const read = vi.spyOn(window, "getSelection");
    try {
      document.dispatchEvent(new Event("selectionchange"));
      readOnFirstEvent = read.mock.calls.length > 0;
    } finally {
      read.mockRestore();
    }
  };
  render(<Profiler id="preview" onRender={select}>
    <OfficePreview {...source(1)} onAnnotate={annotate} />
  </Profiler>);
  await screen.findByText("本期选区");
  expect(readOnFirstEvent).toBe(true);
  fireEvent.click(await screen.findByRole("button", { name: "批注选文" }));
  expect(annotate).toHaveBeenCalledWith(expect.objectContaining({ quote: "本期选区" }), "1");
});
