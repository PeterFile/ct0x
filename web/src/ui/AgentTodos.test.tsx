import { fireEvent, render, screen, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { AgentTodos, type AgentTodo } from "./AgentTodos";

const split = { kind: "split", group: "report", reason: "分别检查来源与结论" } as const;
const items: AgentTodo[] = [
  { id: "source", title: "查看来源", state: "done", change: split, detail: "已核实来源" },
  { id: "review", title: "审阅结论", state: "waiting", change: split, detail: "待负责人确认" },
  { id: "old", title: "整理旧表", state: "dropped", change: { kind: "dropped", reason: "已取消" }, detail: "旧表已归档" },
  { id: "save", title: "保存报告", state: "pending", change: { kind: "added", reason: "需要留档" } },
];

it("拆分按组计数，隐藏变更仅收起说明和移除项，保留待办进度与已展开的详情", () => {
  render(<AgentTodos title="报告" items={items} />);
  const progress = screen.getByRole("progressbar", { name: "报告" });
  expect(progress).toHaveAttribute("aria-valuenow", "1");
  expect(progress).toHaveAttribute("aria-valuemax", "3");
  expect(screen.getByText("1 拆分")).toBeVisible();
  expect(screen.getByText("1 新增")).toBeVisible();
  expect(screen.getByText("1 移除")).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("等待你处理");
  fireEvent.click(screen.getByLabelText("审阅结论"));
  expect(screen.getByText("待负责人确认")).toBeVisible();
  const toggle = screen.getByRole("switch", { name: "显示变更" });
  fireEvent.click(toggle);
  expect(toggle).not.toBeChecked();
  expect(screen.getAllByRole("listitem")).toHaveLength(3);
  expect(screen.getByRole("list")).toHaveTextContent("保存报告");
  expect(screen.getByText("待负责人确认")).toBeVisible();
  expect(screen.getByText("整理旧表").closest("[inert]")).not.toBeNull();
  expect(progress).toHaveAttribute("aria-valuemax", "3");
  fireEvent.click(toggle);
  expect(screen.getByText("整理旧表").closest("[inert]")).toBeNull();
  fireEvent.click(screen.getByLabelText("查看来源"));
  expect(screen.getByText("待负责人确认")).not.toBeVisible();
  expect(screen.getByText("已核实来源")).toBeVisible();
  fireEvent.click(screen.getByLabelText("查看来源"));
  expect(screen.getByText("已核实来源")).not.toBeVisible();
});

it("受控开关与步骤遵循外部状态，运行中、等待、完成和移除随输入更新", () => {
  const change = vi.fn();
  const expand = vi.fn();
  const active: AgentTodo = {
    id: "compare", title: "比较记录", state: "running", time: "1:30",
    agent: { name: "核验员", steps: [
      { id: "read", title: "读取历史", state: "done", time: "两项" },
      { id: "check", title: "核对日期", state: "running" },
    ] },
  };
  const view = (expandedId: string | null, rows: AgentTodo[]) => <MotionConfig reducedMotion="always">
    <AgentTodos title="核验" items={rows} expandedId={expandedId} onExpandedChange={expand}
      showChanges={false} onShowChangesChange={change} />
  </MotionConfig>;
  const { rerender } = render(view(null, [active, ...items]));
  expect(screen.getByText("1 / 2 步")).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("进行中");
  fireEvent.click(screen.getByRole("switch"));
  expect(change).toHaveBeenCalledExactlyOnceWith(true);
  expect(screen.getByRole("switch")).not.toBeChecked();
  fireEvent.click(screen.getByLabelText("比较记录"));
  expect(expand).toHaveBeenCalledExactlyOnceWith("compare");
  expect(screen.getByText("读取历史")).not.toBeVisible();
  rerender(view("compare", [active, ...items]));
  expect(screen.getByText("读取历史")).toBeVisible();
  expect(screen.getByText("两项")).toBeVisible();
  fireEvent.click(screen.getByLabelText("比较记录"));
  expect(expand).toHaveBeenLastCalledWith(null);
  rerender(view(null, [items[0]]));
  expect(screen.queryByText("读取历史")).toBeNull();
  expect(screen.getByRole("status")).toHaveTextContent("已完成");
  expect(screen.getByRole("progressbar")).toHaveAttribute("aria-valuenow", "1");
});

it("只有传入的操作可点击，禁用时不执行，也不触发表单提交", () => {
  const action = vi.fn();
  const submit = vi.fn();
  const view = (disabled: boolean) => <form onSubmit={submit}>
    <AgentTodos title="核验" items={[{ ...items[1], action: { label: "确认", onClick: action, disabled } }]} />
  </form>;
  const { rerender } = render(view(true));
  fireEvent.click(screen.getByRole("button", { name: "确认" }));
  expect(action).not.toHaveBeenCalled();
  rerender(view(false));
  fireEvent.click(screen.getByRole("button", { name: "确认" }));
  expect(action).toHaveBeenCalledTimes(1);
  expect(submit).not.toHaveBeenCalled();
  expect(screen.getByText("待负责人确认")).not.toBeVisible();
});

it("没有当前项时不宣告完成或展示无意义的进度", () => {
  render(<AgentTodos title="当天记录" items={[]} />);
  expect(screen.queryByRole("progressbar")).toBeNull();
  expect(screen.queryByRole("switch")).toBeNull();
  expect(screen.getByRole("status")).not.toHaveTextContent("已完成");
});

it("紧凑列表保留普通待办的可访问说明和关联项的受控选中操作", () => {
  const select = vi.fn();
  render(<AgentTodos variant="compact" items={[
    { id: "read", title: "阅读", state: "pending", label: "阅读 待开始", note: "待办", description: "今天创建" },
    { id: "write", title: "撰写", icon: null, label: "撰写 进行中", note: "关联任务", description: "由小张撰写", selected: false, onSelect: select },
  ]} />);
  const pending = screen.getByRole("group", { name: "阅读 待开始" });
  expect(pending).toHaveAccessibleDescription("今天创建");
  expect(within(pending).queryByRole("button")).toBeNull();
  const linked = screen.getByRole("button", { name: "撰写 进行中" });
  expect(linked).toHaveAccessibleDescription("由小张撰写");
  fireEvent.click(linked);
  expect(select).toHaveBeenCalledTimes(1);
  expect(linked).toHaveAttribute("aria-pressed", "false");
  expect(screen.queryByRole("switch")).toBeNull();
});
