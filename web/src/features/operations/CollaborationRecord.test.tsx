import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RecordText } from "./CollaborationRecord";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("短文本不显示展开按钮并保留完整正文", () => {
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(40);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(40);
  render(<RecordText text="简短说明" />);
  const paragraph = screen.getByText("简短说明");
  expect(paragraph).toHaveAttribute("data-clamped", "true");
  expect(screen.queryByRole("button", { name: "展开全文" })).toBeNull();
});

it("超长文本在截断时可展开和收起全文", () => {
  let height = 240;
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(() => height);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(120);
  let callback: ResizeObserverCallback | undefined;
  class MockResizeObserver {
    constructor(fn: ResizeObserverCallback) { callback = fn; }
    observe() {}
    disconnect() {}
  }
  vi.stubGlobal("ResizeObserver", MockResizeObserver);

  render(<RecordText text={"长内容\n第二行"} />);
  const paragraph = screen.getByText(/长内容/);
  expect(paragraph).toHaveAttribute("data-clamped", "true");
  const toggle = screen.getByRole("button", { name: "展开全文" });
  expect(toggle).toHaveAttribute("aria-expanded", "false");

  fireEvent.click(toggle);
  expect(paragraph).toHaveAttribute("data-clamped", "false");
  expect(screen.getByRole("button", { name: "收起全文" })).toHaveAttribute("aria-expanded", "true");

  fireEvent.click(screen.getByRole("button", { name: "收起全文" }));
  expect(paragraph).toHaveAttribute("data-clamped", "true");
  expect(screen.getByRole("button", { name: "展开全文" })).toHaveAttribute("aria-expanded", "false");

  height = 120;
  act(() => callback?.([], {} as ResizeObserver));
  expect(screen.queryByRole("button", { name: "展开全文" })).toBeNull();
});
