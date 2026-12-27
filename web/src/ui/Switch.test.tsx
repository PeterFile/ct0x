import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Switch } from "./Switch";

it("点击标签关闭开关后表单省略该键，重置恢复默认值，禁用时不提交", () => {
  const change = vi.fn();
  const view = (disabled = false) => <form aria-label="设置">
    <Switch label="监控" description="定期检查额度" name="monitor" defaultChecked disabled={disabled} onCheckedChange={change} />
  </form>;
  const { rerender } = render(view());
  const form = screen.getByRole<HTMLFormElement>("form");
  const toggle = screen.getByRole("switch", { name: "监控" });
  expect(toggle).toHaveAccessibleDescription("定期检查额度");
  expect(new FormData(form).getAll("monitor")).toEqual(["on"]);
  fireEvent.click(screen.getByText("监控"));
  expect(toggle).not.toBeChecked();
  expect(change).toHaveBeenCalledWith(false);
  expect(new FormData(form).has("monitor")).toBe(false);
  act(() => form.reset());
  expect(toggle).toBeChecked();
  expect(new FormData(form).getAll("monitor")).toEqual(["on"]);
  rerender(view(true));
  expect(toggle).toBeDisabled();
  fireEvent.click(toggle);
  expect(change).toHaveBeenCalledOnce();
  expect(new FormData(form).has("monitor")).toBe(false);
});

it("受控状态只按调用方的值更新，取消点击不触发变更", () => {
  const change = vi.fn();
  const { rerender } = render(<Switch checked={false} aria-label="切换" onCheckedChange={change} />);
  const toggle = screen.getByRole("switch", { name: "切换" });
  fireEvent.click(toggle);
  expect(change).toHaveBeenCalledWith(true);
  expect(toggle).not.toBeChecked();
  rerender(<Switch checked aria-label="切换" onClick={event => event.preventDefault()} onCheckedChange={change} />);
  fireEvent.click(toggle);
  expect(toggle).toBeChecked();
  expect(change).toHaveBeenCalledOnce();
});
