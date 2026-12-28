import { useState } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { FilePreview, MessageContent, plainMessageExcerpt } from "./MessageContent";
import { stubDialogMethods } from "../../test/dialog";

stubDialogMethods();

afterEach(() => vi.unstubAllGlobals());

it("读取附件失败保留错误，可在原处重读，取得完整文件前不显示下载", async () => {
  const createObjectURL = vi.fn().mockReturnValue("blob:preview");
  const revokeObjectURL = vi.fn();
  vi.stubGlobal("URL", { createObjectURL, revokeObjectURL });
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ error: { message: "读取中断" } }, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ encoding: "utf-8", content: "字".repeat(128000) + "末尾" }));
  vi.stubGlobal("fetch", fetch);
  const reference = { url: "/api/v1/projects/p/channels/c/attachments/id/content", name: "访谈.md" };
  const view = render(<FilePreview reference={reference} onClose={vi.fn()} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("读取中断");
  expect(screen.queryByRole("link")).toBeNull();
  const retry = screen.getByRole("button", { name: "重新读取附件" });
  expect(screen.getByRole("alert")).toContainElement(retry);
  expect(retry).toHaveAttribute("type", "button");
  fireEvent.click(retry);
  const download = await screen.findByRole("link", { name: "下载附件" });
  expect(download).toHaveAttribute("download", "访谈.md");
  expect(download.parentElement).toHaveTextContent("仅显示文件开头");
  expect(document.querySelector("pre")?.textContent).toHaveLength(128000);
  expect(createObjectURL.mock.calls[0][0].size).toBe(new Blob(["字".repeat(128000) + "末尾"]).size);
  expect(fetch.mock.calls.map(([path]) => path)).toEqual([reference.url, reference.url]);
  view.unmount();
  expect(revokeObjectURL).toHaveBeenCalledWith("blob:preview");
});

it("copies the selected code block with its original whitespace", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const content = ["`内联代码`", "```javascript\nconst value = 1;\n  value;\n```", "```\n不带语言\n```", "    缩进代码"].join("\n\n");
  render(<MessageContent content={content} path="/channel" onPreview={vi.fn()} />);
  const controls = screen.getAllByRole("button", { name: "复制代码" });
  expect(controls).toHaveLength(3);
  fireEvent.click(controls[0]);
  await screen.findByRole("button", { name: "已复制" });
  expect(writeText).toHaveBeenLastCalledWith("const value = 1;\n  value;\n");
  fireEvent.click(controls[2]);
  await waitFor(() => expect(writeText).toHaveBeenLastCalledWith("缩进代码\n"));
});

it("shows a retry action when the clipboard rejects a copy", async () => {
  const writeText = vi.fn().mockRejectedValueOnce(new Error("Clipboard denied")).mockResolvedValueOnce(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  render(<MessageContent content={"```\n可重试\n```"} path="/channel" onPreview={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "复制代码" }));
  fireEvent.click(await screen.findByRole("button", { name: "复制失败，重试" }));
  await screen.findByRole("button", { name: "已复制" });
});

it("keeps keyboard focus and copies the updated code as the response grows", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const onPreview = vi.fn();
  const intro = "```\n脚本\n```";
  const { rerender } = render(<MessageContent content={intro} path="/channel" onPreview={onPreview} />);
  const button = screen.getByRole("button", { name: "复制代码" });
  button.focus();
  fireEvent.click(button);
  await screen.findByRole("button", { name: "已复制" });
  rerender(<MessageContent content={intro.replace("脚本", "脚本\n后续说明")} path="/channel" onPreview={onPreview} />);
  expect(button).toHaveFocus();
  expect(button).toHaveAccessibleName("复制代码");
  fireEvent.click(button);
  await screen.findByRole("button", { name: "已复制" });
  expect(writeText).toHaveBeenLastCalledWith("脚本\n后续说明\n");
});

