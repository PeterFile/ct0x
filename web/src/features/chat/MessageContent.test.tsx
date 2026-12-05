import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MessageContent } from "./MessageContent";

afterEach(() => vi.unstubAllGlobals());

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
