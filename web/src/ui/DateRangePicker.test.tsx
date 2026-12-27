import { fireEvent, render, screen, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { DateRangePicker } from "./DateRangePicker";

const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const period = { from: "2026-11-23", to: "2026-11-30" };

it("第一次点击只暂选，跨月预览不提交，第二次点击才回传完整区间并归还焦点", () => {
  const change = vi.fn();
  render(<DateRangePicker mode="range" label="档期" value={period} onChange={change}
    today="2026-11-08" min="2026-11-08" marks={{ "2026-11-27": { label: "促销日" } }} />);
  click("档期");
  expect(button("2026-11-23")).toHaveFocus();
  expect(button("2026-11-08")).toHaveAttribute("aria-current", "date");
  expect(button("2026-11-27")).toHaveAccessibleDescription("促销日");
  expect(button("上个月")).toBeDisabled();
  expect(button("2026-11-07")).toBeDisabled();
  expect(button("2026-11-24")).toHaveAttribute("aria-pressed", "true");
  click("2026-11-16");
  expect(button("档期")).toHaveAccessibleDescription("11月16日 – …");
  fireEvent.pointerEnter(button("2026-11-23"));
  expect(button("2026-11-23")).toHaveAttribute("aria-pressed", "false");
  click("下个月");
  expect(button("2026-12-01")).toHaveAttribute("data-span", "preview");
  expect(button("2026-12-16")).toHaveAttribute("data-span", "preview");
  expect(button("2026-12-16")).toHaveAttribute("aria-pressed", "false");
  expect(button("2026-12-17")).not.toHaveAttribute("data-span");
  fireEvent.pointerEnter(button("2026-12-23"));
  expect(button("2026-12-23")).toHaveAttribute("data-span", "preview");
  expect(change).not.toHaveBeenCalled();
  click("2026-12-23");
  expect(change.mock.calls).toEqual([[{ from: "2026-11-16", to: "2026-12-23" }]]);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(button("档期")).toHaveFocus();
  expect(button("档期")).toHaveAttribute("aria-expanded", "false");
});

it.each(["月份按钮", "键盘"])("%s翻月时按可用日期预览，遇到日期边界后仍可取消", input => {
  const change = vi.fn();
  render(<DateRangePicker mode="range" label="档期" value={period} onChange={change}
    min="2026-10-20" max="2026-12-21" isDateDisabled={day => day === "2026-11-20"} />);
  click("档期");
  click("2026-11-16");
  if (input === "键盘") fireEvent.keyDown(button("2026-11-16"), { key: "PageUp" });
  else click("上个月");
  expect(button("上个月")).toBeDisabled();
  expect(button("2026-10-19")).not.toHaveAttribute("data-span");
  expect(button("2026-10-20")).toHaveAttribute("data-span", "preview");
  const nextMonth = (date: string) => input === "键盘"
    ? fireEvent.keyDown(button(date), { key: "PageDown" }) : click("下个月");
  nextMonth("2026-10-20");
  expect(button("2026-11-20")).toBeDisabled();
  expect(button("2026-11-21")).toHaveAttribute("tabindex", "0");
  expect(button("2026-11-21")).toHaveAttribute("data-span", "preview");
  nextMonth("2026-11-21");
  expect(button("2026-12-21")).toHaveAttribute("data-span", "preview");
  expect(button("下个月")).toBeDisabled();
  fireEvent.keyDown(button("2026-12-21"), { key: "Escape" });
  expect(button("档期")).toHaveFocus();
  expect(button("档期")).toHaveAccessibleDescription("11月23日 – 11月30日");
  expect(change).not.toHaveBeenCalled();
});

it("可倒序选取、选同一天，取消临时范围后再次打开仍以外部值为准", () => {
  const change = vi.fn();
  render(<MotionConfig reducedMotion="always">
    <DateRangePicker label="日期" mode="range" value={period} onChange={change} />
    <button>外部</button>
  </MotionConfig>);
  click("日期");
  click("2026-11-20");
  fireEvent.pointerDown(button("外部"));
  expect(button("日期")).toHaveAccessibleDescription("11月23日 – 11月30日");
  expect(change).not.toHaveBeenCalled();
  click("日期");
  click("2026-11-20");
  click("2026-11-09");
  click("日期");
  click("2026-11-05");
  click("2026-11-05");
  expect(change.mock.calls).toEqual([
    [{ from: "2026-11-09", to: "2026-11-20" }],
    [{ from: "2026-11-05", to: "2026-11-05" }],
  ]);
});

it("单日模式跳过禁用日期，方向键跨年，翻月落在闰年二月末，首尾键以周为界", () => {
  const change = vi.fn();
  render(<DateRangePicker mode="single" label="发送日期" value="2023-12-31" max="2024-02-29"
    onChange={change} isDateDisabled={day => day === "2024-01-01"} />);
  click("发送日期");
  fireEvent.keyDown(button("2023-12-31"), { key: "ArrowRight" });
  expect(button("2024-01-02")).toHaveFocus();
  expect(button("2024-01-01")).toBeDisabled();
  click("2024-01-01");
  expect(change).not.toHaveBeenCalled();
  fireEvent.keyDown(button("2024-01-02"), { key: "End" });
  expect(button("2024-01-06")).toHaveFocus();
  fireEvent.keyDown(button("2024-01-06"), { key: "Home" });
  expect(button("2023-12-31")).toHaveFocus();
  fireEvent.keyDown(button("2023-12-31"), { key: "PageDown" });
  expect(button("2024-01-31")).toHaveFocus();
  fireEvent.keyDown(button("2024-01-31"), { key: "PageDown" });
  expect(button("2024-02-29")).toHaveFocus();
  expect(button("下个月")).toBeDisabled();
  click("2024-02-29");
  expect(change.mock.calls).toEqual([["2024-02-29"]]);
  expect(button("发送日期")).toHaveFocus();
});

it("嵌套弹窗中 Escape 只取消日期，组合输入时不拦截，外部禁用后关闭日历", () => {
  const change = vi.fn();
  const escape = vi.fn();
  const form = (disabled: boolean) => <dialog open aria-label="编辑" onKeyDown={escape}>
    <DateRangePicker mode="range" label="日期" value={{ from: "", to: "" }} today="2026-12-31"
      onChange={change} disabled={disabled} />
  </dialog>;
  const { rerender } = render(form(false));
  const parent = within(screen.getByRole("dialog", { name: "编辑" }));
  click("日期");
  expect(parent.getByRole("dialog", { name: "日期" })).toBeVisible();
  click("2026-12-31");
  fireEvent.keyDown(button("2026-12-31"), { key: "Escape", isComposing: true });
  expect(button("日期")).toHaveAttribute("aria-expanded", "true");
  escape.mockClear();
  fireEvent.keyDown(button("2026-12-31"), { key: "Escape" });
  expect(escape).not.toHaveBeenCalled();
  expect(parent.queryByRole("dialog")).toBeNull();
  expect(button("日期")).toHaveFocus();
  click("日期");
  rerender(form(true));
  expect(parent.queryByRole("dialog")).toBeNull();
  expect(button("日期")).toBeDisabled();
  expect(change).not.toHaveBeenCalled();
});
