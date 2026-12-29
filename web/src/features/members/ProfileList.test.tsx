import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { AgentProfile } from "../../api/types";
import { pendingWrites } from "../../api/client";
import { Profiles } from "./People";

const date = "2026-12-20T11:00:00Z";
const first: AgentProfile = {
  id: "first", workspace_id: "w", name: "小林", role: "分析\n保留第二段资料", provider_id: "local",
  model: "private/id", thinking_level: "retained", created_at: date, updated_at: date,
};
const second = { ...first, id: "second", name: "复核", role: "核对新材料" };
const row = (name: string) => within(screen.getByRole("article", { name }));
const archive = (name: string) => row(name).getByRole("button", { name: "归档" });

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("读取、失败、旧列表和真正空态互斥，保留原始配置、长角色及操作目标", () => {
  const refresh = vi.fn();
  const props = { providers: [], onMutation: refresh };
  const { rerender } = render(<Profiles {...props} />);
  expect(screen.queryByRole("searchbox")).toBeNull();
  expect(screen.getByRole("status")).toHaveTextContent("正在读取预设模板");
  rerender(<Profiles {...props} error="服务未响应" />);
  expect(screen.getByRole("alert")).toHaveTextContent("服务未响应");
  expect(screen.queryByText("暂无预设模板")).toBeNull();
  const retry = screen.getByRole("button", { name: "重新读取模板" });
  retry.focus();
  fireEvent.click(retry);
  expect(refresh).toHaveBeenCalledOnce();
  rerender(<Profiles {...props} error="服务未响应" updating />);
  expect(screen.getByRole("button", { name: "正在读取…" })).toBeDisabled();
  expect(screen.getByRole("group", { name: "预设模板列表" })).toHaveFocus();
  rerender(<Profiles {...props} profiles={[first, second]} error="服务未响应" />);
  expect(screen.getByRole("group", { name: "预设模板列表" })).toHaveFocus();
  expect(screen.getByRole("alert")).toHaveTextContent("当前列表可能未更新");
  const filter = screen.getByRole("searchbox", { name: "搜索模板" });
  fireEvent.change(filter, { target: { value: "复核" } });
  expect(screen.queryByRole("article", { name: "小林" })).toBeNull();
  expect(row("复核").getByText("核对新材料")).toBeVisible();
  fireEvent.change(filter, { target: { value: "" } });
  expect(row("小林").getByText("local private/id retained")).toBeVisible();
  expect(archive("小林")).toHaveAccessibleDescription("小林");
  expect(row("复核").getByRole("button", { name: "编辑模板" })).toHaveAccessibleDescription("复核");
  const expand = row("小林").getByRole("button", { name: "展开角色" });
  expect(expand.parentElement).not.toHaveTextContent("第二段");
  fireEvent.click(expand);
  expect(expand.parentElement!.textContent).toContain(first.role);
  expect(expand).toHaveAttribute("aria-expanded", "true");
  rerender(<Profiles {...props} profiles={[]} />);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText(/个模板$/)).toBeNull();
  expect(screen.getByText("暂无预设模板")).toBeVisible();
  expect(screen.getAllByRole("button", { name: "新建模板" })).toHaveLength(1);
});

it("刷新模板链接后打开指定编辑器，返回时保留搜索条件和来源焦点", () => {
  history.replaceState(null, "", "/#aw?page=bots&tab=profiles&q=复核&profile=second");
  try {
    const props = { providers: [], onMutation: vi.fn() };
    const { rerender } = render(<Profiles {...props} />);
    rerender(<Profiles {...props} profiles={[first, second]} />);
    expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("复核");
    fireEvent.click(screen.getByRole("button", { name: "返回模板列表" }));
    expect(screen.getByRole("searchbox", { name: "搜索模板" })).toHaveValue("复核");
    expect(screen.queryByRole("article", { name: first.name })).toBeNull();
    expect(row(second.name).getByRole("button", { name: "编辑模板" })).toHaveFocus();
    expect(Object.fromEntries(new URLSearchParams(location.hash.slice(4)))).toEqual({
      page: "bots", tab: "profiles", q: "复核",
    });
  } finally { history.replaceState(null, "", "/"); }
});

it("归档确认先聚焦取消，错误只留在原目标下，切换、取消与回焦都不写入", async () => {
  const save = vi.fn(async () => Response.json({ error: { message: "模板正在使用" } }, { status: 409 }));
  vi.stubGlobal("fetch", save);
  render(<Profiles profiles={[first, second]} providers={[]} onMutation={vi.fn()} />);
  const target = archive("小林");
  fireEvent.click(target);
  expect(screen.getByRole("button", { name: "取消" })).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "确认归档" }));
  expect(await row("小林").findByRole("alert")).toHaveTextContent("归档「小林」时出错：模板正在使用");
  expect(screen.getByRole("button", { name: "取消" })).toHaveFocus();
  fireEvent.click(archive("复核"));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(row("小林").queryByRole("group")).toBeNull();
  expect(row("复核").getByRole("group")).toHaveTextContent("添加成员时将无法再选择此模板");
  fireEvent.keyDown(screen.getByRole("button", { name: "取消" }), { key: "Escape" });
  expect(archive("复核")).toHaveFocus();
  expect(save).toHaveBeenCalledOnce();
  expect(pendingWrites()).toEqual([]);
});

it("错误模板、缺时间或无效时间不能清账，只有同一目标的有效回执移除候选", async () => {
  const refresh = vi.fn();
  const save = vi.fn<(path: string, options: RequestInit) => Promise<Response>>()
    .mockResolvedValueOnce(Response.json({ ...second, archived_at: date }))
    .mockResolvedValueOnce(Response.json(first))
    .mockResolvedValueOnce(Response.json({ ...first, archived_at: "invalid" }))
    .mockResolvedValueOnce(Response.json({ ...first, archived_at: date }));
  vi.stubGlobal("fetch", save);
  render(<Profiles profiles={[first, second]} providers={[]} onMutation={refresh} />);
  fireEvent.click(archive("小林"));
  const confirm = screen.getByRole("button", { name: "确认归档" });
  for (let i = 1; i <= 3; i++) {
    fireEvent.click(confirm);
    expect(confirm).toBeDisabled();
    expect(screen.getByRole("button", { name: "新建模板" })).toBeDisabled();
    expect(await row("小林").findByRole("alert")).toHaveTextContent("归档结果未知");
    expect(pendingWrites()).toHaveLength(1);
    expect(save).toHaveBeenCalledTimes(i);
    expect(refresh).not.toHaveBeenCalled();
  }
  fireEvent.click(confirm);
  await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
  expect(screen.queryByRole("article", { name: "小林" })).toBeNull();
  expect(screen.getAllByRole("article")).toHaveLength(1);
  expect(screen.getByRole("button", { name: "新建模板" })).toHaveFocus();
  expect(pendingWrites()).toEqual([]);
  const keys = save.mock.calls.map(([url, init]) => {
    expect(url).toBe("/api/v1/agent-profiles/first");
    expect(init.method).toBe("DELETE");
    return new Headers(init.headers).get("Idempotency-Key");
  });
  expect(keys[0]).toBeTruthy();
  expect(new Set(keys).size).toBe(1);
});
