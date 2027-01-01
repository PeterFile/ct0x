import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { TokenBudget, TokenDistribution, type TokenBudgetGroup } from "./TokenBudget";

const teamGroup: TokenBudgetGroup = {
  id: "teams",
  label: "团队",
  entries: [
    { id: "support", name: "客服", detail: "工单助手", used: 13_900_000, limit: 16_000_000 },
    { id: "finance", name: "财务", detail: "对账助手", used: 8_600_000, limit: 8_000_000 },
    { id: "engineering", name: "研发", detail: "代码审查", used: 6_100_000, limit: 10_000_000 },
    { id: "product", name: "产品", detail: "2 个助手", used: 7_400_000, limit: 12_000_000 },
    { id: "sales", name: "销售", detail: "线索跟进", used: 1_800_000, limit: 4_000_000 },
  ],
};

const agentGroup: TokenBudgetGroup = {
  id: "agents",
  label: "助手",
  entries: [
    { id: "support-agent", name: "工单助手", detail: "客服", used: 13_900_000, limit: 16_000_000 },
    { id: "billing-agent", name: "对账助手", detail: "财务", used: 8_600_000, limit: 8_000_000 },
    { id: "review-agent", name: "代码审查", detail: "研发", used: 6_100_000, limit: 10_000_000 },
    { id: "research-agent", name: "调研助手", detail: "产品", used: 5_200_000, limit: 8_000_000 },
    { id: "docs-agent", name: "文档助手", detail: "产品", used: 2_200_000, limit: 4_000_000 },
    { id: "sales-agent", name: "线索跟进", detail: "销售", used: 1_800_000, limit: 4_000_000, color: "#9c6bff" },
  ],
};

it("分组列表按布局高度撑开，外层入场缩放不会裁掉最后一行", async () => {
  vi.stubGlobal("ResizeObserver", class {
    private notify: () => void;
    constructor(notify: () => void) { this.notify = notify; }
    observe(node: HTMLElement) {
      if (node.getAttribute("role") !== "tabpanel") return;
      Object.defineProperty(node, "offsetHeight", { value: 240 });
      vi.spyOn(node, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 360, 230.4));
      this.notify();
    }
    unobserve() {}
    disconnect() {}
  });
  try {
    render(<TokenBudget title="用量" totalLimit={50_000_000} groups={[teamGroup, agentGroup]} />);
    const panel = screen.getByRole("tabpanel", { name: "团队" });
    await waitFor(() => expect(panel.parentElement).toHaveStyle({ height: "240px" }));
  } finally {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  }
});

it("使用量摘要只呈现已知的构成和比率，零总数与未知项没有百分比或预警操作", () => {
  const parts = [{ name: "输入", value: 90 }, { name: "输出", value: 10 }, { name: "缓存写入" }];
  const { rerender } = render(<TokenBudget title="累计消耗" summary={{ value: "100", suffix: "Token" }}>
    <TokenDistribution parts={parts} total={100} rows />
  </TokenBudget>);
  expect(screen.getByText("90%")).toBeVisible();
  expect(screen.getByText("10%")).toBeVisible();
  expect(screen.getByText("缓存写入").nextElementSibling).toHaveTextContent(/^暂不可用$/);
  expect(screen.queryByRole("slider")).toBeNull();
  expect(screen.queryByRole("tab")).toBeNull();
  rerender(<TokenBudget title="累计消耗" summary={{ value: "0", suffix: "Token" }}>
    <TokenDistribution parts={[{ name: "输入", value: 0 }, { name: "缓存写入" }]} total={0} rows />
  </TokenBudget>);
  expect(screen.getByText("输入").nextElementSibling).toHaveTextContent(/^0$/);
  expect(screen.queryByText(/%|NaN|Infinity/)).toBeNull();
});

it("未拆分缓存写入只展示下限，未知时不画出零占比", () => {
  render(<TokenDistribution parts={[
    { name: "已知写入", value: 1_250, lowerBound: true }, { name: "未拆分", value: 0, lowerBound: true },
  ]} total={2_000} rows />);
  expect(screen.getByText("≥ 1.25K")).toHaveAccessibleDescription("至少 1,250 Token");
  expect(screen.getByText("未拆分").nextElementSibling).toHaveTextContent(/^暂不可用$/);
  expect(screen.queryByText(/%/)).toBeNull();
});

