import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { createRef } from "react";
import { fireEvent, render, screen } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { stubDialogMethods } from "../test/dialog";
import { Drawer } from "./Drawer";

stubDialogMethods();

it("抽屉只给正文设置绘制提示，切换减少动画时保留焦点和草稿", () => {
  const styles = readFileSync(resolve(import.meta.dirname, "dialog.css"), "utf8");
  const field = createRef<HTMLInputElement>();
  const dismiss = vi.fn();
  const view = (reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <style>{styles}</style>
    <Drawer open title="添加仓库" initialFocus={field} onDismiss={dismiss} footer={<button>确认添加</button>}>
      <input aria-label="仓库名称" ref={field} />
    </Drawer>
  </MotionConfig>;
  const { rerender } = render(view(false));
  const drawer = screen.getByRole("dialog", { name: "添加仓库" });
  const input = screen.getByRole("textbox", { name: "仓库名称" });
  const prepared = [drawer, ...drawer.children].filter(child => getComputedStyle(child).willChange === "opacity");
  expect(prepared).toEqual([input.parentElement]);
  expect(input).toBeVisible();
  expect(input).toHaveFocus();
  fireEvent.change(input, { target: { value: "用户端" } });
  rerender(view(true));
  expect(drawer).toHaveAttribute("data-reduce", "true");
  expect(dismiss).not.toHaveBeenCalled();
  expect(input).toBeVisible();
  expect(input).toHaveValue("用户端");
  expect(input).toHaveFocus();
});
