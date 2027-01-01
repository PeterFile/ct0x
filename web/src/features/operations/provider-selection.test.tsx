import { stubDialogMethods } from "../../test/dialog";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type {
  ConnectionModel, DiscoveredAgent, ProviderBinary, ProviderInstallations, ProviderStatus,
} from "../../api/types";
import { providerStatus } from "../../test/provider";
import { ApiError, pendingWrites, request as apiRequest } from "../../api/client";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

stubDialogMethods();

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
  window.history.replaceState(null, "", "/");
});

const codex: ProviderStatus = {
  ...providerStatus, id: "codex", display_name: "Codex", install: "installed", account: "logged_in",
  path: "/local/codex", version: "0.173.0", transport: "app-server", mcp_tool_route: true,
  capabilities: { ...providerStatus.capabilities, binary_selection: true, mcp_tool_route: true },
  evidence: "Codex 本地 App Server 已握手，模型服务未探测", checked_at: "2026-12-02T00:00:00Z",
};

const pi: ProviderStatus = {
  ...codex, id: "pi", display_name: "Pi", path: "/local/pi", version: "1.5.2", transport: "rpc",
  capabilities: { ...codex.capabilities, connection_config: true },
};

const detail = () => within(screen.getByRole("region", { name: "服务商详情" }));

async function open(name: string) {
  const back = screen.queryByRole("button", { name: "返回服务商" });
  if (back) fireEvent.click(back);
  fireEvent.click(await screen.findByRole("button", { name: new RegExp(`^${name}`) }));
}

it("多接口未全部返回前统一展示骨架屏，安装候选为空时仍显示服务商详情", async () => {
  let resolveDiscovered!: (value: DiscoveredAgent[]) => void;
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [codex];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") return new Promise<DiscoveredAgent[]>(resolve => { resolveDiscovered = resolve; });
    throw new Error(path);
  });
  const { container } = render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  expect(container.querySelector('.read-skeleton[data-kind="rows"]')).toBeInTheDocument();
  await act(async () => resolveDiscovered([]));
  await open("Codex");
  const card = within(detail().getByRole("heading", { name: codex.display_name }).closest("article")!);
  expect(card.queryByRole("alert")).toBeNull();
  expect(card.queryByRole("combobox")).toBeNull();
  expect(card.queryByText(/诊断详情|\/local\/codex|已握手/)).toBeNull();
});

it("新驱动按登记别名搜索并使用默认图标，能力声明不能替代检测回执", async () => {
  const driver: ProviderStatus = {
    ...providerStatus, id: "custom", display_name: "本机校对", search_aliases: ["editor", "Atlas"], install: "installed",
    capabilities: { ...providerStatus.capabilities, resume: true, compact: true, mcp_tool_route: true, binary_selection: true },
  };
  const request = async (path: string) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [driver, codex];
    if (path.endsWith("/candidates")) return [{ id: driver.id, name: "安装候选", candidates: [] }];
    if (path.endsWith("/discovered")) return [{ id: driver.id, name: "本地程序", description: "文本工具", installed: true }];
    throw new Error(path);
  };
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  await screen.findByRole("button", { name: /^Codex/ });
  const search = screen.getByRole("searchbox", { name: "搜索服务商" });
  for (const value of ["文本工具", "安装候选", "atlas"]) {
    fireEvent.change(search, { target: { value } });
    expect(await screen.findByRole("button", { name: /^本机校对/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /^Codex/ })).toBeNull();
  }
  const row = screen.getByRole("button", { name: /^本机校对/ });
  expect(row.querySelector(".ops-provider-icon svg")).toBeVisible();
  expect(row.querySelector("img")).toBeNull();
  fireEvent.click(row);
  const heading = detail().getByRole("heading", { name: "本机校对" });
  expect(heading.querySelector("svg")).toBeVisible();
  expect(heading.querySelector("img")).toBeNull();
  expect(detail().queryByRole("combobox", { name: "版本与路径" })).toBeNull();
  expect(detail().queryByText(/诊断详情|MCP|继续会话|本地检测/)).toBeNull();
});

