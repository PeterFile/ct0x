import { fireEvent, render, screen, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { WorkflowStudio, type WorkflowRun } from "./WorkflowStudio";

const graph = {
  "aria-label": "处理流程",
  selected: "b",
  layers: [
    [{ id: "a", title: "接收", subtitle: "已确认" }],
    [{ id: "b", title: "分类", inputs: [{ from: "a", active: true }] }],
    [{ id: "c", title: "分派", inputs: [{ from: "b", label: "待处理" }] },
      { id: "d", title: "归档", inputs: [{ from: "b", label: "已解决" }, { from: "a" }] }],
  ],
};

const run: WorkflowRun = {
  title: "检查申请", state: "queued", status: "排队中", summary: "尚未开始",
  value: 0, valueText: "等待执行",
  steps: [{ id: "review", title: "审核申请", state: "queued", detail: "等待分派" }],
};

it("按调用方选择显示节点，禁用时保留选中和说明，纯展示不提供操作", () => {
  const select = vi.fn();
  const { rerender } = render(<WorkflowStudio {...graph} onSelect={select} />);
  const canvas = within(screen.getByRole("group", { name: "处理流程" }));
  expect(canvas.getByText("已解决")).toBeVisible();
  const target = canvas.getByRole("button", { name: "分派" });
  target.focus();
  fireEvent.click(target);
  expect(select).toHaveBeenCalledExactlyOnceWith("c");
  expect(canvas.getByRole("button", { pressed: true })).toHaveAccessibleName("分类");
  rerender(<WorkflowStudio {...graph} selected="c" onSelect={select} />);
  expect(canvas.getByRole("button", { pressed: true })).toHaveFocus();
  rerender(<WorkflowStudio {...graph} selected="c" onSelect={select} disabled />);
  expect(canvas.getByRole("button", { pressed: true })).toBeDisabled();
  fireEvent.click(canvas.getByRole("button", { name: "归档" }));
  expect(select).toHaveBeenCalledTimes(1);
  rerender(<WorkflowStudio {...graph} run={run} />);
  expect(canvas.getByText("分派")).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
});

it("由真实回执推动进度，运行中不能重复执行，仅在提供停止操作时允许停止", () => {
  const onRun = vi.fn();
  const onStop = vi.fn();
  const { rerender } = render(<WorkflowStudio {...graph} run={{ ...run, onRun, onStop }} />);
  const progress = screen.getByRole("progressbar", { name: run.title });
  rerender(<WorkflowStudio {...graph} disabled run={{ ...run, onRun, onStop }} />);
  expect(screen.getByRole("button", { name: "运行" })).toBeDisabled();
  rerender(<WorkflowStudio {...graph} run={{ ...run, onRun, onStop }} />);
  fireEvent.click(screen.getByRole("button", { name: "运行" }));
  expect(onRun).toHaveBeenCalledTimes(1);
  expect(progress).toHaveAttribute("aria-valuenow", "0");
  expect(screen.queryByRole("button", { name: "停止" })).toBeNull();

  const active: WorkflowRun = { ...run, status: "执行中", state: "running", value: 50, valueText: "已完成一半",
    steps: [{ ...run.steps[0], state: "running", detail: "正在审核" }], onRun };
  rerender(<WorkflowStudio {...graph} run={active} />);
  expect(progress).toHaveAttribute("aria-valuetext", "已完成一半");
  expect(screen.getByRole("listitem")).toHaveAttribute("aria-current", "step");
  expect(screen.queryByRole("button", { name: "停止" })).toBeNull();
  const busy = screen.getByRole("button", { name: "运行中" });
  expect(busy).toHaveAttribute("aria-disabled", "true");
  fireEvent.click(busy);
  expect(onRun).toHaveBeenCalledTimes(1);
  rerender(<WorkflowStudio {...graph} disabled run={{ ...active, onStop }} />);
  expect(screen.getByRole("button", { name: "停止" })).toBeDisabled();
  rerender(<WorkflowStudio {...graph} run={{ ...active, onStop }} />);
  fireEvent.click(screen.getByRole("button", { name: "停止" }));
  expect(onStop).toHaveBeenCalledTimes(1);
  expect(progress).toHaveAttribute("aria-valuenow", "50");

  rerender(<WorkflowStudio {...graph} run={{ ...run, state: "done", status: "已完成", value: 100, valueText: "全部完成",
    steps: [{ ...run.steps[0], state: "done", detail: "已批准" }], onRun, onStop }} />);
  expect(progress).toHaveAttribute("aria-valuenow", "100");
  expect(screen.queryByRole("button", { name: "停止" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "再次运行" }));
  expect(onRun).toHaveBeenCalledTimes(2);
});

it("减少动画时可收起明细，刷新后保留折叠状态并在展开时显示最新步骤", () => {
  const studio = (details: WorkflowRun) => <MotionConfig reducedMotion="always">
    <WorkflowStudio {...graph} run={details} />
  </MotionConfig>;
  const { rerender } = render(studio(run));
  const summary = screen.getByText(run.title);
  fireEvent.click(summary);
  expect(screen.getByText("等待分派")).not.toBeVisible();
  rerender(studio({ ...run, steps: [{ ...run.steps[0], detail: "分派失败", state: "failed" }] }));
  expect(screen.getByText("分派失败")).not.toBeVisible();
  fireEvent.click(summary);
  expect(screen.getByText("分派失败")).toBeVisible();
});
