import { act, render } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import * as AvatarModule from "./Avatar";
import type { Member } from "./api/types";
import { AdminMark, Avatar, AvatarGroup, defaultAppearance, MemberIdentities, MemberName, readAppearance, saveAppearance } from "./Avatar";

const id = "avatar-test";
const key = "aw:v1:avatar:" + id;

afterEach(() => localStorage.removeItem(key));

it.each([
  ["Aa", "squircle", "violet"],
  ["BB", "teardrop", "brown"],
  ["agent_01", "blob", "yellow"],
  ["33cf1aae-3a51-452d-b761-34a6ccb62201", "cloud", "brown"],
  ["m1", "teardrop", "gray"],
  ["m2", "cloud", "brown"],
  ["小林", "hex", "magenta"],
  ["🌿", "teardrop", "violet"],
  ["a", "wedge", "blue"],
  ["b", "teardrop", "orange"],
  ["codex", "pebble", "brown"],
  ["avatar-test", "cloud", "blue"],
])("成员 %s 的默认头像由身份稳定生成", (memberId, shape, tint) => {
  expect(defaultAppearance(memberId)).toMatchObject({ shape: { id: shape }, tint: { id: tint } });
});

it.each([
  ["orbit", "mint", "blob", "cyan"],
  ["ears", "lime", "squircle", "green"],
  ["peak", "pink", "wedge", "magenta"],
  ["cloud", "lilac", "cloud", "violet"],
  ["spark", "orange", "star", "orange"],
  ["box", "yellow", "tablet", "yellow"],
  ["bud", "blue", "leaf", "blue"],
  ["flower", "violet", "flower", "violet"],
])("读取旧头像 %s 和 %s 时保留相近的造型与颜色", (shape, tint, nextShape, nextTint) => {
  const stored = JSON.stringify({ shape, tint });
  localStorage.setItem(key, stored);
  expect(readAppearance(id)).toMatchObject({ shape: { id: nextShape }, tint: { id: nextTint } });
  expect(localStorage.getItem(key)).toBe(stored);
});

it.each([
  [{ shape: "leaf" }, "leaf", "blue"],
  [{ tint: "black" }, "cloud", "black"],
  [{ shape: "missing", tint: "pink" }, "cloud", "magenta"],
  [{ shape: "peak", tint: ["mint"] }, "wedge", "blue"],
  [{ shape: "pumpkin", tint: "green" }, "pumpkin", "orange"],
] as const)("读取 %o 时分别处理造型与颜色", (value, shape, tint) => {
  localStorage.setItem(key, JSON.stringify(value));
  expect(readAppearance(id)).toMatchObject({ shape: { id: shape }, tint: { id: tint } });
});

it("无法解析存档时沿用成员的默认头像", () => {
  localStorage.setItem(key, "{");
  expect(readAppearance(id)).toEqual(defaultAppearance(id));
});

it("同一 Bot 在两个频道沿用工作区头像，离席记录保留原头像，普通成员仍使用本地设置", () => {
  const bot: Member = {
    id, bot_id: "workspace-bot", avatar: { shape: "leaf", tint: "cyan" },
    project_id: "p", channel_id: "c", status: "active", join_kind: "manual", created_at: "2026-12-01T00:00:00Z",
  };
  const view = (member: Member) => <MemberIdentities members={[member]}>
    <Avatar id={member.id} size={28} />
    <Avatar id={member.id} size={32} />
    <MemberName id={member.id} tinted>{member.name}</MemberName>
  </MemberIdentities>;
  localStorage.setItem(key, JSON.stringify({ shape: "star", tint: "black" }));
  const { container, rerender } = render(view(bot));
  const check = (shape: string, tint: string) => {
    expect(container.querySelectorAll(`svg.avatar-art[data-shape="${shape}"]`)).toHaveLength(2);
    expect(container.querySelector("strong")).toHaveAttribute("data-member-tint", tint);
  };
  check("leaf", "cyan");
  rerender(view({ ...bot, id: "other", channel_id: "other-channel" }));
  check("leaf", "cyan");
  rerender(view({ ...bot, status: "left", avatar: { shape: "pumpkin", tint: "red" } }));
  act(() => { window.dispatchEvent(new StorageEvent("storage", { key })); });
  check("pumpkin", "orange");
  rerender(view({ ...bot, bot_id: undefined, avatar: undefined }));
  check("star", "black");
});