it.each([
  ["unchecked", ""], ["missing", "尚未安装程序"], ["installed", ""], ["incompatible", "当前版本不兼容"],
])("根据服务商安装状态 %s 给出操作指引，隐藏技术信息", async (install, label) => {
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [{ ...codex, install }];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  await open("Codex");
  const card = within(detail().getByRole("heading", { name: codex.display_name }).closest("article")!);
  if (label) expect(card.getByRole("alert")).toHaveTextContent(label);
  else expect(card.queryByRole("alert")).toBeNull();
  expect(card.queryByText(/诊断详情|安装状态|检测版本/)).toBeNull();
});

it("仅已注册服务商可进入详情，本机已发现与未安装服务商以行内呈现且未安装默认折叠", async () => {
  const discovered: DiscoveredAgent[] = [
    { id: "codex", name: "Codex", website: "https://openai.com/codex", description: "OpenAI CLI", installed: true, path: "/local/codex" },
    { id: "cursor", name: "Cursor CLI", website: "https://cursor.com", description: "Cursor coding agent", installed: true, path: "/usr/local/bin/cursor-agent" },
    { id: "cline", name: "Cline", website: "javascript:alert(1)", description: "Autonomous agent", installed: true, path: "/opt/bin/cline" },
    { id: "qwen", name: "Qwen Code", website: "https://github.com/QwenLM/qwen-code", description: "Terminal coding agent", installed: false },
  ];
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [codex];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") return discovered;
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  const connected = within(await screen.findByRole("region", { name: "已安装" }));
  expect(connected.getByRole("heading")).toHaveTextContent(/^已安装$/);
  expect(connected.queryByText(/已登录/)).toBeNull();
  expect(connected.getByRole("button", { name: /^Codex/ })).toBeVisible();

  const found = within(screen.getByRole("region", { name: "本机已发现" }));
  expect(found.getByText("Cursor CLI")).toBeVisible();
  expect(found.queryByText("/usr/local/bin/cursor-agent")).toBeNull();
  expect(found.queryByText(/暂未接入工作区运行/)).toBeNull();
  const cursorSite = found.getByRole("link", { name: "Cursor CLI 官网" });
  expect(cursorSite).toHaveAttribute("href", "https://cursor.com/");
  expect(cursorSite).toHaveAttribute("data-tip", "官网");
  expect(cursorSite).toHaveAttribute("target", "_blank");
  expect(cursorSite).toHaveAttribute("rel", "noreferrer noopener");
  expect(found.queryByRole("link", { name: "Cline 官网" })).toBeNull();
  expect(found.queryByRole("button", { name: /Cursor CLI/ })).toBeNull();

  const more = within(screen.getByRole("region", { name: "未安装" }));
  expect(more.queryByText("Qwen Code")).toBeNull();
  fireEvent.click(more.getByRole("button", { name: "显示更多" }));
  expect(more.getByText("Qwen Code")).toBeVisible();
  expect(more.queryByText("尚未安装")).toBeNull();
  expect(more.getByRole("link", { name: "Qwen Code 官网" })).toHaveAttribute("data-tip", "官网");
  fireEvent.click(more.getByRole("button", { name: "收起" }));
  expect(more.queryByText("Qwen Code")).toBeNull();

  const search = screen.getByRole("searchbox", { name: "搜索服务商" });
  fireEvent.change(search, { target: { value: "qwen" } });
  expect(screen.getByText("Qwen Code")).toBeVisible();
  fireEvent.change(search, { target: { value: "not-exist" } });
  expect(screen.getByText("没有匹配“not-exist”的服务商。")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "清除筛选" }));
  expect(search).toHaveValue("");
  expect(search).toHaveFocus();

  await open("Codex");
  expect(detail().queryByText("本机发现说明")).toBeNull();
  expect(detail().queryByText("OpenAI CLI")).toBeNull();
  expect(detail().getByRole("link", { name: "Codex 官网" })).toHaveAttribute("data-tip", "官网");
});

