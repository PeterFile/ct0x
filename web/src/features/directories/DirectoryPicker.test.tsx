import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { setLocale } from "../../i18n";
import { ApiError } from "../../api/client";
import type { ApiRequest } from "../../api/client";
import { useState } from "react";
import { stubDialogMethods } from "../../test/dialog";
import { DirectoryField } from "./DirectoryField";

stubDialogMethods();

const endpoint = "/api/v1/fs/directories";
const home = "/Users/local";
const readPath = `${home}/资料 + #? `;
const writePath = `${home}/交付`;
const reviewPath = `${home}/核对`;

it("面包屑仅访问已返回的目录，不把本机地址写入链接或越过个人目录边界", async () => {
  const paths = [home, readPath, `${readPath}/日常`, `${readPath}/日常/报告`, `${readPath}/日常/报告/周五`];
  const visited: string[] = [];
  const read: ApiRequest = async <T,>(target: string) => {
    const path = new URL(target, "http://127.0.0.1").searchParams.get("path") ?? home;
    visited.push(path);
    const index = paths.indexOf(path);
    const child = paths[index + 1];
    return { path, parent_path: paths[index - 1], selectable: index > 0, truncated: false,
      items: child ? [{ path: child, name: child.slice(path.length + 1) }] : [] } as T;
  };
  const select = vi.fn();
  render(<DirectoryField label="本机目录路径" path="" onSelect={select} read={read} />);
  fireEvent.click(screen.getByRole("button", { name: "浏览本机目录" }));
  const dialog = screen.getByRole("dialog");
  const nav = () => within(dialog).getByRole("navigation", { name: "目录层级" });
  for (const name of ["资料 + #?", "日常", "报告", "周五"]) {
    const list = await within(dialog).findByRole("list", { name: "子目录" });
    fireEvent.click(within(list).getByRole("button", { name }));
  }
  await within(dialog).findByText("周五");
  expect(nav().querySelector("[href]")).toBeNull();
  expect(within(nav()).queryByRole("button", { name: "周五" })).toBeNull();
  const address = within(dialog).getByRole("textbox", { name: "绝对路径" });
  fireEvent.change(address, { target: { value: "/draft" } });
  const more = within(nav()).getByRole("button", { name: "显示其余 2 项" });
  fireEvent.click(more);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(address).toHaveValue("/draft");
  expect(more).toHaveFocus();
  expect(within(dialog).getByRole("button", { name: "选择当前目录" })).toBeDisabled();
  fireEvent.click(more);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Enter" });
  await waitFor(() => expect(address).toHaveValue(readPath));
  fireEvent.click(within(nav()).getByRole("button", { name: "local" }));
  await waitFor(() => expect(address).toHaveValue(home));
  expect(within(nav()).queryByRole("button")).toBeNull();
  expect(visited).toEqual([...paths, readPath, home]);
  expect(select).not.toHaveBeenCalled();
});

it.each(["聚焦空地址栏", "输入后清空并移开焦点"])("%s时，迟到的个人目录不改写地址", async action => {
  const read = vi.fn().mockResolvedValue({ node_id: "local", path: home, items: [], selectable: false, truncated: false });
  render(<DirectoryField label="本机目录路径" path="" onSelect={vi.fn()} read={read} />);
  fireEvent.click(screen.getByRole("button", { name: "浏览本机目录" }));
  const address = screen.getByLabelText("绝对路径");
  fireEvent.focus(address);
  if (action === "输入后清空并移开焦点") {
    fireEvent.change(address, { target: { value: readPath } });
    fireEvent.change(address, { target: { value: "" } });
    fireEvent.blur(address);
  }
  expect(screen.getByRole("status")).toHaveTextContent("正在读取目录");
  await screen.findByText(home);
  expect(address).toHaveValue("");
  expect(screen.getByRole("button", { name: "前往" })).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "个人目录" }));
  await waitFor(() => expect(address).toHaveValue(home));
});

it.each(["鼠标", "触屏", "移动光标", "全选"])("自动聚焦后通过%s编辑地址时，个人目录不能抢先填入", async action => {
  const read = vi.fn().mockResolvedValueOnce({ node_id: "local", path: home, items: [], selectable: false, truncated: false })
    .mockResolvedValue({ node_id: "local", path: readPath, items: [], selectable: true, truncated: false });
  render(<DirectoryField label="本机目录路径" path="" onSelect={vi.fn()} read={read} />);
  fireEvent.click(screen.getByRole("button", { name: "浏览本机目录" }));
  const address = screen.getByLabelText("绝对路径");
  expect(address).toHaveFocus();
  expect(address).toHaveValue("");
  if (action === "移动光标") fireEvent.keyDown(address, { key: "ArrowLeft" });
  else if (action === "全选") fireEvent.keyDown(address, { key: "a", metaKey: true });
  else fireEvent.pointerDown(address, { pointerType: action === "触屏" ? "touch" : "mouse" });
  await screen.findByText(home);
  expect(address).toHaveValue("");
  expect(address).toHaveFocus();
  fireEvent.change(address, { target: { value: readPath } });
  fireEvent.click(screen.getByRole("button", { name: "前往" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "选择当前目录" })).toBeEnabled());
  expect(new URL(read.mock.calls[1][0], "http://localhost").searchParams.get("path")).toBe(readPath);
});

