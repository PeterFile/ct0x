import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "../../i18n";
import type { Member, TaskDetails, TaskStatus } from "../../api/types";
import { TaskOverview, TaskRequirements } from "./TaskOverview";
import { taskActivity } from "./TaskTimeline";

const scope = { project_id: "p", channel_id: "c" };
const baseTask: TaskDetails = {
  ...scope,
  id: "t1",
  title: "排查构建失败",
  status: "running",
  assignee_member_id: "m1",
  created_at: "2026-12-20T09:15:00Z",
  revision: 1,
  impacts: [],
  startable: false,
};
const members: Member[] = [
  { ...scope, id: "m1", name: "林青", role: "工程", status: "active", join_kind: "manual", created_at: "2026-12-10T00:00:00Z" },
];

afterEach(() => {
  vi.restoreAllMocks();
});

describe("TaskOverview", () => {
  it("英文任务摘要保留中文任务名称，成员状态和无障碍名称跟随界面语言", async () => {
    const task = { ...baseTask, title: "已完成", activity: [{ kind: "started", actor: "m1", at: baseTask.created_at }] };
    const activity = taskActivity(task);
    await setLocale("en-US");
    try {
      render(<TaskOverview task={task} activity={activity} context={{ members, request: vi.fn(), revision: 1 }} />);
      expect(screen.getByRole("heading", { name: "已完成" })).toBeInTheDocument();
      expect(screen.getByText("In progress")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "View participants (1)" }));
      const dialog = within(screen.getByRole("dialog", { name: "Participants" }));
      expect(dialog.getByText("林青")).toBeInTheDocument();
      expect(dialog.getByText("Running")).toBeInTheDocument();
    } finally {
      await setLocale("zh-CN");
    }
  });

  it.each<{
    status: TaskStatus;
    pause_state?: "requested" | "paused";
    state: string;
    tone: string;
    label: string;
    mood: string;
  }>([
    { status: "blocked", state: "blocked", tone: "danger", label: "已受阻", mood: "blocked" },
    { status: "waiting_dependencies", state: "waiting_dependencies", tone: "neutral", label: "等待前置", mood: "waiting" },
    { status: "dependency_failed", state: "dependency_failed", tone: "danger", label: "前置失败", mood: "blocked" },
    { status: "failed", state: "failed", tone: "danger", label: "执行失败", mood: "blocked" },
    { status: "completed", state: "completed", tone: "success", label: "已完成", mood: "completed" },
    { status: "partial", state: "partial", tone: "warning", label: "部分完成", mood: "waiting" },
    { status: "awaiting_review", state: "awaiting_review", tone: "warning", label: "部分完成 待审阅", mood: "waiting" },
    { status: "waiting_answer", state: "waiting_answer", tone: "warning", label: "等待你", mood: "question" },
    { status: "running", pause_state: "requested", state: "pause_requested", tone: "warning", label: "已请求暂停", mood: "waiting" },
    { status: "running", pause_state: "paused", state: "paused", tone: "warning", label: "已暂停", mood: "unknown" },
    { status: "running", state: "running", tone: "brand", label: "进行中", mood: "working" },
    { status: "queued", state: "queued", tone: "brand", label: "待开始", mood: "waiting" },
    { status: "stopped", state: "stopped", tone: "neutral", label: "已停止", mood: "unknown" },
  ])("状态 $state 渲染为 tone=$tone 的胶囊徽章，与创建时间分栏展示，头像组匹配神情 $mood", ({ status, pause_state, state, tone, label, mood }) => {
    const task: TaskDetails = { ...baseTask, status, pause_state };
    const activity = taskActivity(task);
    const { container } = render(
      <TaskOverview
        task={task}
        activity={activity}
        context={{ members, request: vi.fn(), revision: 1 }}
      />,
    );

    const byline = container.querySelector(".task-byline")!;
    expect(byline).toBeTruthy();
    const badge = byline.querySelector<HTMLElement>(".ui-badge")!;
    expect(badge).toBeTruthy();
    expect(byline.querySelector("dt")).toHaveTextContent("任务状态");
    expect(byline.querySelector("dd")).toContainElement(badge);
    expect(badge).toHaveAttribute("data-state", state);
    expect(badge).toHaveAttribute("data-tone", tone);
    expect(badge).toHaveTextContent(label);
    expect(badge.querySelector("svg.status-mark")).toHaveAttribute("data-state", state);

    expect(byline.querySelector(".task-owner")).toBeNull();
    expect(byline).not.toHaveTextContent(/负责人|待分派/);

    const created = within(byline as HTMLElement).getByRole("button", { name: /^创建于 / });
    expect(created).toHaveClass("task-created");
    expect(badge.contains(created)).toBe(false);

    const group = screen.getByRole("group", { name: "参与成员" });
    const avatar = group.querySelector(".avatar-art");
    expect(avatar).toHaveAttribute("width", "32");
    expect(avatar).toHaveAttribute("height", "32");
    expect(avatar).toHaveAttribute("data-mood", mood);
  });

  it("任务摘要只展示有效创建时间和已选择的工作仓库", () => {
    const task = { ...baseTask, repository_ids: ["repo-1", "repo-2"] };
    const view = (value: TaskDetails) => <TaskOverview task={value} activity={taskActivity(value)}
      context={{ members, request: vi.fn(), revision: 1 }} />;
    const { rerender } = render(view(task));
    const labels = () => screen.getAllByRole("term").map(item => item.textContent);
    expect(labels()).toEqual(["任务状态", "创建时间", "工作仓库"]);
    expect(screen.getAllByRole("definition")[2]).toHaveTextContent("2 个");
    expect(screen.getByRole("button", { name: /^创建于 / }).querySelector("time")).toHaveAttribute("datetime", task.created_at);
    rerender(view({ ...task, created_at: "0001-01-01T00:00:00Z", repository_ids: [] }));
    expect(labels()).toEqual(["任务状态"]);
    expect(screen.queryByRole("button", { name: /^创建于 / })).toBeNull();
  });

  it("方向键打开任务菜单，按回车只执行选中操作，切换任务后关闭旧菜单", () => {
    const worktrees = vi.fn();
    const stop = vi.fn();
    const renderOverview = (task: TaskDetails) => <TaskOverview task={task} activity={taskActivity(task)}
      context={{ members, request: vi.fn(), revision: 1 }}
      moreActions={{ worktrees: { onSelect: worktrees }, stop: { onSelect: stop } }} />;
    const { rerender } = render(renderOverview(baseTask));
    const trigger = screen.getByRole("button", { name: "更多任务操作" });
    fireEvent.keyDown(trigger, { key: "ArrowUp" });
    const menu = screen.getByRole("menu", { name: "任务操作" });
    expect(menu).toHaveFocus();
    expect(within(menu).getByRole("menuitem", { name: "工作树" })).toHaveAttribute("aria-haspopup", "dialog");
    expect(menu).toHaveAttribute("aria-activedescendant", within(menu).getByRole("menuitem", { name: "停止任务" }).id);
    fireEvent.keyDown(menu, { key: "Home" });
    fireEvent.keyDown(menu, { key: "Enter", isComposing: true });
    expect(worktrees).not.toHaveBeenCalled();
    fireEvent.keyDown(menu, { key: "Enter" });
    expect(worktrees).toHaveBeenCalledTimes(1);
    expect(stop).not.toHaveBeenCalled();
    expect(trigger).not.toHaveFocus();
    fireEvent.click(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();
    rerender(renderOverview({ ...baseTask, id: "t2" }));
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("纯图标更多按钮打开任务操作菜单，仅包含引用与停止项，支持再次点击关闭和 Esc 恢复焦点", () => {
    const onQuote = vi.fn();
    const onStop = vi.fn();
    const activity = taskActivity(baseTask);
    const { rerender } = render(
      <TaskOverview
        task={baseTask}
        activity={activity}
        context={{ members, request: vi.fn(), revision: 1 }}
        moreActions={{
          quote: { label: "在频道引用任务", onSelect: onQuote },
          stop: { onSelect: onStop },
        }}
      />,
    );

    const trigger = screen.getByRole("button", { name: "更多任务操作" });
    expect(trigger).toHaveClass("icon-button", "task-more-trigger");
    expect(trigger).toHaveAttribute("data-tip", "更多");
    expect(trigger).toHaveAttribute("aria-haspopup", "menu");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger.textContent).toBe("");
    expect(trigger.querySelectorAll("svg")).toHaveLength(1);

    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    const menu = screen.getByRole("menu", { name: "任务操作" });
    const items = within(menu).getAllByRole("menuitem");
    expect(items.map(item => item.textContent)).toEqual(["在频道引用任务", "停止任务"]);
    expect(within(menu).getAllByRole("separator")).toHaveLength(1);

    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    expect(screen.queryByRole("menu", { name: "任务操作" })).toBeNull();
    expect(trigger).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(trigger);
    fireEvent.keyDown(screen.getByRole("menu", { name: "任务操作" }), { key: "Escape" });
    expect(screen.queryByRole("menu", { name: "任务操作" })).toBeNull();
    expect(trigger).toHaveFocus();

    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "在频道引用任务" }));
    expect(onQuote).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("menu")).toBeNull();

    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "停止任务" }));
    expect(onStop).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("menu")).toBeNull();

    fireEvent.click(trigger);
    expect(screen.getByRole("menu", { name: "任务操作" })).toBeVisible();
    rerender(
      <TaskOverview
        task={{ ...baseTask, id: "t2" }}
        activity={activity}
        context={{ members, request: vi.fn(), revision: 1 }}
        moreActions={{
          quote: { label: "在频道引用任务", onSelect: onQuote },
          stop: { onSelect: onStop },
        }}
      />,
    );
    expect(screen.queryByRole("menu", { name: "任务操作" })).toBeNull();

    rerender(
      <TaskOverview
        task={baseTask}
        activity={activity}
        context={{ members, request: vi.fn(), revision: 1 }}
      />,
    );
    expect(screen.queryByRole("button", { name: "更多任务操作" })).toBeNull();
  });
});