it("Pi 同时存在连接配置和版本选择时最多显示一个主按钮，且可保存配置与版本", async () => {
  const candidates: ProviderInstallations[] = [{
    id: "pi", name: "Pi", candidates: [
      { path: "/local/pi/1.5.2", version: "1.5.2", install: "installed" },
      { path: "/local/pi/1.5.3", version: "1.5.3", install: "installed" },
    ],
  }];
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [pi];
    if (path === "/api/v1/providers/candidates") return candidates;
    if (path === "/api/v1/providers/pi/selection") {
      candidates[0].choice = options?.body as ProviderBinary;
      return options?.body;
    }
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  await open("Pi");
  const primaryButtons = screen.getByRole("region", { name: "服务商详情" }).querySelectorAll('button[data-variant="primary"]');
  expect(primaryButtons).toHaveLength(1);
  expect(primaryButtons[0]).toHaveTextContent("检测并连接");
  expect(screen.queryByText(/1\.5\.2|1\.5\.3/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "指定运行程序" }));
  const select = screen.getByRole("textbox", { name: "运行程序路径" });
  fireEvent.change(select, { target: { value: "/not/detected" } });
  expect(screen.getByRole("button", { name: "保存运行程序" })).toBeDisabled();
  fireEvent.change(select, { target: { value: "/local/pi/1.5.3" } });
  fireEvent.click(screen.getByRole("button", { name: "保存运行程序" }));
  expect(await screen.findByText("已保存，下次执行生效。")).toBeVisible();
  expect(request).toHaveBeenCalledWith("/api/v1/providers/pi/selection", {
    method: "POST", body: { path: "/local/pi/1.5.3", version: "1.5.3" },
  });
});

it("仅对异常状态显示警告徽章，URL 持久化搜索词与选中服务商", async () => {
  const direct = "b".repeat(32);
  window.history.replaceState(null, "", "#aw?page=providers&direct=" + direct);
  const cases = [
    ["available", "logged_in", null],
    ["unchecked", "logged_in", null],
    ["limited", "logged_out", "未登录"],
    ["limited", "logged_in", "受限"],
    ["unavailable", "logged_in", "不可用"],
  ] as const;
  const rows = cases.map(([connectivity, account, _badge], i) => ({
    ...codex, connectivity, account, display_name: "工具" + i, id: "tool" + i,
  }));
  const incompatible = { ...codex, search_aliases: ["openai", "chatgpt"], install: "incompatible" as const };
  const request = async (path: string) => path === "/api/v1/providers" ? [...rows, incompatible] : [];
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  const group = await screen.findByRole("region", { name: "已安装" });
  const buttons = within(group).getAllByRole("button");
  for (const [i, row] of buttons.entries()) {
    const expected = cases[i][2];
    const badge = row.querySelector(".ui-badge");
    if (expected) expect(badge).toHaveTextContent(expected);
    else expect(badge).toBeNull();
  }
  const search = screen.getByRole("searchbox", { name: "搜索服务商" });
  fireEvent.change(search, { target: { value: "chatGPT" } });
  expect(window.location.hash).toContain("q=chatGPT");
  const incompatibleButton = screen.getByRole("button", { name: /Codex.*版本异常/ });
  fireEvent.click(incompatibleButton);
  expect(window.location.hash).toContain("provider=codex");
  expect(window.location.hash).toContain("direct=" + direct);
  expect(screen.getByRole("region", { name: "服务商详情" })).toHaveFocus();
  fireEvent.click(detail().getByRole("button", { name: "返回服务商" }));
  expect(window.location.hash).not.toContain("provider=codex");
  expect(screen.getByRole("button", { name: /Codex.*版本异常/ })).toHaveFocus();
  expect(screen.getByRole("searchbox", { name: "搜索服务商" })).toHaveValue("chatGPT");
});

it("版本保存与检测未完成合成一条回执，编辑下一版或提交被拒不再沿用成功状态", async () => {
  const active = { path: "/picked", version: "v2" };
  const saved = { ...codex, ...active, account: "unknown", checked_at: "0001-01-01T00:00:00Z", evidence: "提供方选择已保存，尚未完成检测" };
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [saved];
    if (path.endsWith("/candidates")) return [{ id: "codex", name: "Codex", choice: active, candidates: [{ ...active, install: "installed" }] }];
    if (path.endsWith("/discovered")) return [];
    if (path === "/api/v1/providers/codex/selection") throw new ApiError(403, { code: "forbidden", message: "不能清除已保存的选择" });
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  await open("Codex");
  expect(detail().queryByText(active.path)).toBeNull();
  expect(detail().getAllByText(/运行程序已保存/)).toHaveLength(1);
  expect(detail().getByRole("status")).toHaveTextContent("运行程序已保存，下次执行生效。检测尚未完成。");
  fireEvent.click(detail().getByRole("button", { name: "更改运行程序" }));
  fireEvent.click(detail().getByRole("button", { name: "改用自动查找" }));
  expect(detail().queryByText(/运行程序已保存/)).toBeNull();
  fireEvent.click(detail().getByRole("button", { name: "恢复自动查找" }));
  expect(await detail().findByRole("alert")).toHaveTextContent("不能清除已保存的选择");
  expect(detail().getByRole("button", { name: "恢复自动查找" })).toBeEnabled();
  expect(detail().queryByText(/运行程序已保存/)).toBeNull();
  expect(request).toHaveBeenCalledWith("/api/v1/providers/codex/selection", { method: "POST", body: { path: "" } });
});

