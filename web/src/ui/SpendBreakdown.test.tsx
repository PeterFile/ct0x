import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";
import { SpendBreakdown, type SpendCategory, type SpendStep } from "./SpendBreakdown";

const preference = vi.hoisted(() => {
  const query = Object.assign(new EventTarget(), { matches: false, addListener: vi.fn() });
  vi.stubGlobal("matchMedia", () => query);
  return query;
});

beforeEach(() => {
  if (preference.matches) {
    act(() => {
      preference.matches = false;
      preference.dispatchEvent(new Event("change"));
    });
  }
});

afterAll(() => {
  vi.unstubAllGlobals();
});

const categories: SpendCategory[] = [
  { id: "alpha", label: "模型 A", color: "#4c8dff", icon: <svg data-testid="icon-alpha" /> },
  { id: "beta", label: "模型 B", color: "#ededed" },
  { id: "gamma", label: "模型 C", color: "#8e98ad" },
];

const sampleSteps: SpendStep[] = [
  { id: "s1", label: "检索上下文", breakdown: { alpha: 0.42, gamma: 0.08 } },
  { id: "s2", label: "对比方案", breakdown: { alpha: 0.52, beta: 0.88 } },
  { id: "s3", label: "核对规则", breakdown: { alpha: 0.12, gamma: 0.24 } },
];

