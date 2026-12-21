import { fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import type { Channel, Project } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { summarizeInbox } from "../inbox/inboxData";
import { ProjectTree, projectMarks } from "./ProjectTree";

beforeAll(stubDialogMethods);

const projects: Project[] = [
  { id: "p1", workspace_id: "w1", node_id: "n1", name: "核心平台", created_at: "2026-01-01T00:00:00Z" },
  { id: "p2", workspace_id: "w1", node_id: "n1", name: "计费中心", created_at: "2026-01-02T00:00:00Z" },
];

const channels: Channel[] = [
  { id: "c1", project_id: "p1", name: "架构评审", created_at: "2026-01-01T00:00:00Z" },
];

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

function footerLabels(dialog: HTMLElement) {
  const footer = dialog.querySelector("footer.ui-dialog-footer")!;
  return within(footer as HTMLElement).getAllByRole("button").map(button => button.textContent);
}

it("只在成功读到空集合时合并创建入口，归档或读取失败保留原入口", () => {
  const actions = { onChannel: vi.fn(), onProject: vi.fn(), onMutation: vi.fn(), onDeleted: vi.fn() };
  const view = render(<ProjectTree {...actions} projects={[]} />);
  expect(screen.getByRole("button", { name: "创建空白项目" })).toBeVisible();
  expect(screen.getByRole("button", { name: "从文件夹创建" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "新建项目" })).toBeNull();
  expect(screen.queryByRole("button", { name: "打开已有文件夹" })).toBeNull();
  view.rerender(<ProjectTree {...actions} projects={[{ ...projects[0], archived_at: projects[0].created_at }]} />);
  expect(screen.queryByText("创建空白项目")).toBeNull();
  expect(screen.getByRole("button", { name: "新建项目" })).toBeVisible();
  view.rerender(<ProjectTree {...actions} projects={projects} projectId="p1" channels={[]} />);
  expect(screen.queryByRole("button", { name: /新建频道/ })).toBeNull();
  expect(screen.getByRole("button", { name: "创建第一个频道" })).toBeVisible();
  view.rerender(<ProjectTree {...actions} projects={projects} projectId="p1" channels={[]} error alerts={<p role="alert">频道读取失败</p>} />);
  expect(screen.queryByText("创建第一个频道")).toBeNull();
  expect(screen.getByRole("alert")).toHaveTextContent("频道读取失败");
});

it("首个频道表单锁定原项目，失效时不改建其他项目", async () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  const props = { projects, channels: [], onProject: vi.fn(), onChannel: vi.fn(), onMutation: vi.fn(), onDeleted: vi.fn() };
  const view = render(<ProjectTree {...props} projectId="p1" />);
  fireEvent.click(screen.getByText("创建第一个频道"));
  const modal = within(screen.getByRole("dialog", { name: "在「核心平台」中新建频道" }));
  const input = modal.getByRole("textbox", { name: "频道名称" });
  fireEvent.change(input, { target: { value: "进度" } });
  view.rerender(<ProjectTree {...props} projectId="p2" />);
  fireEvent.click(modal.getByRole("button", { name: "创建" }));
  expect(await modal.findByRole("alert")).toHaveTextContent("原项目已变更");
  expect(send).not.toHaveBeenCalled();
  expect(input).toHaveValue("进度");
});

it("新建表单仅有一处关闭，空白名称在原位重填，放弃前能继续编辑", () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  render(<ProjectTree projects={projects} projectId="p1" channels={channels}
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "折叠频道 核心平台" }));
  fireEvent.click(screen.getByRole("button", { name: "在「核心平台」中新建频道" }));
  const dialog = screen.getByRole("dialog", { name: "在「核心平台」中新建频道" });
  const form = within(dialog);
  const name = form.getByRole("textbox", { name: "频道名称" });
  const description = form.getByRole("textbox", { name: "简介（可选）" });
  expect(footerLabels(dialog)).toEqual(["创建"]);
  expect(description).not.toHaveAttribute("placeholder");
  fireEvent.change(name, { target: { value: "  " } });
  fireEvent.change(description, { target: { value: "本周访谈" } });
  description.focus();
  fireEvent.click(form.getByRole("button", { name: "创建" }));
  expect(name).toHaveFocus();
  expect(name).toHaveAccessibleDescription("请输入名称。");
  fireEvent.change(name, { target: { value: "周报" } });
  expect(form.queryByRole("alert")).toBeNull();
  fireEvent.click(form.getByRole("button", { name: "关闭弹窗" }));
  expect(form.getByText("关闭会放弃本次填写的内容。")).toBeVisible();
  fireEvent.click(form.getByRole("button", { name: "继续填写" }));
  expect(name).toHaveValue("周报");
  expect(description).toHaveValue("本周访谈");
  fireEvent.click(dialog);
  fireEvent.click(form.getByRole("button", { name: "放弃填写" }));
  expect(dialog).not.toBeVisible();
  expect(send).not.toHaveBeenCalled();
});