it("显示已失效的版本并允许恢复启动参数", async () => {
  const group: ProviderInstallations = {
    id: "pi", name: "Pi", configured_path: "/custom/pi",
    choice: { path: "/old/pi", version: "1.5.2" },
    candidates: [
      { path: "/new/pi", version: "1.5.3", install: "installed" },
      { path: "/incompatible/pi", version: "1.4.0", install: "incompatible" },
      { path: "/unknown/pi", install: "installed" },
    ],
  };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [];
    if (path === "/api/v1/providers/candidates") return [group];
    if (path === "/api/v1/providers/pi/selection") {
      group.choice = undefined;
      return options?.body;
    }
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  await open("Pi");
  expect(screen.getByText("指定的程序不可用，请重新选择或恢复自动查找。")).toBeVisible();
  expect(screen.queryByText(/\/old\/pi|\/custom\/pi|1\.4\.0|1\.5\.2/)).toBeNull();
  fireEvent.click(detail().getByRole("button", { name: "更改运行程序" }));
  const field = detail().getByRole("textbox", { name: "运行程序路径" });
  for (const value of ["/incompatible/pi", "/unknown/pi"]) {
    fireEvent.change(field, { target: { value } });
    expect(detail().getByRole("button", { name: "保存运行程序" })).toBeDisabled();
  }
  fireEvent.click(screen.getByRole("button", { name: "改用自动查找" }));
  fireEvent.click(screen.getByRole("button", { name: "恢复自动查找" }));
  expect(await screen.findByText("已恢复默认查找方式，下次执行生效。")).toBeVisible();
  expect(request).toHaveBeenCalledWith("/api/v1/providers/pi/selection", {
    method: "POST", body: { path: "" },
  });
});

it("主来源失败时继续列出已读取的服务商，按来源独立恢复，不重新检测", async () => {
  const root = "/api/v1/providers";
  const ready = new Set<string>();
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === root + "/discovered") return [{ id: "cli", name: "本机工具", installed: true, path: "/bin/cli" }];
    if (!ready.has(path)) throw { problem: { message: path === root ? "状态未知" : "目录不可读" } };
    return path === root ? [codex] : [];
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  expect(await screen.findByText("本机工具")).toBeVisible();
  expect(screen.getByText("服务商状态加载失败：状态未知")).toBeVisible();
  expect(screen.getByText("安装候选加载失败：目录不可读")).toBeVisible();
  ready.add(root);
  fireEvent.click(screen.getByRole("button", { name: "重新读取服务商状态" }));
  expect(await screen.findByRole("button", { name: /^Codex/ })).toBeVisible();
  expect(screen.getByRole("alert")).toHaveTextContent("目录不可读");
  ready.add(root + "/candidates");
  fireEvent.click(screen.getByRole("button", { name: "重新读取安装候选" }));
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    "/api/v1/me/accounts", root, root + "/candidates", root + "/discovered", root, root + "/candidates",
  ]);
});

it("所选程序消失后焦点回到列表，后续读到同名程序不自动打开旧详情", async () => {
  let rows = [codex];
  const request = async (path: string) => path === "/api/v1/providers" ? rows : [];
  const view = (revision: number) => <OperationsPanel section="providers" revision={revision} members={[]} request={request as ApiRequest} />;
  const { rerender } = render(view(0));
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  await open("Codex");
  expect(screen.getByRole("region", { name: "服务商详情" })).toHaveFocus();
  rows = [];
  rerender(view(1));
  await screen.findByText("暂无服务商记录");
  expect(screen.getByRole("region", { name: "服务商列表" })).toHaveFocus();
  rows = [codex];
  rerender(view(2));
  expect(await screen.findByRole("button", { name: /^Codex/ })).toBeVisible();
  expect(screen.queryByRole("region", { name: "服务商详情" })).toBeNull();
});