it("同页保存、其他页面改色或清空时同步所有尺寸的头像", () => {
  const { container } = render(<MemberIdentities members={[]}>
    <Avatar id={id} size={24} />
    <Avatar id={id} size={72} />
  </MemberIdentities>);
  const check = (shape: string, fill: string) => {
    expect(container.querySelectorAll(`svg.avatar-art[data-shape="${shape}"][fill="${fill}"]`)).toHaveLength(2);
  };
  check("cloud", "#1084FE");
  act(() => saveAppearance(id, defaultAppearance("Aa")));
  check("squircle", "#9159FE");
  localStorage.setItem(key, JSON.stringify({ shape: "leaf", tint: "black" }));
  act(() => { window.dispatchEvent(new StorageEvent("storage", { key })); });
  check("leaf", "#000");
  localStorage.removeItem(key);
  act(() => { window.dispatchEvent(new StorageEvent("storage")); });
  check("cloud", "#1084FE");
});

it("默认以 40px 渲染成员、用户与系统头像且不渲染或导出消息引导线", () => {
  expect("MessageRail" in AvatarModule).toBe(false);
  const { container } = render(<MemberIdentities members={[]}>
    <Avatar id={id} />
    <Avatar id="me" kind="user" />
    <Avatar id="platform" kind="system" />
  </MemberIdentities>);
  const svgs = container.querySelectorAll("svg.avatar-art");
  expect(svgs).toHaveLength(3);
  for (const svg of svgs) {
    expect(svg).toHaveAttribute("width", "40");
    expect(svg).toHaveAttribute("height", "40");
  }
  expect(container.querySelector(".message-rail")).toBeNull();
});

it("头像组从第五人起显示实际溢出人数，人数变化时保留可见成员的造型和尺寸", () => {
  const people = Array.from({ length: 15 }, (_, index) => ({ id: `m${index + 1}` }));
  const group = (count: number, max?: number) =>
    <AvatarGroup people={people.slice(0, count)} max={max} size={28} />;
  const { container, rerender } = render(group(0));
  expect(container).toBeEmptyDOMElement();
  rerender(group(4));
  expect(container.querySelectorAll(".avatar-art")).toHaveLength(4);
  expect(container.textContent).toBe("");
  rerender(group(5));
  expect(container.textContent).toBe("+1");
  expect(container.querySelectorAll(".avatar-art")).toHaveLength(4);
  expect(container.querySelector(".avatar-art")).toHaveAttribute("data-shape", "teardrop");
  expect(container.querySelector(".avatar-art")).toHaveAttribute("width", "28");
  rerender(group(15));
  expect(container.textContent).toBe("+11");
  rerender(group(4, 2));
  expect(container.textContent).toBe("+2");
  expect(container.querySelectorAll(".avatar-art")).toHaveLength(2);
});

it("MemberName 启用 tinted 时同步头像色系标记，AdminMark 以图形化皇冠标识管理员且不显示文字称号", () => {
  const { container } = render(<MemberIdentities members={[]}>
    <MemberName id={id} tinted>开发助手</MemberName>
    <MemberName id={id}>中性名称</MemberName>
    <AdminMark />
  </MemberIdentities>);
  const [tintedName, plainName] = container.querySelectorAll("strong");
  expect(tintedName).toHaveAttribute("data-member-tint", "blue");
  expect(plainName).not.toHaveAttribute("data-member-tint");

  act(() => saveAppearance(id, defaultAppearance("b")));
  expect(tintedName).toHaveAttribute("data-member-tint", "orange");

  const badge = container.querySelector(".admin-mark")!;
  expect(badge).toHaveAttribute("role", "img");
  expect(badge).toHaveAttribute("aria-label", "管理员");
  expect(badge).toHaveAttribute("data-tip", "管理员");
  expect(badge.textContent).toBe("");
  expect(badge.querySelector("svg")).not.toBeNull();
});
