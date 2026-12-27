import { act, render, screen, waitFor } from "@testing-library/react";
import { afterAll, describe, expect, it, vi } from "vitest";
import { Progress, ProgressPercent } from "./Progress";

const preference = vi.hoisted(() => {
  const query = Object.assign(new EventTarget(), { matches: false, addListener: vi.fn() });
  vi.stubGlobal("matchMedia", () => query);
  return query;
});

afterAll(() => { vi.unstubAllGlobals(); });

describe("Progress", () => {
  it("renders bar, 5-segment, and circle variants with accessible progressbar semantics", async () => {
    const { container } = render(
      <>
        <Progress type="bar" tone="default" value={49} label="周剩余" />
        <Progress type="segments" segments={5} tone="success" value={96} label="5h 剩余" valueText="5 of 5 steps" />
        <Progress type="circle" tone="accent" size="md" value={72} label="总计" />
      </>,
    );

    const bars = screen.getAllByRole("progressbar");
    expect(bars).toHaveLength(3);

    expect(bars[0]).toHaveAttribute("data-type", "bar");
    expect(bars[0]).toHaveAttribute("data-tone", "default");
    expect(bars[0]).toHaveAttribute("aria-valuenow", "49");
    expect(bars[0]).toHaveTextContent("周剩余");
    await waitFor(() => expect(bars[0]).toHaveTextContent("49%"));

    expect(bars[1]).toHaveAttribute("data-type", "segments");
    expect(bars[1]).toHaveAttribute("data-tone", "success");
    expect(bars[1]).toHaveAttribute("aria-valuenow", "96");
    expect(bars[1]).toHaveAttribute("aria-valuetext", "5 of 5 steps");
    expect(container.querySelectorAll(".ui-progress-segment")).toHaveLength(5);

    expect(bars[2]).toHaveAttribute("data-type", "circle");
    expect(bars[2]).toHaveAttribute("aria-valuenow", "72");
  });

  it("supports indeterminate and recovery animation states", () => {
    const { container } = render(
      <>
        <Progress type="bar" indeterminate aria-label="刷新周额度" />
        <Progress type="segments" segments={5} indeterminate aria-label="刷新5h额度" />
        <Progress type="bar" value={100} recovery="restored" showValue={false} aria-label="已恢复周额度" />
        <Progress type="segments" value={15} recovery="pending" showValue={false} aria-label="待确认5h额度" />
      </>,
    );

    const refreshingBar = screen.getByRole("progressbar", { name: "刷新周额度" });
    expect(refreshingBar).toHaveAttribute("aria-busy", "true");
    expect(refreshingBar).not.toHaveAttribute("aria-valuenow");
    expect(container.querySelectorAll(".ui-progress-indeterminate")).toHaveLength(1);
    expect(container.querySelectorAll(".ui-progress-segment-pulse")).toHaveLength(5);

    expect(screen.getByRole("progressbar", { name: "已恢复周额度" })).toHaveAttribute("data-recovery", "restored");
    expect(screen.getByRole("progressbar", { name: "待确认5h额度" })).toHaveAttribute("data-recovery", "pending");
  });

  it("未报告进度时不假定为零，警告状态保留业务名称", () => {
    render(<Progress tone="warning" label="剩余额度" />);
    const bar = screen.getByRole("progressbar", { name: "剩余额度" });
    expect(bar).toHaveAttribute("aria-busy", "true");
    expect(bar).not.toHaveAttribute("aria-valuenow");
    expect(bar).toHaveAttribute("data-tone", "warning");
    expect(bar).not.toHaveTextContent("%");
  });

  it("动态减弱动画后立刻显示实际值并保留两端的小数精度", () => {
    const { rerender } = render(<ProgressPercent value={120} />);
    expect(screen.getByText("100%")).toBeVisible();
    act(() => {
      preference.matches = true;
      preference.dispatchEvent(new Event("change"));
    });

    rerender(<ProgressPercent value={-5} />);
    expect(screen.getByText("0%")).toBeVisible();

    rerender(<ProgressPercent value={0.05} />);
    expect(screen.getByText("<0.1%")).toBeVisible();

    rerender(<ProgressPercent value={99.95} />);
    expect(screen.getByText(">99.9%")).toBeVisible();
  });
});