it("重检只在按下后提交一次，未获有效记录时等待原请求核对，空记录也是有效回执", async () => {
  const path = "/api/v1/providers/reprobe";
  let reply!: (value: Response) => void;
  const send = vi.fn(async (url: string, _options: RequestInit) =>
    url === path ? new Promise<Response>(resolve => { reply = resolve; }) : Response.json([]));
  vi.stubGlobal("fetch", send);
  render(<OperationsPanel section="providers" revision={0} members={[]} request={apiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  await screen.findByText("暂无服务商记录");
  const button = screen.getAllByRole("button", { name: "重新检测" })[0];
  expect(send).toHaveBeenCalledTimes(4);
  fireEvent.click(button);
  fireEvent.click(button);
  expect(button).toBeDisabled();
  expect(screen.getByRole("status")).toHaveTextContent("重新检测，等待回执");
  expect(send).toHaveBeenCalledTimes(5);
  await act(async () => reply(Response.json([{ ...codex, id: "" }])));
  expect(screen.getByRole("alert")).toHaveTextContent("未收到有效的本机检测记录");
  expect(pendingWrites()).toHaveLength(1);
  expect(send).toHaveBeenCalledTimes(5);
  fireEvent.click(button);
  await act(async () => reply(Response.json([])));
  expect(screen.getByRole("status")).toHaveTextContent("已重新检测本机服务商。");
  expect(send).toHaveBeenCalledTimes(10);
  const posts = send.mock.calls.filter(([url]) => url === path).map(([, init]) => init);
  expect(posts).toHaveLength(2);
  expect(posts[0].method).toBe("POST");
  expect(posts[0].body).toBeUndefined();
  expect(posts[1].headers).toEqual(posts[0].headers);
  expect(pendingWrites()).toEqual([]);
});

it("Pi 候选保留带斜杠的 ID，不展示哈希和最近运行回执", async () => {
  const first = { provider: "gateway", model: "group/deepseek", local_http: true };
  const second = { provider: "local", model: "folder/group/two" };
  let status: ProviderStatus = {
    ...pi, connection: {
      candidates: [first, second], resolved_model: first, default_model: first, config_revision: "stat:abcdef0123456789".repeat(8),
      last_run: {
        connection: { resolved_model: second, config_revision: "stat:99999999", account_provider: "previous-vendor" },
        observed_at: "2026-12-02T00:16:00Z", selection: { id: "pi", path: "/pi", version: "1.5.2", transport: "rpc" },
      },
      route: { observed_at: "2026-12-02T00:12:00Z", reason: "暂不支持结构化选人" },
    },
  };
  const path = "/api/v1/providers/pi/configuration";
  const request = vi.fn(async (target: string, options?: Parameters<ApiRequest>[1]) => {
    if (target === "/api/v1/me/accounts") return [];
    if (target === "/api/v1/providers") return [status];
    if (target === "/api/v1/providers/candidates") return [];
    if (target === path) {
      const choice = options?.body as ConnectionModel;
      const selected = choice.provider ? choice : undefined;
      status = { ...status, connection: { ...status.connection, selected_model: selected, resolved_model: selected ?? first } };
      return selected ?? { provider: "", model: "" };
    }
    if (target === "/api/v1/providers/discovered") return [];
    throw new Error(target);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  await open("Pi");
  const selection = await screen.findByLabelText("模型选择");
  expect(selection).toHaveValue("");
  expect(screen.getByRole("option", { name: "gateway/group/deepseek" })).not.toHaveAccessibleDescription(/本地 HTTP/);
  expect(screen.queryByText(/本地 HTTP|明文传输|无法验证服务进程身份/)).toBeNull();
  expect(screen.queryByText(/stat:abcdef/)).toBeNull();
  fireEvent.change(selection, { target: { value: "local/folder/group/two" } });
  expect(screen.queryByText(/无法验证服务进程身份/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "检测并连接" }));
  expect(await screen.findByRole("button", { name: "恢复自动选择" })).toBeVisible();
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: second });
  expect(screen.queryByText(/本地 HTTP|明文传输|无法验证服务进程身份/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "恢复自动选择" }));
  expect(await screen.findByText("已恢复 Pi 自动选择。")).toBeVisible();
  await waitFor(() => expect(screen.getByLabelText("模型选择")).toHaveValue(""));
  expect(screen.queryByText(/诊断详情|最近实际模型|最近模型回执|previous-vendor|stat:abcdef/)).toBeNull();
});
