import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import TextPreview from "./TextPreview";
import { lineAnchor, lineStarts, locateText, textAnchor } from "./textAnchor";
import type { Anchor, PreviewMark, PreviewSource } from "./preview";

function source(path: string, version = 1): PreviewSource {
  return {
    url: "/v" + version, resourceURL: key => "/snapshot/" + key,
    version: {
      id: "v" + version, version, path, artifact_id: "a", project_id: "p", member_id: "m", run_id: "r",
      channel_id: "c", source: "native", created_at: "", size: 200,
      resources: [{ path: "docs/pic.png", size: 20 }],
    },
  };
}

function files(...texts: string[]) {
  const fetch = vi.fn(async (url: string) => new Response(texts[Number(url.slice(2)) - 1]));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

const button = (name: string) => screen.getByRole("button", { name });

afterEach(() => vi.unstubAllGlobals());

describe("跨版本文本位置", () => {
  it("跨三次移动保留原文，重复、删除、截断和短词不猜测", () => {
    const text = "# 说明\r\n退款订单单独列示。\r\n余额";
    const anchor = lineAnchor(text, lineStarts(text), 2);
    expect(anchor).toMatchObject({ start: 6, end: 15, line: 2, quote: "退款订单单独列示。" });
    for (const line of [32, 9, 49]) {
      const next = "\n".repeat(line - 1) + anchor.quote + "\n新内容";
      expect(locateText(next, lineStarts(next), anchor, false)).toMatchObject({ line, start: line - 1 });
    }
    for (const next of ["重写", anchor.quote + "\n" + anchor.quote, "删除" + anchor.quote]) {
      expect(locateText(next, lineStarts(next), anchor, false)).toBeUndefined();
    }
    const twice = "连续重复行\n连续重复行";
    expect(locateText("连续重复行", [0], lineAnchor(twice, lineStarts(twice), 2), false)).toBeUndefined();
    const long = "行".repeat(500);
    expect(locateText(long, [0], lineAnchor(long, [0], 1), false)).toBeUndefined();
    expect(locateText("新内容", [0], textAnchor("内容", [0], 0, 2, "text"), false)).toBeUndefined();
  });

  it("在源码定位、扩展行号并保留版本，切换文件不沿用旧内容", async () => {
    files("const id = 1;\n\nconsole.log(id);", "不同版本");
    const onAnnotate = vi.fn();
    const { rerender } = render(<TextPreview {...source("a.ts")} onAnnotate={onAnnotate} />);
    fireEvent.click(await screen.findByRole("button", { name: "选择第 1 行" }));
    fireEvent.click(button("扩展范围"));
    fireEvent.click(button("选择第 3 行"));
    fireEvent.click(button("批注第 1 至 3 行"));
    expect(onAnnotate).toHaveBeenCalledWith(expect.objectContaining({ line: 1, endLine: 3, kind: "line" }), "v1");
    fireEvent.change(screen.getByLabelText("搜索内容"), { target: { value: "console" } });
    expect(screen.getByText("console").tagName).toBe("MARK");
    rerender(<TextPreview {...source("a.ts", 2)} onAnnotate={onAnnotate} />);
    expect(screen.queryByText("console")).toBeNull();
    expect(await screen.findByText("不同版本")).toBeVisible();
  });

  it("同一差异里旧行和新行分别批注到实际版本", async () => {
    files("原始内容\n", "后来内容\n");
    const onAnnotate = vi.fn();
    render(<TextPreview {...source("a.txt", 2)} compare={source("a.txt")} onAnnotate={onAnnotate} />);
    fireEvent.click(await screen.findByRole("button", { name: "批注 v1 第 1 行" }));
    fireEvent.click(button("批注 v2 第 1 行"));
    expect(onAnnotate.mock.calls.map(([a, id]) => [id, a.quote])).toEqual([["v1", "原始内容"], ["v2", "后来内容"]]);
  });

  it("Markdown 章节、选区、图片仅绑定当前版本，准确定位含格式的片段", async () => {
    const text = "# 概要\n\n本月 **只计净额**。\n\n![已保存](./pic.png)\n\n![外部](https://unknown.invalid/pic.png)\n\n<script>bad()</script>";
    files(text);
    const onAnnotate = vi.fn();
    const { container } = render(<TextPreview {...source("docs/guide.md")} onAnnotate={onAnnotate} />);
    const target = await screen.findByText("只计净额");
    expect(await screen.findByLabelText("章节目录")).toHaveTextContent("概要");
    expect(screen.getByAltText("已保存")).toHaveAttribute("src", "/snapshot/docs/pic.png");
    expect(container.querySelectorAll("img")).toHaveLength(1);
    expect(container.querySelector("script")).toBeNull();
    fireEvent.click(target);
    fireEvent.click(button("批注段落"));
    const paragraph = onAnnotate.mock.calls[0][0];
    expect(paragraph).toMatchObject({ line: 3, kind: "paragraph", quote: "本月 **只计净额**。" });
    const range = document.createRange();
    range.selectNodeContents(target.firstChild!);
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
    fireEvent.pointerUp(target);
    fireEvent.click(target);
    fireEvent.click(button("批注选区"));
    expect(onAnnotate.mock.calls[1][0]).toMatchObject({ quote: "只计净额", start: text.indexOf("只计净额") });
    window.getSelection()?.removeAllRanges();
  });

  it("不执行图表配置，预览拒绝后仍可查看原始语句", async () => {
    files("%%{init: {securityLevel: 'loose'}}%%\nflowchart LR\n A --> B");
    const { container } = render(<TextPreview {...source("流程.mmd")} onAnnotate={vi.fn()} />);
    await screen.findByText(/配置指令/);
    expect(container.querySelector("iframe")).toBeNull();
    fireEvent.click(button("源码"));
    await screen.findByText("A --> B");
  });

  it("不因后来读取完成覆盖当前版本", async () => {
    let resolve!: (value: Response) => void;
    const pending = new Promise<Response>(done => { resolve = done; });
    vi.stubGlobal("fetch", vi.fn().mockReturnValueOnce(pending).mockResolvedValueOnce(new Response("当前版本")));
    const onAnnotate = vi.fn();
    const { rerender } = render(<TextPreview {...source("readme.md")} onAnnotate={onAnnotate} />);
    rerender(<TextPreview {...source("readme.md", 2)} onAnnotate={onAnnotate} />);
    await screen.findByText("当前版本");
    await act(async () => { resolve(new Response("旧版")); await pending; });
    expect(screen.queryByText("旧版")).toBeNull();
  });
});

describe("只读 Notebook", () => {
  it("保留 Cell 关联、变化和 HTML 表格，丢弃脚本、外链、事件和可执行输出", async () => {
    const code = { cell_type: "code", id: "calc", source: ["print(1)"], outputs: [{ output_type: "display_data",
      data: { "text/html": "<table><tr><th>退款</th><td onclick='bad()'>100</td></tr></table><img src='/api/test'><script>bad()</script>",
        "application/javascript": "bad()" } }] };
    const text = { cell_type: "markdown", id: "guide", source: "# 指南" };
    const book = (cells: unknown[]) => JSON.stringify({ nbformat: 4, cells });
    const anchor: Anchor = { kind: "notebook", cell: "calc", label: "第 1 格" };
    const focus: PreviewMark = { id: "n", version_id: "v1", anchor };
    files(book([code, text]), book([text, { ...code, source: "print(2)" }, { ...text, id: "new" }]));
    const onAnnotate = vi.fn();
    const onLocation = vi.fn();
    const { container } = render(<TextPreview {...source("计算.ipynb", 2)} compare={source("计算.ipynb")}
      onAnnotate={onAnnotate} onLocation={onLocation} focus={focus} />);
    const current = within(await screen.findByRole("region", { name: "v2 内容" }));
    expect(current.getByText("退款")).toBeVisible();
    expect(current.getByText("100")).not.toHaveAttribute("onclick");
    expect(container.querySelector("script,img,iframe")).toBeNull();
    expect(screen.queryByText("bad()")).toBeNull();
    expect(current.getByText(/原第 1 格.*内容变化/)).toBeVisible();
    expect(current.getByText("新增")).toBeVisible();
    await waitFor(() => expect(onLocation).toHaveBeenCalledWith("located"));
    fireEvent.click(current.getByRole("button", { name: "批注第 2 格 · 输出 1" }));
    expect(onAnnotate).toHaveBeenCalledWith(expect.objectContaining({ cell: "calc", target: "output:1" }), "v2");
  });

  it("损坏文件仍可核对源码", async () => {
    files("{broken");
    render(<TextPreview {...source("bad.ipynb")} onAnnotate={vi.fn()} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("无法解析");
    fireEvent.click(button("源码"));
    await screen.findByRole("button", { name: "选择第 1 行" });
  });
});

it("按 Markdown 渲染 mkd 文档", async () => {
  files("# 月度汇总");
  render(<TextPreview {...source("docs/report.mkd")} onAnnotate={vi.fn()} />);
  expect(await screen.findByRole("heading", { name: "月度汇总" })).toBeVisible();
});
