import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { Member } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { MemberAvatar, MemberProfileTrigger } from "./MemberAvatar";
import { MemberWork } from "./MemberWork";

stubDialogMethods();

const member: Member = {
  project_id: "p", channel_id: "c", id: "profile-avatar", name: "小林", status: "active",
  join_kind: "manual", created_at: "2026-12-20T00:00:00Z",
};
const work = {
  revision: 1, readOnly: false, onEdit: vi.fn(), onMention: vi.fn(), onQuestion: vi.fn(),
  onTask: vi.fn(), onRun: vi.fn(), onHistory: vi.fn(), onRuns: vi.fn(),
};

it("资料卡可用方向键选中头像，编辑时保留单选和 Tab 导航，按 Esc 逐层返回", () => {
  render(<MemberWork value={work}><MemberAvatar member={member} onRecipient={vi.fn()} /></MemberWork>);
  const trigger = screen.getByRole("button", { name: "成员头像 小林" });
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  const menu = screen.getByRole("menu", { name: "小林" });
  const avatar = within(menu).getByRole("menuitem", { name: "更换头像" });
  expect(avatar).toHaveAttribute("data-tip", "更换头像");
  expect(avatar).toHaveAttribute("aria-haspopup", "dialog");
  fireEvent.keyDown(menu, { key: "ArrowUp" });
  fireEvent.keyDown(menu, { key: "ArrowUp" });
  expect(avatar).toHaveFocus();
  fireEvent.click(avatar);
  const dialog = screen.getByRole("dialog", { name: "更换头像" });
  const shapes = within(dialog).getByRole("group", { name: "造型" });
  const selected = within(shapes).getByRole("radio", { checked: true });
  expect(selected).toHaveFocus();
  for (const key of ["ArrowUp", "ArrowDown", "Tab"]) {
    expect(fireEvent.keyDown(selected, { key })).toBe(true);
    expect(dialog).toBeVisible();
  }
  fireEvent.keyDown(selected, { key: "Escape" });
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(avatar).toHaveFocus();
  fireEvent.keyDown(avatar, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(trigger).toHaveFocus();
});

it("轻触资料卡头像可以选择并保存造型，再次打开时保留选择", () => {
  render(<MemberWork value={work}><MemberAvatar member={member} onRecipient={vi.fn()} /></MemberWork>);
  fireEvent.click(screen.getByRole("button", { name: "成员头像 小林" }));
  const avatar = screen.getByRole("menuitem", { name: "更换头像" });
  fireEvent.pointerDown(avatar, { pointerType: "touch" });
  fireEvent.click(avatar);
  const shapes = screen.getByRole("group", { name: "造型" });
  const choice = within(shapes).getAllByRole("radio", { checked: false })[0];
  const name = choice.getAttribute("aria-label")!;
  fireEvent.pointerDown(choice, { pointerType: "touch" });
  fireEvent.click(choice);
  expect(choice).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "保存头像" }));
  expect(avatar).toHaveFocus();
  fireEvent.click(avatar);
  expect(screen.getByRole("radio", { name })).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  expect(avatar).toHaveFocus();
  expect(work.onEdit).not.toHaveBeenCalled();
});

it.each([
  ["归档频道", { ...work, readOnly: true }, member],
  ["已退出成员", work, { ...member, status: "left" as const }],
  ["未开放编辑的视图", { ...work, onEdit: undefined }, member],
] as const)("%s 的资料卡只展示头像", (_, context, target) => {
  render(<MemberWork value={context}><MemberProfileTrigger member={target}>小林</MemberProfileTrigger></MemberWork>);
  fireEvent.click(screen.getByRole("button", { name: "查看成员 小林" }));
  const menu = screen.getByRole("menu", { name: "小林" });
  expect(within(menu).queryByRole("menuitem", { name: "更换头像" })).toBeNull();
});