it("折叠后恢复项目未读合计，隐藏来源不从合计消失，频道菜单可用键盘退出", () => {
  const source = { project_id: "p1", project_name: "核心平台", channel_id: "c1", channel_name: "架构评审", unread: 2, mentions: 0, through_message_id: "m1" };
  const props = { projects, channels, projectId: "p1", channelId: "c1", onProject: vi.fn(), onChannel: vi.fn(), onMutation: vi.fn(), onDeleted: vi.fn() };
  const view = render(<ProjectTree {...props} inbox={summarizeInbox([source])} />);
  const project = screen.getByRole("button", { name: "核心平台" });
  const channel = screen.getByRole("button", { name: "架构评审" });
  expect(project).not.toHaveTextContent("未读");
  expect(project).toHaveAccessibleDescription("2 条未读");
  expect(channel).toHaveTextContent("未读 2");
  fireEvent.click(screen.getByRole("button", { name: "折叠其他频道 核心平台" }));
  expect(project).toHaveTextContent("未读 2");
  expect(channel).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "展开频道 核心平台" }));
  view.rerender(<ProjectTree {...props} inbox={summarizeInbox([source, { ...source, channel_id: "hidden", unread: 1 }])} />);
  expect(project).toHaveTextContent("未读 3");
  fireEvent.keyDown(channel, { key: "F10", shiftKey: true });
  const menu = screen.getByRole("menu", { name: "频道 架构评审 操作" });
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(channel).toHaveFocus();
});

it("项目与频道弹窗保持次主按钮顺序、单行删除确认标签与文本输入框，并可关闭删除提示", async () => {
  const send = vi.fn(async () => Response.json({ scope: { project_id: "p1" }, audit_id: "a1" }));
  vi.stubGlobal("fetch", send);
  const onDeleted = vi.fn();
  const inbox = summarizeInbox([
    { project_id: "p1", project_name: "核心平台", channel_id: "c1", channel_name: "架构评审", unread: 2, mentions: 0, through_message_id: "m1" },
  ]);
  const marks = projectMarks(projects);
  expect([...marks.values()].every(mark => mark.shape === 0)).toBe(true);

  render(<ProjectTree
    projects={projects}
    channels={channels}
    projectId="p1"
    inbox={inbox}
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={vi.fn()}
    onDeleted={onDeleted}
  />);

  expect(screen.getByRole("button", { name: "核心平台" })).toHaveAttribute("data-unread", "true");
  expect(screen.getByRole("button", { name: "架构评审" }).closest(".tree-scope-row")).toHaveAttribute("data-unread", "true");

  fireEvent.click(screen.getByRole("button", { name: "新建项目" }));
  const createDialog = screen.getByRole("dialog", { name: "新建空白项目" });
  expect(within(createDialog).getByRole("textbox", { name: "项目名称" })).toHaveAttribute("placeholder", "例如：核心平台");
  expect(within(createDialog).getByRole("textbox", { name: "项目名称" })).toHaveFocus();
  expect(within(createDialog).getByRole("button", { name: "关闭弹窗" })).toBeVisible();
  expect(footerLabels(createDialog)).toEqual(["创建"]);
  fireEvent.click(createDialog);
  expect(createDialog).not.toBeVisible();

  fireEvent.click(screen.getByRole("button", { name: "管理项目 核心平台" }));
  const settingsDialog = screen.getByRole("dialog", { name: "项目设置" });
  expect(footerLabels(settingsDialog)).toEqual(["归档", "关闭", "保存"]);
  expect(screen.getByRole("button", { name: "关闭" })).toBeVisible();

  fireEvent.click(within(settingsDialog).getByRole("button", { name: "永久删除项目" }));
  const deleteDialog = screen.getByRole("dialog", { name: "永久删除项目" });
  const confirmInput = within(deleteDialog).getByRole("textbox", { name: "输入名称 核心平台 确认" });
  expect(confirmInput.tagName).toBe("INPUT");
  expect(confirmInput).toHaveAttribute("type", "text");
  expect(confirmInput).toHaveAttribute("name", "confirm_name");
  expect(confirmInput).toHaveFocus();
  expect(confirmInput.closest("label")?.querySelectorAll(":scope > span.ws-field-label")).toHaveLength(1);
  expect(footerLabels(deleteDialog)).toEqual(["返回设置", "确认永久删除"]);

  const confirmButton = within(deleteDialog).getByRole("button", { name: "确认永久删除" });
  expect(confirmButton).toBeDisabled();
  fireEvent.change(confirmInput, { target: { value: "核心平台 " } });
  expect(confirmButton).toBeDisabled();
  fireEvent.change(confirmInput, { target: { value: "核心平台" } });
  expect(confirmButton).toBeEnabled();

  fireEvent.click(confirmButton);
  const notice = await screen.findByText("核心平台已永久删除。");
  expect(notice).toBeVisible();
  expect(onDeleted).toHaveBeenCalledWith({ project_id: "p1" });
  fireEvent.click(screen.getByRole("button", { name: "关闭删除结果" }));
  expect(screen.queryByText("核心平台已永久删除。")).toBeNull();
});