it("摘要保留 Markdown 语义中的字面星号、大小写、文件名和表格单元格", () => {
  const excerpt = plainMessageExcerpt([
    "> **十二月订单.csv** [读我][guide]",
    "- [x] `a * b`",
    "- ~~已核对~~ 2 \\* 3",
    "",
    "|文件|类型|",
    "|---|---|",
    "|![样本.png](/api/v1/projects/p1/channels/c1/attachments/a/content)|Csv|",
    "",
    "```js",
    "price ** 2",
    "```",
    "",
    "[guide]: https://example.test/guide",
  ].join("\n"));
  expect(excerpt).toBe("十二月订单.csv 读我 a * b 已核对 2 * 3 文件 类型 样本.png Csv price ** 2");
});

it("引用在内部附件链接中途被截断时仍隐藏项目与附件地址", () => {
  const prefix = "一".repeat(185);
  const raw = prefix + " [十二月订单.csv](/api/v1/projects/p1/channels/c1/attachments/report/content)";
  expect(plainMessageExcerpt(raw.slice(0, 240))).toBe(prefix + " 十二月订单.csv");
});

it("清单只保留禁用复选框，普通项目和有序步骤保留列表语义", () => {
  const content = "- [x] 已摘录\n- [ ] 待确认\n- 普通项目\n\n1. 第一步\n2. 第二步";
  render(<MessageContent content={content} path="/channel" onPreview={vi.fn()} />);
  expect(screen.getAllByRole("listitem")).toHaveLength(5);
  const [checked, unchecked] = screen.getAllByRole("checkbox");
  expect(checked).toBeDisabled();
  expect(checked).toBeChecked();
  expect(unchecked).toBeDisabled();
  expect(unchecked).not.toBeChecked();
  expect(screen.getByText("普通项目")).not.toHaveClass("task-list-item");
  expect(screen.getByText("第一步").closest("ol")).toBeVisible();
});

it.each(["普通消息", "方案章节"])("%s只预览当前项目与频道内的原始附件地址", kind => {
  const path = "/api/v1/projects/p1/channels/c1";
  const url = path + "/attachments/f1/content";
  const onPreview = vi.fn();
  const links = [url, url.replace("p1", "p2"), url.replace("c1", "c2"), url + "?role=owner", url + "/tail", path + "/artifacts/a/versions/v/content"];
  const content = links.map((link, index) => `[样本${index}](${link})`).join("\n");
  const plan = kind === "方案章节";
  render(<MessageContent content={plan ? "## 方案\n\n" + content : content} discussion={plan} path={path} onPreview={onPreview} />);
  const buttons = screen.getAllByRole("button");
  expect(buttons).toHaveLength(1);
  if (plan) expect(screen.getByRole("region", { name: "方案" })).toContainElement(buttons[0]);
  fireEvent.click(buttons[0]);
  expect(onPreview).toHaveBeenCalledWith({ url, name: "样本0" });
});

it("预览标题先获焦，关闭时中止读取，退场结束再释放下载资源", async () => {
  const reference = { url: "/api/v1/projects/p/channels/c/attachments/id/content", name: "草稿.md" };
  const revokeObjectURL = vi.fn();
  const fetch = vi.fn(async (_url: string, _options: RequestInit) => Response.json({ encoding: "utf-8", content: "附件正文" }));
  vi.stubGlobal("URL", { createObjectURL: () => "blob:preview", revokeObjectURL });
  vi.stubGlobal("fetch", fetch);
  function Preview() {
    const [open, setOpen] = useState(true);
    return open && <FilePreview reference={reference} onClose={() => setOpen(false)} />;
  }
  render(<Preview />);
  expect(screen.getByRole("heading", { name: reference.name })).toHaveFocus();
  const link = await screen.findByRole("link", { name: "下载附件" });
  const signal = fetch.mock.calls[0][1].signal;
  let finish!: () => void;
  const finished = new Promise<void>(resolve => { finish = resolve; });
  Object.defineProperty(screen.getByRole("dialog"), "getAnimations", { value: () => [{ finished }] });
  fireEvent.click(screen.getByRole("button", { name: "关闭预览" }));
  expect(signal?.aborted).toBe(true);
  expect(link).toBeInTheDocument();
  expect(revokeObjectURL).not.toHaveBeenCalled();
  finish();
  await waitFor(() => expect(link).not.toBeInTheDocument());
  expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:preview");
});