it("渲染总配额、分段总条、预测文案、条目列表，并按 80% 阈值统计达预警与超额数", () => {
  const { container } = render(
    <TokenBudget
      title="Token 配额"
      subtitle="本月 · 第 19 / 30 天"
      totalLimit={50_000_000}
      groups={[agentGroup, teamGroup]}
      defaultGroup="teams"
      forecastText="按当前趋势月末预计消耗 59.7M，超出 9.7M"
    />,
  );

  expect(screen.getByText("Token 配额")).toBeInTheDocument();
  expect(screen.getByText("本月 · 第 19 / 30 天")).toBeInTheDocument();
  expect(screen.getByText("37.8M").parentElement).toHaveAccessibleDescription("37,800,000 / 50,000,000 Token");
  expect(screen.getByText("/ 50M tokens")).toBeInTheDocument();
  expect(screen.getByText("已用 76%")).toBeInTheDocument();

  const forecast = screen.getByText("按当前趋势月末预计消耗 59.7M，超出 9.7M");
  expect(forecast).toHaveAttribute("data-tone", "warning");

  const segments = container.querySelectorAll(".ui-token-budget-segment");
  expect(segments).toHaveLength(5);
  expect(container.querySelector(".ui-token-budget-overview-tick")).toHaveStyle({ left: "80%" });

  expect(screen.getByText("预警阈值 80%")).toBeInTheDocument();
  expect(screen.getByText("2 项达预警，1 项超额")).toBeInTheDocument();

  const panel = screen.getByRole("tabpanel", { name: "团队" });
  const rows = within(panel).getAllByRole("listitem");
  expect(rows).toHaveLength(5);

  expect(rows[0]).toHaveAttribute("data-status", "warning");
  expect(within(rows[0]).getByText("13.9M / 16M")).toBeInTheDocument();
  expect(within(rows[0]).getByText("87%")).toHaveAttribute("data-status", "warning");

  expect(rows[1]).toHaveAttribute("data-status", "over");
  expect(within(rows[1]).getByText("8.6M / 8M")).toBeInTheDocument();
  expect(within(rows[1]).getByText("超额")).toHaveAttribute("data-status", "over");

  expect(rows[2]).toHaveAttribute("data-status", "normal");
  expect(within(rows[2]).getByText("61%")).toHaveAttribute("data-status", "normal");
  expect(rows[3]).toHaveAttribute("data-status", "normal");
  expect(within(rows[3]).getByText("62%")).toBeInTheDocument();
  expect(rows[4]).toHaveAttribute("data-status", "normal");
  expect(within(rows[4]).getByText("45%")).toBeInTheDocument();

  const slider = screen.getByRole("slider", { name: "预警阈值" });
  expect(slider).toHaveValue("80");
});

it("拖动预警滑块会即时重新分类条目状态、更新刻度位置与汇总统计并触发回调", () => {
  const onThresholdChange = vi.fn();
  const { container } = render(
    <TokenBudget
      title="配额监控"
      totalLimit={50_000_000}
      groups={[teamGroup]}
      onAlertThresholdChange={onThresholdChange}
    />,
  );

  expect(screen.queryByRole("tablist")).toBeNull();
  const slider = screen.getByRole("slider", { name: "预警阈值" });

  fireEvent.change(slider, { target: { value: "60" } });
  expect(onThresholdChange).toHaveBeenLastCalledWith(60);
  expect(screen.getByText("预警阈值 60%")).toBeInTheDocument();
  expect(screen.getByText("4 项达预警，1 项超额")).toBeInTheDocument();
  expect(container.querySelector(".ui-token-budget-overview-tick")).toHaveStyle({ left: "60%" });

  const rowsAt60 = screen.getAllByRole("listitem");
  expect(rowsAt60[0]).toHaveAttribute("data-status", "warning");
  expect(rowsAt60[1]).toHaveAttribute("data-status", "over");
  expect(rowsAt60[2]).toHaveAttribute("data-status", "warning");
  expect(rowsAt60[3]).toHaveAttribute("data-status", "warning");
  expect(rowsAt60[4]).toHaveAttribute("data-status", "normal");

  fireEvent.change(slider, { target: { value: "90" } });
  expect(onThresholdChange).toHaveBeenLastCalledWith(90);
  expect(screen.getByText("预警阈值 90%")).toBeInTheDocument();
  expect(screen.getByText("1 项达预警，1 项超额")).toBeInTheDocument();
  expect(container.querySelector(".ui-token-budget-overview-tick")).toHaveStyle({ left: "90%" });

  const rowsAt90 = screen.getAllByRole("listitem");
  expect(rowsAt90[0]).toHaveAttribute("data-status", "normal");
  expect(rowsAt90[1]).toHaveAttribute("data-status", "over");
  expect(rowsAt90[2]).toHaveAttribute("data-status", "normal");
});