it("地址栏仅自动聚焦或按下修饰键时仍填入首个目录", async () => {
  const read = vi.fn().mockResolvedValue({ node_id: "local", path: home, items: [], selectable: false, truncated: false });
  render(<DirectoryField label="本机目录路径" path="" onSelect={vi.fn()} read={read} />);
  fireEvent.click(screen.getByRole("button", { name: "浏览本机目录" }));
  const address = screen.getByLabelText("绝对路径");
  expect(address).toHaveFocus();
  fireEvent.keyDown(address, { key: "Shift" });
  await waitFor(() => expect(address).toHaveValue(home));
});

it("键盘选目录时等待组字完成，选择后还焦到只读路径", async () => {
  const homePage = { node_id: "local", path: home, items: [], selectable: false, truncated: false };
  const read = vi.fn().mockResolvedValueOnce(homePage).mockResolvedValue({ ...homePage, path: readPath, selectable: true });
  const select = vi.fn();
  render(<DirectoryField label="仓库根目录" path="" onSelect={select} read={read} />);
  const trigger = screen.getByRole("textbox", { name: "仓库根目录（必选）" });
  expect(trigger).toHaveAttribute("readonly");
  expect(trigger).toHaveAttribute("aria-haspopup", "dialog");
  expect(trigger).toHaveAccessibleDescription(/请选择本机目录/);
  fireEvent.keyDown(trigger, { key: "Enter", isComposing: true });
  expect(read).not.toHaveBeenCalled();
  fireEvent.keyDown(trigger, { key: " " });
  const address = screen.getByRole("textbox", { name: "绝对路径" });
  await waitFor(() => expect(address).toHaveValue(home));
  fireEvent.change(address, { target: { value: readPath } });
  expect(address).toHaveAccessibleDescription(/当前显示.*前往/);
  fireEvent.keyDown(address, { key: "Enter", isComposing: true });
  fireEvent.keyDown(address, { key: "Enter", keyCode: 229 });
  expect(read).toHaveBeenCalledOnce();
  fireEvent.keyDown(address, { key: "Enter" });
  const choose = screen.getByRole("button", { name: "选择当前目录" });
  await waitFor(() => expect(choose).toBeEnabled());
  fireEvent.click(choose);
  expect(select).toHaveBeenCalledWith(readPath);
  expect(trigger).toHaveFocus();
});

