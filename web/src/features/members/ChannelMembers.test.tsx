import { useState } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { Member } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { ChannelMembers } from "./ChannelMembers";
import { MemberAvatar } from "./MemberAvatar";
import { MemberWork } from "./MemberWork";

stubDialogMethods();

const member: Member = {
  id: "m1", project_id: "p", channel_id: "c", name: "林青", role: "开发", status: "active", join_kind: "manual", created_at: "2026-12-03T12:00:00Z",
};

function Toolbar({ members, initialOpen = false }: { members: Member[]; initialOpen?: boolean }) {
  const [open, setOpen] = useState(initialOpen);
  return <ChannelMembers path="/api/v1/projects/p/channels/c" open={open} onOpenChange={setOpen}
    members={members} providers={[]} profiles={[]} onMention={vi.fn()} onMutation={vi.fn()} />;
}

it("顶栏只统计已加入成员，第五人显示 +1，展开后仍能查看退出记录和成员快捷操作", async () => {
  const members = ["林青", "沈一", "李明", "徐阳", "李佳"].map((name, index) => ({ ...member, id: String(index), name }));
  render(<Toolbar members={[{ ...member, name: "小周", status: "left" }, ...members]} />);
  const trigger = screen.getByRole("button", { name: "频道成员，共 5 人" });
  expect(trigger).toHaveTextContent("+1");
  fireEvent.click(trigger);
  const panel = screen.getByRole("dialog", { name: "频道成员" });
  await waitFor(() => expect(panel).toHaveFocus());
  expect(within(panel).getByRole("article", { name: "小周 已退出" })).toBeVisible();
  const more = within(panel).getByRole("button", { name: "成员操作 李佳" });
  fireEvent.click(more);
  const edit = screen.getByRole("menuitem", { name: "编辑李佳" });
  fireEvent.pointerDown(edit);
  fireEvent.keyDown(edit, { key: "Escape" });
  expect(more).toHaveFocus();
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  fireEvent.keyDown(more, { key: "Escape" });
  await waitFor(() => expect(trigger).toHaveFocus());
  expect(trigger).toHaveAttribute("aria-expanded", "false");
});

it("空频道也能展开名单，添加菜单和编辑弹窗保留外层名单、关闭后回到添加入口", async () => {
  render(<Toolbar members={[]} />);
  const trigger = screen.getByRole("button", { name: "频道成员，共 0 人" });
  fireEvent.click(trigger);
  const panel = screen.getByRole("dialog", { name: "频道成员" });
  await waitFor(() => expect(panel).toHaveFocus());
  expect(within(panel).getByText("暂无频道成员")).toBeVisible();
  const add = within(panel).getByRole("button", { name: "添加 Bot" });
  fireEvent.keyDown(add, { key: "ArrowDown" });
  const menu = screen.getByRole("menu", { name: "添加成员" });
  expect(within(menu).getByRole("menuitem", { name: "选用已有 Bot" })).toBeVisible();
  const blank = within(menu).getByRole("menuitem", { name: "从空白开始" });
  fireEvent.pointerDown(blank);
  fireEvent.click(blank);
  const editor = screen.getByRole("dialog", { name: "添加成员" });
  fireEvent.pointerDown(editor);
  fireEvent.click(within(editor).getByRole("button", { name: "关闭" }));
  await waitFor(() => expect(add).toHaveFocus());
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  fireEvent.click(within(panel).getByRole("button", { name: "关闭成员列表" }));
  await waitFor(() => expect(trigger).toHaveFocus());
});

it("从频道设置打开的只读名单可用 Esc 退出，不能添加、编辑或移出成员", () => {
  render(<MemberWork value={{ revision: 0, readOnly: true, onMention: vi.fn(), onQuestion: vi.fn(), onTask: vi.fn(),
    onRun: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn() }}>
    <Toolbar members={[member]} initialOpen />
  </MemberWork>);
  const trigger = screen.getByRole("button", { name: "频道成员，共 1 人" });
  expect(trigger).toHaveFocus();
  expect(screen.getByRole("button", { name: "添加 Bot" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: /设置 林青 的 Agent|成员操作 林青/ })).toBeNull();
  fireEvent.keyDown(trigger, { key: "Escape" });
  expect(trigger).toHaveAttribute("aria-expanded", "false");
});

it("关闭名单后立即打开消息头像，名单退场不抢走资料菜单的焦点", async () => {
  render(<>
    <Toolbar members={[member]} />
    <MemberAvatar member={member} onRecipient={vi.fn()} />
  </>);
  const sender = screen.getByRole("button", { name: /成员头像 林青/ });
  fireEvent.click(screen.getByRole("button", { name: /^频道成员/ }));
  const panel = screen.getByRole("dialog", { name: "频道成员" });
  await waitFor(() => expect(panel).toHaveFocus());
  fireEvent.click(within(panel).getByRole("button", { name: "关闭成员列表" }));
  fireEvent.click(sender);
  const card = screen.getByRole("menu", { name: /林青/ });
  await waitFor(() => expect(panel).not.toBeInTheDocument());
  expect(card).toBeVisible();
  expect(within(card).getByRole("menuitem", { name: "设为消息接收者" })).toHaveFocus();
});

it("名单移出入口先确认，取消时回到同一成员，归档后没有移出操作", async () => {
  const request = vi.fn();
  vi.stubGlobal("fetch", request);
  try {
    const { rerender } = render(<Toolbar members={[member]} initialOpen />);
    const remove = screen.getByRole("button", { name: "将林青移出频道" });
    fireEvent.click(remove);
    expect(await screen.findByRole("button", { name: "确认移出林青" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "取消" }));
    expect(remove).toHaveFocus();
    expect(request).not.toHaveBeenCalled();
    rerender(<MemberWork value={{ revision: 0, readOnly: true, onMention: vi.fn(), onQuestion: vi.fn(), onTask: vi.fn(),
      onRun: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn() }}>
      <Toolbar members={[member]} initialOpen />
    </MemberWork>);
    expect(screen.queryByRole("button", { name: "将林青移出频道" })).toBeNull();
  } finally { vi.unstubAllGlobals(); }
});