describe("TaskRequirements", () => {
  it("分组展示目标与约束，并保留去重和兜底逻辑", () => {
    const { rerender } = render(
      <TaskRequirements
        task={{
          ...baseTask,
          description: "目标摘要：排查构建失败\n先复现 CI 环境下的编译错误并定位根因",
          requirement: "不得修改公共协议字段",
        }}
      />,
    );

    const goalSection = screen.getByRole("region", { name: "目标" });
    expect(goalSection.tagName).toBe("SECTION");
    expect(goalSection).toHaveClass("task-requirements");
    expect(goalSection.querySelector(".task-requirements-label")).toHaveTextContent("目标");
    expect(goalSection.querySelector(".task-requirements-content .ops-prose")).toHaveTextContent(
      "先复现 CI 环境下的编译错误并定位根因",
    );
    expect(goalSection).not.toHaveTextContent("目标摘要：");

    const constraintSection = screen.getByRole("region", { name: "约束" });
    expect(constraintSection.tagName).toBe("SECTION");
    expect(constraintSection).toHaveClass("task-requirements");
    expect(constraintSection.querySelector(".task-requirements-label")).toHaveTextContent("约束");
    expect(constraintSection.querySelector(".task-requirements-content .ops-prose")).toHaveTextContent(
      "不得修改公共协议字段",
    );

    rerender(
      <TaskRequirements
        task={{
          ...baseTask,
          description: "保证兼容旧配置并输出诊断报告",
          requirement: "兼容旧配置",
        }}
      />,
    );
    expect(screen.getByRole("region", { name: "目标" })).toBeVisible();
    expect(screen.queryByRole("region", { name: "约束" })).toBeNull();

    rerender(
      <TaskRequirements
        task={{
          ...baseTask,
          description: baseTask.title,
          requirement: baseTask.title,
        }}
      />,
    );
    expect(screen.queryByRole("region", { name: "目标" })).toBeNull();
    expect(screen.queryByRole("region", { name: "约束" })).toBeNull();

    rerender(
      <TaskRequirements
        task={{
          ...baseTask,
          description: "",
          mandate: {
            ...scope,
            id: "md1",
            task_id: baseTask.id,
            task_revision: 1,
            authority_generation: 1,
            objective: "补齐发布前校验清单",
            status: "active",
            created_at: baseTask.created_at,
          },
        }}
      />,
    );
    expect(screen.getByRole("region", { name: "目标" }).querySelector(".task-requirements-content")).toHaveTextContent(
      "补齐发布前校验清单",
    );
  });

  it("长目标被截断时支持展开与收起全文", () => {
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(80);
    vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(220);

    render(
      <TaskRequirements
        task={{
          ...baseTask,
          description: "这是一段较长的目标说明，用于在卡片内触发四行截断后的展开与收起交互。",
        }}
      />,
    );

    const goalSection = screen.getByRole("region", { name: "目标" });
    const prose = goalSection.querySelector(".ops-prose")!;
    expect(prose).toHaveAttribute("data-expanded", "false");

    const toggle = within(goalSection).getByRole("button", { name: "展开目标全文" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(toggle);
    expect(prose).toHaveAttribute("data-expanded", "true");
    expect(toggle).toHaveTextContent("收起目标全文");
    expect(toggle).toHaveAttribute("aria-expanded", "true");

    fireEvent.click(toggle);
    expect(prose).toHaveAttribute("data-expanded", "false");
    expect(toggle).toHaveTextContent("展开目标全文");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
  });
});