describe("SpendBreakdown", () => {
  it("直接展示分类汇总，按回执显示余额，不推断执行状态、步骤或模型", () => {
    render(<SpendBreakdown title="项目月预算" budget={1} categories={categories}
      summary={{ breakdown: { alpha: 0.000001 }, remaining: 0.999999 }}
      formatAmount={value => value.toFixed(6) + " 美元"} />);
    expect(screen.getByText("0.000001 美元")).toBeVisible();
    expect(screen.getByRole("meter")).toHaveAttribute("aria-valuenow", "0.000001");
    expect(screen.getByText("剩余 0.999999 美元 / 1.000000 美元")).toBeVisible();
    expect(screen.getByText("模型 B 0.000000 美元")).toBeVisible();
    expect(screen.queryByRole("tab")).toBeNull();
    expect(screen.queryByText("已完成")).toBeNull();
  });

  it("准确汇总分类与总费用，并在预算内显示剩余额度与仪表语义", () => {
    render(
      <SpendBreakdown
        title="运行费用"
        subtitle="任务 412 · 自动巡检"
        budget={3}
        categories={categories}
        steps={sampleSteps}
      />,
    );

    expect(screen.getByRole("region", { name: "运行费用" })).toBeInTheDocument();
    expect(screen.getByText("任务 412 · 自动巡检")).toBeInTheDocument();
    expect(screen.getByTestId("spend-total")).toHaveTextContent("$2.26");

    const remaining = screen.getByTestId("spend-remaining");
    expect(remaining).toHaveTextContent("剩余 $0.74 / $3.00");
    expect(remaining).not.toHaveAttribute("data-over-budget");

    const meter = screen.getByRole("meter", { name: "预算" });
    expect(meter).toHaveAttribute("aria-valuemin", "0");
    expect(meter).toHaveAttribute("aria-valuemax", "3");
    expect(meter).toHaveAttribute("aria-valuenow", "2.26");
    expect(meter).toHaveAttribute("aria-valuetext", "$2.26 / $3.00");

    const legend = screen.getByTestId("spend-legend");
    expect(within(legend).getByText("模型 A")).toBeInTheDocument();
    expect(within(legend).getByText("$1.06")).toBeInTheDocument();
    expect(within(legend).getByText("模型 B")).toBeInTheDocument();
    expect(within(legend).getByText("$0.88")).toBeInTheDocument();
    expect(within(legend).getByText("模型 C")).toBeInTheDocument();
    expect(within(legend).getByText("$0.32")).toBeInTheDocument();

    const stepList = screen.getByTestId("spend-step-list");
    expect(within(stepList).getByText("$0.50")).toBeInTheDocument();
    expect(within(stepList).getByText("$1.40")).toBeInTheDocument();
    expect(within(stepList).getByText("$0.36")).toBeInTheDocument();
  });

  it("支持自定义金额格式化、恰好用尽预算与超出预算提示", () => {
    const exactSteps: SpendStep[] = [
      { id: "s1", label: "步骤一", breakdown: { alpha: 1.1, beta: 1.9 } },
    ];
    const { rerender } = render(
      <SpendBreakdown
        title="执行账单"
        budget={3}
        categories={categories}
        steps={exactSteps}
        formatAmount={(value) => `¥${value.toFixed(2)}`}
      />,
    );

    expect(screen.getByTestId("spend-total")).toHaveTextContent("¥3.00");
    const exactRemaining = screen.getByTestId("spend-remaining");
    expect(exactRemaining).toHaveTextContent("剩余 ¥0.00 / ¥3.00");
    expect(exactRemaining).not.toHaveAttribute("data-over-budget");

    const overSteps: SpendStep[] = [
      { id: "s1", label: "步骤一", breakdown: { alpha: 2.35, beta: 1.45 } },
    ];
    rerender(
      <SpendBreakdown
        title="执行账单"
        budget={3}
        categories={categories}
        steps={overSteps}
        formatAmount={(value) => `¥${value.toFixed(2)}`}
      />,
    );

    const overRemaining = screen.getByTestId("spend-remaining");
    expect(overRemaining).toHaveTextContent("超出 ¥0.80 / ¥3.00");
    expect(overRemaining).toHaveAttribute("data-over-budget", "true");

    rerender(
      <SpendBreakdown
        title="执行账单"
        budget={3}
        categories={categories}
        steps={overSteps}
        formatRemaining={(rem, limit) => `差额 ${rem.toFixed(2)} / ${limit.toFixed(2)}`}
      />,
    );
    expect(screen.getByTestId("spend-remaining")).toHaveTextContent("差额 -0.80 / 3.00");
  });

  it("待执行与零费用步骤展示空占位并置灰，且待执行步骤不计入总费用", () => {
    const mixedSteps: SpendStep[] = [
      { id: "s1", label: "已完成步骤", breakdown: { alpha: 0.4 } },
      { id: "s2", label: "零开销步骤", breakdown: { alpha: 0, beta: 0 } },
      { id: "s3", label: "排队中步骤", breakdown: { beta: 0.5 }, pending: true },
    ];

    const { rerender } = render(
      <SpendBreakdown
        title="任务账单"
        budget={2}
        categories={categories}
        steps={mixedSteps}
      />,
    );

    expect(screen.getByTestId("spend-total")).toHaveTextContent("$0.40");
    const items = within(screen.getByTestId("spend-step-list")).getAllByRole("listitem");
    expect(items[0]).not.toHaveAttribute("data-muted");
    expect(items[0]).toHaveTextContent("$0.40");
    expect(items[1]).toHaveAttribute("data-muted", "true");
    expect(items[1]).toHaveTextContent("–");
    expect(items[2]).toHaveAttribute("data-muted", "true");
    expect(items[2]).toHaveTextContent("–");

    rerender(
      <SpendBreakdown
        title="任务账单"
        budget={2}
        categories={categories}
        steps={mixedSteps}
        emptyAmountText="待计费"
      />,
    );
    const updatedItems = within(screen.getByTestId("spend-step-list")).getAllByRole("listitem");
    expect(updatedItems[1]).toHaveTextContent("待计费");
    expect(updatedItems[2]).toHaveTextContent("待计费");
  });

  it("非受控视图可在步骤与模型间切换，切到模型后收起图例并展示模型明细", async () => {
    const onViewChange = vi.fn();
    render(
      <SpendBreakdown
        title="运行费用"
        budget={3}
        categories={categories}
        steps={sampleSteps}
        onViewChange={onViewChange}
      />,
    );

    const stepTab = screen.getByRole("tab", { name: "步骤", selected: true });
    const modelTab = screen.getByRole("tab", { name: "模型", selected: false });
    expect(screen.getByRole("heading", { level: 4, name: "按步骤" })).toBeInTheDocument();
    expect(screen.getByTestId("spend-legend")).toBeInTheDocument();

    fireEvent.click(modelTab);
    expect(onViewChange).toHaveBeenCalledExactlyOnceWith("model");
    expect(modelTab).toHaveAttribute("aria-selected", "true");
    expect(stepTab).toHaveAttribute("aria-selected", "false");
    expect(screen.getByRole("heading", { level: 4, name: "按模型" })).toBeInTheDocument();

    const modelList = screen.getByTestId("spend-model-list");
    expect(within(modelList).getByTestId("icon-alpha")).toBeInTheDocument();
    expect(within(modelList).getByText("模型 A")).toBeInTheDocument();
    expect(within(modelList).getByText("$1.06")).toBeInTheDocument();
    expect(within(modelList).getByText("模型 B")).toBeInTheDocument();
    expect(within(modelList).getByText("$0.88")).toBeInTheDocument();
    expect(within(modelList).getByText("模型 C")).toBeInTheDocument();
    expect(within(modelList).getByText("$0.32")).toBeInTheDocument();

    await waitFor(() => expect(screen.queryByTestId("spend-legend")).toBeNull());

    fireEvent.click(stepTab);
    expect(onViewChange).toHaveBeenLastCalledWith("step");
    expect(screen.getByTestId("spend-legend")).toBeInTheDocument();
    expect(screen.getByTestId("spend-step-list")).toBeInTheDocument();
  });

  it("支持 defaultView、受控视图以及键盘方向键与 Home/End 切换", () => {
    const onViewChange = vi.fn();
    const { rerender } = render(
      <SpendBreakdown
        title="受控账单"
        budget={3}
        categories={categories}
        steps={sampleSteps}
        view="step"
        onViewChange={onViewChange}
      />,
    );

    const stepTab = screen.getByRole("tab", { name: "步骤", selected: true });
    const modelTab = screen.getByRole("tab", { name: "模型", selected: false });

    stepTab.focus();
    fireEvent.keyDown(stepTab, { key: "ArrowRight", ctrlKey: true });
    fireEvent.keyDown(stepTab, { key: "ArrowRight", isComposing: true });
    expect(onViewChange).not.toHaveBeenCalled();

    fireEvent.keyDown(stepTab, { key: "ArrowRight" });
    expect(modelTab).toHaveFocus();
    expect(onViewChange).toHaveBeenCalledExactlyOnceWith("model");
    expect(stepTab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("spend-step-list")).toBeInTheDocument();

    rerender(
      <SpendBreakdown
        title="受控账单"
        budget={3}
        categories={categories}
        steps={sampleSteps}
        view="model"
        onViewChange={onViewChange}
      />,
    );
    expect(modelTab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("spend-model-list")).toBeInTheDocument();

    fireEvent.keyDown(modelTab, { key: "Home" });
    expect(stepTab).toHaveFocus();
    expect(onViewChange).toHaveBeenLastCalledWith("step");

    fireEvent.keyDown(stepTab, { key: "End" });
    expect(modelTab).toHaveFocus();
    expect(onViewChange).toHaveBeenCalledTimes(2);
  });

  it("默认模型视图启动时不显示图例，自定义标签文案正确生效", () => {
    render(
      <SpendBreakdown
        title="模型账单"
        budget={5}
        categories={categories}
        steps={sampleSteps}
        defaultView="model"
        stepTabLabel="阶段"
        modelTabLabel="供应商"
        stepHeading="按阶段统计"
        modelHeading="按供应商统计"
        budgetLabel="上限"
      />,
    );

    expect(screen.queryByTestId("spend-legend")).toBeNull();
    expect(screen.getByRole("tab", { name: "供应商", selected: true })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "阶段", selected: false })).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 4, name: "按供应商统计" })).toBeInTheDocument();
    expect(screen.getByRole("meter", { name: "上限" })).toBeInTheDocument();
  });

  it("实时更新费用并平滑切换运行中、已完成与未开始状态", async () => {
    const initialSteps: SpendStep[] = [
      { id: "s1", label: "读取任务", breakdown: { alpha: 0.5 } },
      { id: "s2", label: "生成输出", breakdown: {}, pending: true },
    ];
    const { container, rerender } = render(
      <SpendBreakdown
        title="实时账单"
        budget={3}
        status="idle"
        categories={categories}
        steps={initialSteps}
      />,
    );

    expect(screen.getByText("未开始")).toBeInTheDocument();
    expect(container.querySelector(".ui-spend-idle-dot")).not.toBeNull();

    rerender(
      <SpendBreakdown
        title="实时账单"
        budget={3}
        status="running"
        categories={categories}
        steps={initialSteps}
      />,
    );

    expect(screen.getByText("运行中")).toBeInTheDocument();
    expect(container.querySelectorAll(".ui-spend-matrix-dot")).toHaveLength(9);

    const finishedSteps: SpendStep[] = [
      { id: "s1", label: "读取任务", breakdown: { alpha: 0.5 } },
      { id: "s2", label: "生成输出", breakdown: { alpha: 0.56, beta: 0.88, gamma: 0.54 } },
    ];
    rerender(
      <SpendBreakdown
        title="实时账单"
        budget={3}
        status="done"
        statusLabel="已结算"
        categories={categories}
        steps={finishedSteps}
      />,
    );

    expect(screen.getByText("已结算")).toBeInTheDocument();
    expect(screen.getByTestId("spend-remaining")).toHaveTextContent("剩余 $0.52 / $3.00");
    await waitFor(() => expect(screen.getByTestId("spend-total")).toHaveTextContent("$2.48"));
    await waitFor(() => expect(container.querySelectorAll(".ui-spend-matrix-dot")).toHaveLength(0));
  });

  it("遵循减少动态效果偏好并立即更新数值与状态标记", () => {
    const initialSteps: SpendStep[] = [
      { id: "s1", label: "阶段一", breakdown: { alpha: 1.0 } },
    ];
    const nextSteps: SpendStep[] = [
      { id: "s1", label: "阶段一", breakdown: { alpha: 2.35 } },
    ];

    const { rerender } = render(
      <MotionConfig reducedMotion="always">
        <SpendBreakdown
          title="减动效账单"
          budget={3}
          status="running"
          categories={categories}
          steps={initialSteps}
        />
      </MotionConfig>,
    );

    const root = screen.getByRole("region", { name: "减动效账单" });
    expect(root).toHaveAttribute("data-reduce", "true");
    expect(screen.getByTestId("spend-total")).toHaveTextContent("$1.00");

    rerender(
      <MotionConfig reducedMotion="always">
        <SpendBreakdown
          title="减动效账单"
          budget={3}
          status="done"
          categories={categories}
          steps={nextSteps}
        />
      </MotionConfig>,
    );

    expect(screen.getByTestId("spend-total")).toHaveTextContent("$2.35");
    expect(screen.getByText("已完成")).toBeInTheDocument();

    act(() => {
      preference.matches = true;
      preference.dispatchEvent(new Event("change"));
    });

    const { rerender: rerenderMedia } = render(
      <SpendBreakdown
        title="系统减动效"
        budget={4}
        categories={categories}
        steps={initialSteps}
      />,
    );

    expect(screen.getByRole("region", { name: "系统减动效" })).toHaveAttribute("data-reduce", "true");
    rerenderMedia(
      <SpendBreakdown
        title="系统减动效"
        budget={4}
        categories={categories}
        steps={nextSteps}
      />,
    );
    expect(screen.getAllByTestId("spend-total")[1]).toHaveTextContent("$2.35");
  });
});