it("从项目入口浏览和切换目录，取消时不提交", async () => {
  const write = vi.fn();
  const request: ApiRequest = async <T,>(target: string) => {
    const url = new URL(target, "http://127.0.0.1:7310");
    if (url.pathname === endpoint) {
      const path = url.searchParams.get("path");
      if (path === "/protected") throw new ApiError(403, { code: "forbidden", message: "没有权限执行此操作" });
      return {
        node_id: "local", path: path ?? home, parent_path: path ? home : undefined, selectable: Boolean(path),
        items: path ? [] : [readPath, writePath, reviewPath].map(path => ({ name: path.slice(home.length + 1), path })),
        truncated: !path,
      } as T;
    }
    throw new Error("只应浏览目录");
  };
  function ProjectFolder() {
    const [path, setPath] = useState("");
    return <DirectoryField label="本机目录路径" path={path} onSelect={next => {
      setPath(next);
      write(next);
    }} read={request} />;
  }
  render(<ProjectFolder />);

  function openPicker() {
    fireEvent.click(screen.getByRole("button", { name: "浏览本机目录" }));
    const dialog = screen.getByRole("dialog", { name: "选择本机目录" });
    expect(within(dialog).getByRole("heading", { name: "选择本机目录" })).toBeVisible();
    expect(within(dialog).queryByRole("button", { name: "关闭目录选择" })).toBeNull();
    return dialog;
  }

  async function choose(dialog: HTMLElement, name: string) {
    fireEvent.click(await within(dialog).findByRole("button", { name }));
    const select = within(dialog).getByRole("button", { name: "选择当前目录" });
    await waitFor(() => expect(select).toBeEnabled());
    fireEvent.click(select);
    await waitFor(() => expect(dialog).not.toBeVisible());
    expect(screen.getByRole("button", { name: "浏览本机目录" })).toHaveFocus();
  }

  let dialog = openPicker();
  await within(dialog).findByRole("button", { name: "资料 + #?" });
  expect(within(dialog).getByLabelText("绝对路径")).toHaveValue(home);
  expect(within(dialog).getByRole("button", { name: "选择当前目录" })).toBeDisabled();
  expect(within(dialog).getByRole("button", { name: "选择当前目录" })).toHaveAccessibleDescription("当前目录仅供浏览，不能选择。");
  expect(within(dialog).getByText(/只显示部分目录/)).toBeVisible();
  fireEvent.change(within(dialog).getByRole("textbox", { name: "绝对路径" }), { target: { value: "/protected" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "前往" }));
  expect(await within(dialog).findByRole("alert")).toHaveTextContent("此目录不可浏览");
  const blocked = within(dialog).getByRole("button", { name: "选择当前目录" });
  expect(blocked).toBeDisabled();
  expect(blocked).toHaveAccessibleDescription(/此目录不可浏览/);
  fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
  await waitFor(() => expect(dialog).not.toBeVisible());
  expect(screen.getByRole("button", { name: "浏览本机目录" })).toHaveFocus();
  expect(screen.getByRole("textbox", { name: "本机目录路径（必选）" })).toHaveValue("");
  expect(write).not.toHaveBeenCalled();

  await choose(openPicker(), "资料 + #?");
  expect(screen.getByRole("textbox", { name: "本机目录路径（必选）" })).toHaveValue(readPath);
  expect(write).toHaveBeenCalledWith(readPath);
  dialog = openPicker();
  await waitFor(() => expect(within(dialog).getByLabelText("绝对路径")).toHaveValue(readPath));
  fireEvent.click(within(dialog).getByRole("button", { name: "个人目录" }));
  await choose(dialog, "交付");
  expect(write).toHaveBeenNthCalledWith(2, writePath);
  dialog = openPicker();
  await within(dialog).findByText(writePath);
  fireEvent.change(within(dialog).getByLabelText("绝对路径"), { target: { value: reviewPath } });
  expect(within(dialog).getByRole("button", { name: "选择当前目录" })).toBeDisabled();
  expect(within(dialog).getByRole("button", { name: "选择当前目录" })).toHaveAccessibleDescription(/当前显示.*交付.*前往/);
  fireEvent.click(within(dialog).getByRole("button", { name: "个人目录" }));
  await choose(dialog, "核对");
  expect(write).toHaveBeenNthCalledWith(3, reviewPath);
  expect(screen.getByRole("textbox", { name: "本机目录路径（必选）" })).toHaveValue(reviewPath);
});

it("目录退出时立即回到同一入口，再次浏览不沿用未提交地址或旧的动画回调", async () => {
  const read = vi.fn().mockResolvedValue({ node_id: "local", path: home, items: [], selectable: true, truncated: false });
  const select = vi.fn();
  render(<DirectoryField label="本机目录路径" path="" onSelect={select} read={read} />);
  const trigger = screen.getByRole("button", { name: "浏览本机目录" });
  fireEvent.click(trigger);
  const previous = screen.getByRole("dialog");
  await within(previous).findByText(home);
  let finish!: () => void;
  const finished = new Promise<void>(resolve => { finish = resolve; });
  Object.defineProperty(previous, "getAnimations", { value: () => [{ finished }] });
  fireEvent.change(within(previous).getByLabelText("绝对路径"), { target: { value: "/draft" } });
  fireEvent(previous, new Event("cancel", { cancelable: true }));
  expect(trigger).toHaveFocus();
  expect(previous).toBeInTheDocument();
  fireEvent.click(trigger);
  finish();
  const current = screen.getByRole("dialog", { name: "选择本机目录" });
  await within(current).findByText(home);
  expect(within(current).getByLabelText("绝对路径")).toHaveFocus();
  expect(within(current).getByLabelText("绝对路径")).toHaveValue(home);
  fireEvent.click(within(current).getByRole("button", { name: "选择当前目录" }));
  expect(select).toHaveBeenCalledExactlyOnceWith(home);
});

it("英文目录选择器原样显示包含中文和占位符的本地路径", async () => {
  const path = "/Users/local/项目 {0}/$1";
  await setLocale("en-US");
  try {
    render(<DirectoryField label="Project folder" path={path} onSelect={vi.fn()} />);
    expect(screen.getByRole("textbox", { name: "Project folder (required)" })).toHaveValue(path);
    expect(screen.getByText("Selected folder: " + path)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Browse local folders" })).toBeEnabled();
  } finally {
    await setLocale("zh-CN");
  }
});
