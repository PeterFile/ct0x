import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { ApiRequest } from "../../api/client";
import type { Member, WorkspaceGrant } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from "../operations";

stubDialogMethods();

const scope = { project_id: "project", channel_id: "channel" };
const grantsPath = "/api/v1/projects/project/channels/channel/workspace-grants";
const endpoint = "/api/v1/fs/directories";
const home = "/Users/local";
const readPath = `${home}/资料 + #? `;
const writePath = `${home}/交付`;
const reviewPath = `${home}/核对`;
const created_at = "2026-12-03T00:00:00Z";
const members: Member[] = [{
  ...scope, id: "member", name: "离线成员", role: "测试", lifecycle: "permanent", join_kind: "manual", status: "active", created_at,
}];

it("在授权表单中浏览、取消、选择和显式提交多个目录", async () => {
  const grants: WorkspaceGrant[] = [];
  const write = vi.fn();
  const request: ApiRequest = async <T,>(target: string, options?: Parameters<ApiRequest>[1]) => {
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
    if (!options?.method || options.method === "GET") return { items: [...grants], next_cursor: "" } as T;
    expect(url.pathname).toMatch(new RegExp(`^${grantsPath}(?:/g\\d+)?$`));
    write(url.pathname, options.method, options.body);
    const original = grants.find(grant => url.pathname === `${grantsPath}/${grant.id}`);
    if (original) original.status = "revoked";
    if (options.method === "DELETE") return original as T;
    const body = options.body as Pick<WorkspaceGrant, "member_id" | "root" | "scope">;
    const grant: WorkspaceGrant = {
      ...scope, ...body, id: `g${grants.length + 1}`, node_id: "local", resolved_root: body.root,
      resource_key: `resource:${body.root}`, created_at, status: "active",
    };
    grants.unshift(grant);
    return grant as T;
  };

  render(<OperationsPanel scope={scope} section="grants" members={members} request={request} revision={0} />);
  fireEvent.click(screen.getByRole("button", { name: "新增目录授权" }));

  function openPicker() {
    fireEvent.click(screen.getByRole("button", { name: "浏览本机目录" }));
    const dialog = screen.getByRole("dialog", { name: "选择本机目录" });
    expect(within(dialog).getByText("本地节点")).toBeVisible();
    return dialog;
  }

  async function choose(dialog: HTMLElement, name: string) {
    fireEvent.click(await within(dialog).findByRole("button", { name }));
    const select = within(dialog).getByRole("button", { name: "选择当前目录" });
    await waitFor(() => expect(select).toBeEnabled());
    fireEvent.click(select);
    await waitFor(() => expect(dialog).not.toBeVisible());
  }

  let dialog = openPicker();
  await within(dialog).findByRole("button", { name: "资料 + #?" });
  expect(within(dialog).getByRole("button", { name: "选择当前目录" })).toBeDisabled();
  expect(within(dialog).getByText(/只显示部分目录/)).toBeVisible();
  fireEvent.change(within(dialog).getByRole("textbox", { name: "绝对路径" }), { target: { value: "/protected" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "前往" }));
  expect(await within(dialog).findByRole("alert")).toHaveTextContent("此目录不可浏览");
  fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
  await waitFor(() => expect(dialog).not.toBeVisible());
  expect(screen.getByRole("textbox", { name: "目录路径" })).toHaveValue("");
  expect(write).not.toHaveBeenCalled();

  await choose(openPicker(), "资料 + #?");
  expect(screen.getByRole("textbox", { name: "目录路径" })).toHaveValue(readPath);
  expect(write).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "添加目录授权" }));
  await screen.findByRole("region", { name: "目录授权详情" });
  expect(write).toHaveBeenNthCalledWith(1, grantsPath, "POST", { member_id: "member", root: readPath, scope: "read_only" });

  fireEvent.click(screen.getByRole("button", { name: "返回已登记的目录" }));
  fireEvent.click(screen.getByRole("button", { name: "新增目录授权" }));
  await choose(openPicker(), "交付");
  fireEvent.change(screen.getByLabelText("访问范围"), { target: { value: "read_write" } });
  fireEvent.click(screen.getByRole("button", { name: "添加目录授权" }));
  await screen.findByRole("button", { name: /交付.*读写/ });
  expect(write).toHaveBeenNthCalledWith(2, grantsPath, "POST", { member_id: "member", root: writePath, scope: "read_write" });

  dialog = openPicker();
  await within(dialog).findByText(writePath);
  fireEvent.change(within(dialog).getByLabelText("绝对路径"), { target: { value: reviewPath } });
  expect(within(dialog).getByRole("button", { name: "选择当前目录" })).toBeDisabled();
  fireEvent.click(within(dialog).getByRole("button", { name: "个人目录" }));
  await choose(dialog, "核对");
  expect(write).toHaveBeenCalledTimes(2);
  fireEvent.click(screen.getByRole("button", { name: "保存目录授权" }));
  await screen.findByRole("button", { name: /核对.*读写/ });
  expect(write).toHaveBeenNthCalledWith(3, `${grantsPath}/g2`, "PATCH", { member_id: "member", root: reviewPath, scope: "read_write" });

  fireEvent.click(screen.getByText("撤销授权", { exact: true }));
  fireEvent.click(screen.getByRole("button", { name: "确认撤销授权" }));
  await waitFor(() => expect(write).toHaveBeenNthCalledWith(4, `${grantsPath}/g3`, "DELETE", null));
  expect(grants.filter(grant => grant.status === "active").map(grant => grant.root)).toEqual([readPath]);
});