it("频道右键菜单支持设置、归档与恢复、删除确认，并遵循已归档项目与 Esc 焦点恢复", async () => {
  const send = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (init?.method === "PATCH") {
      if (url.endsWith("/c-fail")) {
        return Response.json({ error: { code: "conflict", message: "频道正在执行任务，暂无法归档。" } }, { status: 409 });
      }
      return Response.json({ id: "c1", project_id: "p1", name: "架构评审", created_at: "2026-01-01T00:00:00Z" });
    }
    if (url.includes("/members")) return Response.json({ items: [], next_cursor: "" });
    if (url.includes("/policy")) return Response.json({});
    return Response.json({});
  });
  vi.stubGlobal("fetch", send);
  const onMutation = vi.fn();

  const treeProjects: Project[] = [
    ...projects,
    { id: "p3", workspace_id: "w1", node_id: "n1", name: "历史项目", created_at: "2026-01-03T00:00:00Z", archived_at: "2026-02-01T00:00:00Z" },
  ];
  const treeChannels: Channel[] = [
    { id: "c1", project_id: "p1", name: "架构评审", created_at: "2026-01-01T00:00:00Z" },
    { id: "c-fail", project_id: "p1", name: "发布值守", created_at: "2026-01-02T00:00:00Z" },
    { id: "c2", project_id: "p1", name: "旧版讨论", created_at: "2026-01-03T00:00:00Z", archived_at: "2026-02-01T00:00:00Z" },
  ];

  const { rerender } = render(<ProjectTree
    projects={treeProjects}
    channels={treeChannels}
    projectId="p1"
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={onMutation}
    onDeleted={vi.fn()}
  />);

  expect(screen.getByRole("button", { name: "管理频道 架构评审" })).toBeInTheDocument();
  const activeButton = screen.getByRole("button", { name: "架构评审" });
  const activeRow = activeButton.closest(".tree-scope-row") as HTMLElement;

  fireEvent.contextMenu(activeRow, { clientX: 80, clientY: 120 });
  expect(activeRow).toHaveAttribute("data-menu-open", "true");
  const menu = screen.getByRole("menu", { name: "频道 架构评审 操作" });
  expect(within(menu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["频道设置", "归档频道", "删除频道"]);
  expect(within(menu).getByText("架构评审")).toBeVisible();
  const separator = within(menu).getByRole("separator");
  expect(separator.previousElementSibling).toHaveTextContent("归档频道");
  expect(separator.nextElementSibling).toHaveTextContent("删除频道");

  fireEvent.keyDown(menu, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(activeRow).not.toHaveAttribute("data-menu-open");
  expect(activeButton).toHaveFocus();

  fireEvent.contextMenu(activeRow, { clientX: 80, clientY: 120 });
  fireEvent.click(screen.getByRole("menuitem", { name: "频道设置" }));
  expect(screen.queryByRole("menu")).toBeNull();
  const settingsDialog = screen.getByRole("dialog", { name: "频道设置" });
  expect(settingsDialog).toBeVisible();
  fireEvent.click(within(settingsDialog).getByRole("button", { name: "关闭" }));

  fireEvent.contextMenu(activeRow, { clientX: 80, clientY: 120 });
  fireEvent.click(screen.getByRole("menuitem", { name: "归档频道" }));
  await vi.waitFor(() => expect(onMutation).toHaveBeenCalledWith("channel"));
  const archiveCall = send.mock.calls.find(([url, init]) => String(url) === "/api/v1/projects/p1/channels/c1" && init?.method === "PATCH");
  expect(JSON.parse(String(archiveCall?.[1]?.body))).toEqual({ archived: true });

  const failRow = screen.getByRole("button", { name: "发布值守" }).closest(".tree-scope-row") as HTMLElement;
  fireEvent.contextMenu(failRow, { clientX: 80, clientY: 150 });
  fireEvent.click(screen.getByRole("menuitem", { name: "归档频道" }));
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveAttribute("data-tone", "danger");
  expect(alert).toHaveTextContent("频道正在执行任务，暂无法归档。");
  expect(alert).toHaveTextContent("归档频道「发布值守」失败");
  fireEvent.click(within(alert).getByRole("button", { name: "关闭错误提示" }));
  expect(screen.queryByRole("alert")).toBeNull();

  fireEvent.contextMenu(activeRow, { clientX: 80, clientY: 120 });
  fireEvent.click(screen.getByRole("menuitem", { name: "删除频道" }));
  const deleteDialog = screen.getByRole("dialog", { name: "永久删除频道" });
  expect(deleteDialog).toBeVisible();
  expect(within(deleteDialog).getByRole("textbox", { name: "输入名称 架构评审 确认" })).toHaveFocus();
  fireEvent.click(within(deleteDialog).getByRole("button", { name: "关闭弹窗" }));

  const archivedRow = screen.getByRole("button", { name: "旧版讨论" }).closest(".tree-scope-row") as HTMLElement;
  fireEvent.contextMenu(archivedRow, { clientX: 80, clientY: 200 });
  const archivedMenu = screen.getByRole("menu", { name: "频道 旧版讨论 操作" });
  expect(within(archivedMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["频道设置", "恢复频道", "删除频道"]);
  fireEvent.click(within(archivedMenu).getByRole("menuitem", { name: "恢复频道" }));
  await vi.waitFor(() => expect(onMutation).toHaveBeenCalledTimes(2));
  const restoreCall = send.mock.calls.find(([url, init]) => String(url) === "/api/v1/projects/p1/channels/c2" && init?.method === "PATCH");
  expect(JSON.parse(String(restoreCall?.[1]?.body))).toEqual({ archived: false });

  rerender(<ProjectTree
    projects={treeProjects}
    channels={[{ id: "c3", project_id: "p3", name: "归档内频道", created_at: "2026-01-04T00:00:00Z" }]}
    projectId="p3"
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={onMutation}
    onDeleted={vi.fn()}
  />);

  const inArchivedProjectRow = screen.getByRole("button", { name: "归档内频道" }).closest(".tree-scope-row") as HTMLElement;
  fireEvent.contextMenu(inArchivedProjectRow, { clientX: 80, clientY: 120 });
  const inArchivedMenu = screen.getByRole("menu", { name: "频道 归档内频道 操作" });
  expect(within(inArchivedMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["频道设置", "删除频道"]);
  expect(within(inArchivedMenu).getAllByRole("separator")).toHaveLength(1);

  rerender(<ProjectTree
    projects={treeProjects}
    channels={[]}
    projectId="p2"
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={onMutation}
    onDeleted={vi.fn()}
  />);
  expect(screen.queryByRole("menu")).toBeNull();
});