it("受控预警阈值由外部状态驱动，不会自行改写显示值", () => {
  const onThresholdChange = vi.fn();
  const { rerender } = render(
    <TokenBudget
      title="配额监控"
      totalLimit={50_000_000}
      groups={[teamGroup]}
      alertThreshold={80}
      onAlertThresholdChange={onThresholdChange}
    />,
  );

  const slider = screen.getByRole("slider", { name: "预警阈值" });
  fireEvent.change(slider, { target: { value: "65" } });
  expect(onThresholdChange).toHaveBeenCalledExactlyOnceWith(65);
  expect(slider).toHaveValue("80");
  expect(screen.getByText("预警阈值 80%")).toBeInTheDocument();

  rerender(
    <TokenBudget
      title="配额监控"
      totalLimit={50_000_000}
      groups={[teamGroup]}
      alertThreshold={65}
      onAlertThresholdChange={onThresholdChange}
    />,
  );
  expect(slider).toHaveValue("65");
  expect(screen.getByText("预警阈值 65%")).toBeInTheDocument();
  expect(screen.getByText("2 项达预警，1 项超额")).toBeInTheDocument();
});

it("非受控分组支持点击与方向键循环切换，并同步更新可见条目与分段颜色", () => {
  const onGroupChange = vi.fn();
  const { container } = render(
    <TokenBudget
      title="配额视图"
      totalLimit={50_000_000}
      groups={[agentGroup, teamGroup]}
      defaultGroup="teams"
      onGroupChange={onGroupChange}
    />,
  );

  const agentsTab = screen.getByRole("tab", { name: "助手" });
  const teamsTab = screen.getByRole("tab", { name: "团队", selected: true });
  expect(agentsTab).toHaveAttribute("aria-selected", "false");

  act(() => teamsTab.focus());
  fireEvent.keyDown(teamsTab, { key: "ArrowRight", ctrlKey: true });
  fireEvent.keyDown(teamsTab, { key: "ArrowLeft", isComposing: true });
  expect(onGroupChange).not.toHaveBeenCalled();

  fireEvent.keyDown(teamsTab, { key: "ArrowRight" });
  expect(agentsTab).toHaveFocus();
  expect(agentsTab).toHaveAttribute("aria-selected", "true");
  expect(onGroupChange).toHaveBeenCalledExactlyOnceWith("agents");

  const activePanel = screen.getByRole("tabpanel", { name: "助手" });
  const rows = within(activePanel).getAllByRole("listitem");
  expect(rows).toHaveLength(6);
  expect(within(activePanel).getByText("调研助手")).toBeInTheDocument();
  expect(within(activePanel).getByText("文档助手")).toBeInTheDocument();

  const customSegment = container.querySelector('[data-segment-id="sales-agent"]');
  expect(customSegment).toHaveStyle({ backgroundColor: "rgb(156, 107, 255)" });

  fireEvent.keyDown(agentsTab, { key: "End" });
  expect(teamsTab).toHaveFocus();
  expect(teamsTab).toHaveAttribute("aria-selected", "true");

  fireEvent.keyDown(teamsTab, { key: "Home" });
  expect(agentsTab).toHaveFocus();
  expect(agentsTab).toHaveAttribute("aria-selected", "true");

  fireEvent.click(teamsTab);
  expect(teamsTab).toHaveAttribute("aria-selected", "true");
  expect(within(screen.getByRole("tabpanel", { name: "团队" })).getAllByRole("listitem")).toHaveLength(5);
});

