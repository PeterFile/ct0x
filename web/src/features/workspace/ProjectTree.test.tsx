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
  const createDialog = screen.getByRole("dialog", { name: "新建项目" });
  expect(within(createDialog).getByRole("textbox", { name: "名称" })).toHaveAttribute("placeholder", "例如：核心平台");
  expect(within(createDialog).getByRole("textbox", { name: "名称" })).toHaveFocus();
  expect(footerLabels(createDialog)).toEqual(["关闭", "创建"]);
  fireEvent.click(createDialog);
  expect(createDialog).not.toBeVisible();

  fireEvent.click(screen.getByRole("button", { name: "管理项目 核心平台" }));
  const settingsDialog = screen.getByRole("dialog", { name: "项目设置" });
  expect(footerLabels(settingsDialog)).toEqual(["关闭", "归档", "保存"]);
  expect(screen.getByRole("button", { name: "关闭" })).toBeVisible();

  fireEvent.click(within(settingsDialog).getByRole("button", { name: "永久删除" }));
  const deleteDialog = screen.getByRole("dialog", { name: "永久删除项目" });
  const confirmInput = within(deleteDialog).getByRole("textbox", { name: "输入名称 核心平台 确认" });
  expect(confirmInput.tagName).toBe("INPUT");
  expect(confirmInput).toHaveAttribute("type", "text");
  expect(confirmInput).toHaveAttribute("name", "confirm_name");
  expect(confirmInput).toHaveFocus();
  expect(confirmInput.closest("label")?.querySelectorAll(":scope > span.ws-field-label")).toHaveLength(1);
  expect(footerLabels(deleteDialog)).toEqual(["返回", "确认永久删除"]);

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
  fireEvent.click(screen.getByRole("button", { name: "关闭提示" }));
  expect(screen.queryByText("核心平台已永久删除。")).toBeNull();
});