it("受控分组切换仅通知外部回调，由外部属性决定激活标签与条目", () => {
  const onGroupChange = vi.fn();
  const { rerender } = render(
    <TokenBudget
      title="受控配额"
      totalLimit={50_000_000}
      groups={[agentGroup, teamGroup]}
      activeGroup="teams"
      onGroupChange={onGroupChange}
    />,
  );

  const agentsTab = screen.getByRole("tab", { name: "助手" });
  const teamsTab = screen.getByRole("tab", { name: "团队", selected: true });

  fireEvent.click(agentsTab);
  expect(onGroupChange).toHaveBeenCalledExactlyOnceWith("agents");
  expect(teamsTab).toHaveAttribute("aria-selected", "true");
  expect(within(screen.getByRole("tabpanel", { name: "团队" })).getAllByRole("listitem")).toHaveLength(5);

  rerender(
    <TokenBudget
      title="受控配额"
      totalLimit={50_000_000}
      groups={[agentGroup, teamGroup]}
      activeGroup="agents"
      onGroupChange={onGroupChange}
    />,
  );

  expect(agentsTab).toHaveAttribute("aria-selected", "true");
  expect(within(screen.getByRole("tabpanel", { name: "助手" })).getAllByRole("listitem")).toHaveLength(6);
});

it("安全处理零上限、空分组与不同量级紧凑格式化，不产生 NaN", () => {
  const { container, rerender } = render(
    <TokenBudget
      title="边界配额"
      totalLimit={0}
      groups={[
        {
          id: "edge",
          label: "边界",
          entries: [
            { id: "zero-limit", name: "零上限项", used: 500, limit: 0 },
            { id: "k-entry", name: "千级项", used: 2_500, limit: 4_000 },
            { id: "b-entry", name: "十亿级项", used: 1_500_000_000, limit: 2_000_000_000 },
          ],
        },
      ]}
      forecastText="配额未配置"
      forecastTone="danger"
    />,
  );

  expect(container.textContent).not.toContain("NaN");
  expect(container.textContent).not.toContain("Infinity");
  expect(screen.getByText("已用 0%")).toBeInTheDocument();
  expect(screen.getByText("/ 0 tokens")).toBeInTheDocument();
  expect(screen.getByText("配额未配置")).toHaveAttribute("data-tone", "danger");

  const rows = screen.getAllByRole("listitem");
  expect(rows[0]).toHaveAttribute("data-status", "normal");
  expect(within(rows[0]).getByText("500 / 0")).toBeInTheDocument();
  expect(within(rows[0]).getByText("0%")).toBeInTheDocument();
  expect(within(rows[1]).getByText("2.5K / 4K")).toHaveAccessibleDescription("2,500 / 4,000 Token");
  expect(within(rows[2]).getByText("1.5B / 2B")).toBeInTheDocument();
  expect(container.querySelectorAll(".ui-token-budget-segment")).toHaveLength(0);

  rerender(<TokenBudget title="空配额" totalLimit={10_000} groups={[]} />);
  expect(container.textContent).not.toContain("NaN");
  expect(screen.getByText("已用 0%")).toBeInTheDocument();
  expect(screen.getByText("0 项达预警，0 项超额")).toBeInTheDocument();
});

it("遵循减少动态效果偏好并支持自定义文案格式化", () => {
  const { container } = render(
    <MotionConfig reducedMotion="always">
      <TokenBudget
        title="自定义配额"
        totalUsed={12_000_000}
        totalLimit={20_000_000}
        groups={[agentGroup, teamGroup]}
        defaultGroup="teams"
        overLabel="已超出"
        sliderAriaLabel="调整告警比例"
        forecastText="用量平稳"
        forecastTone="neutral"
        formatAlertLabel={(t) => `告警线 ${t}%`}
        formatAlertSummary={(past, over) => `预警 ${past} / 超额 ${over}`}
        formatTotalSuffix={(limit) => `上限 ${limit}`}
        formatUsedPercent={(pct) => `占比 ${pct}%`}
      />
    </MotionConfig>,
  );

  const section = container.querySelector(".ui-token-budget");
  expect(section).toHaveAttribute("data-reduce", "true");
  expect(screen.getByText("12M")).toBeInTheDocument();
  expect(screen.getByText("上限 20M")).toBeInTheDocument();
  expect(screen.getByText("占比 60%")).toBeInTheDocument();
  expect(screen.getByText("告警线 80%")).toBeInTheDocument();
  expect(screen.getByText("预警 2 / 超额 1")).toBeInTheDocument();
  expect(screen.getByText("已超出")).toBeInTheDocument();
  expect(screen.getByText("用量平稳")).toHaveAttribute("data-tone", "neutral");
  expect(screen.getByRole("slider", { name: "调整告警比例" })).toBeInTheDocument();

  fireEvent.click(screen.getByRole("tab", { name: "助手" }));
  expect(screen.queryByText("2 个助手")).toBeNull();
  expect(screen.getByText("调研助手")).toBeInTheDocument();
});
