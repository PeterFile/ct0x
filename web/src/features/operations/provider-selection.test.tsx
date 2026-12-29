import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type {
  ConnectionModel, DiscoveredAgent, ProviderBinary, ProviderInstallations, ProviderStatus,
} from "../../api/types";
import { providerStatus } from "../../test/provider";
import { formatDateTime } from "../../ui/format";
import { ApiError, pendingWrites, request as apiRequest } from "../../api/client";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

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
  const back = screen.queryByRole("button", { name: "返回服务商列表" });
  if (back) fireEvent.click(back);
  fireEvent.click(await screen.findByRole("button", { name: new RegExp(`^${name}`) }));
}

it("安装候选接口成功返回空列表时仍显示 Registry 的服务商", async () => {
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [codex];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Codex");
  const card = within((await screen.findByRole("heading", { name: codex.display_name })).closest("article")!);
  expect(card.getByText("已安装")).toBeVisible();
  expect(card.getByText("已登录")).toBeVisible();
  expect(card.getByText("未检测")).toBeVisible();
  expect(card.queryByText("模型连通性事件")).toBeNull();
  expect(card.queryByRole("combobox")).toBeNull();
  expect(screen.queryByText("没有服务商检测记录。")).toBeNull();
});

it("新驱动按登记别名搜索并使用默认图标，能力声明不能替代检测回执", async () => {
  const driver: ProviderStatus = {
    ...providerStatus, id: "custom", display_name: "本机校对", search_aliases: ["editor", "Atlas"], install: "installed",
    capabilities: { ...providerStatus.capabilities, resume: true, compact: true, mcp_tool_route: true, binary_selection: true },
  };
  const request = async (path: string) => {
    if (path === "/api/v1/providers") return [driver, codex];
    if (path.endsWith("/candidates")) return [{ id: driver.id, name: "安装候选", candidates: [] }];
    if (path.endsWith("/discovered")) return [{ id: driver.id, name: "本地程序", description: "文本工具", installed: true }];
    throw new Error(path);
  };
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await screen.findByRole("button", { name: /^Codex/ });
  const search = screen.getByRole("searchbox");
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
  expect(detail().getByRole("combobox", { name: "本机校对 版本与路径" })).toBeVisible();
  fireEvent.click(detail().getByText("检测详情与回执"));
  expect(detail().queryByRole("list", { name: "支持" })).toBeNull();
  const unverified = within(detail().getByRole("list", { name: "未证实支持" }));
  for (const label of ["继续会话", "压缩", "MCP"]) expect(unverified.getByText(label)).toBeVisible();
});

it.each([
  ["unchecked", "待检测"], ["missing", "未找到"], ["installed", "已安装"], ["incompatible", "不兼容"],
])("显示运行器安装状态 %s", async (install, label) => {
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [{ ...codex, install }];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Codex");
  const card = within((await screen.findByRole("heading", { name: codex.display_name })).closest("article")!);
  expect(card.getByText("安装").nextElementSibling).toHaveTextContent(label);
});

it("原生候选与仅发现记录并存时显示已注册的适配器及其运行证据", async () => {
  const acp: ProviderStatus = {
    ...codex, id: "offline-acp", display_name: "offline-acp", path: "/local/acp", version: "1.0.0", transport: "acp",
    account: "not_required", connectivity: "available", observed_capabilities: { ...codex.observed_capabilities, mcp: true },
    connectivity_evidence: { outcome: "model_response", observed_at: "2026-12-02T00:05:30Z" },
    evidence: "控制器登记的离线版本",
  };
  const command: ProviderStatus = {
    ...acp, id: "claude", display_name: "Claude Code", path: "/local/offline-command", transport: "non-interactive",
    account: "unknown", observed_capabilities: codex.observed_capabilities,
  };
  const groups: ProviderInstallations[] = [
    { id: pi.id, name: pi.display_name, candidates: [] },
    { id: codex.id, name: codex.display_name, candidates: [] },
    { id: "gemini", name: "Gemini CLI", discovery_only: true, candidates: [{ path: "/local/gemini", install: "installed" }] },
    { id: "claude", name: "Claude Code", discovery_only: true, candidates: [{ path: "/local/claude", install: "installed" }] },
  ];
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [pi, codex, acp, command];
    if (path === "/api/v1/providers/candidates") return groups;
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Codex");
  expect(await screen.findByRole("combobox", { name: "Codex 版本与路径" })).toBeVisible();
  await open("Pi");
  expect(await screen.findByRole("combobox", { name: "Pi 版本与路径" })).toBeVisible();
  expect(await screen.findByRole("button", { name: "检测并连接 Pi" })).toBeVisible();
  await open("Gemini CLI");
  const discovery = within((await screen.findByRole("heading", { name: "Gemini CLI" })).closest("article")!);
  expect(discovery.getByText("安装记录只读，无法在此选择版本。")).toBeVisible();
  expect(discovery.getByText("/local/gemini")).not.toBeVisible();
  fireEvent.click(discovery.getByText("查看版本与路径"));
  expect(discovery.getByText("/local/gemini")).toBeVisible();
  expect(discovery.queryByRole("combobox")).toBeNull();
  for (const [name, account, mcp] of [["offline-acp", "无需登录", "支持"], ["Claude Code", "未知", "未证实支持"]]) {
    await open(name);
    const card = within((await screen.findByRole("heading", { name })).closest("article")!);
    expect(card.getByText(account)).toBeVisible();
    expect(card.getByText("可用")).toBeVisible();
    expect(card.getByText("模型已响应")).not.toBeVisible();
    fireEvent.click(card.getByText("检测详情与回执"));
    expect(card.getByText("模型已响应")).toBeVisible();
    const list = within(card.getByText("能力").nextElementSibling as HTMLElement).getByRole("list", { name: mcp });
    expect(within(list).getByText("MCP")).toBeVisible();
    expect(card.queryByRole("combobox")).toBeNull();
    expect(card.queryByRole("button", { name: "保存选择" })).toBeNull();
  }
  fireEvent.click(within(screen.getByRole("heading", { name: "Claude Code" }).closest("article")!).getByText("查看版本与路径"));
  expect(screen.getByText("/local/offline-command")).toBeVisible();
  expect(screen.getByText("/local/claude")).toBeVisible();
});

it.each([
  { outcome: "model_response", connectivity: "available", state: "可用", event: "模型已响应" },
  { outcome: "model_network_failure", connectivity: "unavailable", state: "不可用", event: "模型网络异常" },
  { outcome: "model_rate_limited", connectivity: "limited", state: "受限", event: "模型请求被限流" },
  { outcome: "model_quota_exhausted", connectivity: "limited", state: "受限", event: "账号额度已用尽" },
  { outcome: "model_credits_exhausted", connectivity: "limited", state: "受限", event: "账号可用积分不足" },
  { outcome: "model_key_spend_limited", connectivity: "limited", state: "受限", event: "密钥已达到消费上限" },
  { outcome: "model_project_spend_limited", connectivity: "limited", state: "受限", event: "服务商项目已达到消费上限" },
  { outcome: "model_organization_spend_limited", connectivity: "limited", state: "受限", event: "服务商组织已达到消费上限" },
  { outcome: "model_gateway_spend_limited", connectivity: "limited", state: "受限", event: "服务商网关已达到消费上限" },
] as const)("分别展示本地探测和模型运行观测 $outcome", async ({ outcome, connectivity, state, event }) => {
  const observed_at = "2026-12-02T00:05:30Z";
  const resets_at = outcome === "model_quota_exhausted" ? "2026-12-02T02:00:00Z" : undefined;
  const status: ProviderStatus = { ...codex, connectivity, connectivity_evidence: { outcome, observed_at, resets_at } };
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [status];
    if (path === "/api/v1/providers/candidates") return [{ id: codex.id, name: codex.display_name, candidates: [] }];
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Codex");
  const card = within((await screen.findByRole("heading", { name: codex.display_name })).closest("article")!);
  expect(await card.findByText(state)).toBeVisible();
  expect(card.getByText("模型连通性事件").nextElementSibling).toHaveTextContent(event);
  if (resets_at) expect(card.getByText("额度重置时间").nextElementSibling).toHaveTextContent(formatDateTime(resets_at));
  else expect(card.queryByText("额度重置时间")).toBeNull();
  const observedCell = card.getByText("模型观测时间").nextElementSibling!;
  expect(observedCell).toHaveTextContent(formatDateTime(observed_at));
  expect(observedCell.querySelector("time")).toHaveAttribute("datetime", observed_at);
  expect(card.getByText("本地检测证据").nextElementSibling).toHaveTextContent(codex.evidence!);
  const checkedCell = card.getByText("本地检测时间").nextElementSibling!;
  expect(checkedCell).toHaveTextContent(formatDateTime(codex.checked_at));
  expect(checkedCell.querySelector("time")).toHaveAttribute("datetime", codex.checked_at);
});

it("版本保存与检测未完成合成一条回执，编辑下一版或提交被拒不再沿用成功状态", async () => {
  const active = { path: "/picked", version: "v2" };
  const saved = { ...codex, ...active, account: "unknown", checked_at: "0001-01-01T00:00:00Z", evidence: "提供方选择已保存，尚未完成检测" };
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [saved];
    if (path.endsWith("/candidates")) return [{ id: "codex", name: "Codex", choice: active, candidates: [{ ...active, install: "installed" }] }];
    if (path.endsWith("/discovered")) return [];
    if (path === "/api/v1/providers/codex/selection") throw new ApiError(403, { code: "forbidden", message: "不能清除已保存的选择" });
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Codex");
  const select = await screen.findByRole("combobox", { name: "Codex 版本与路径" });
  expect(select).toHaveValue(active.path);
  expect(detail().getAllByText(/选择已保存/)).toHaveLength(1);
  expect(detail().getByRole("status")).toHaveTextContent("版本选择已保存，下次执行生效。检测尚未完成。");
  fireEvent.change(select, { target: { value: "" } });
  expect(detail().queryByText(/选择已保存/)).toBeNull();
  fireEvent.click(detail().getByRole("button", { name: "保存选择" }));
  expect(await detail().findByRole("alert")).toHaveTextContent("不能清除已保存的选择");
  expect(select).toHaveValue("");
  expect(detail().getByText("待保存")).toBeVisible();
  expect(detail().queryByText(/选择已保存/)).toBeNull();
  expect(request).toHaveBeenCalledWith("/api/v1/providers/codex/selection", { method: "POST", body: { path: "" } });
});

it("显示本机运行器的可选版本和路径，并将第三方运行器标记为仅发现", async () => {
  const active = { path: "/local/codex/0.173.0/codex", version: "0.173.0" };
  const other = { path: "/local/codex/0.172.0/codex", version: "0.172.0" };
  const candidates: ProviderInstallations[] = [{
    id: "codex", name: "Codex", candidates: [
      { ...active, install: "installed" }, { ...other, install: "installed" },
    ],
  }, {
    id: "claude", name: "Claude Code", discovery_only: true,
    candidates: [{ path: "/local/claude", install: "installed" }],
  }];
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === "/api/v1/providers") return [{ ...codex, ...active, account: "unknown" }];
    if (path === "/api/v1/providers/candidates") return candidates;
    if (path === "/api/v1/providers/codex/selection") {
      candidates[0].choice = options?.body as ProviderBinary;
      return options?.body;
    }
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Codex");
  const select = await screen.findByRole("combobox", { name: "Codex 版本与路径" });
  expect(within(select).getByRole("option", { name: "自动查找" })).toBeEnabled();
  expect(screen.getByRole("option", { name: /0\.172\.0.*\/local\/codex\/0\.172\.0\/codex/ })).toBeVisible();
  fireEvent.change(select, { target: { value: other.path } });
  fireEvent.click(screen.getByRole("button", { name: "保存选择" }));
  expect(await screen.findByText("已保存，下次执行生效。")).toBeVisible();
  expect(request).toHaveBeenCalledWith("/api/v1/providers/codex/selection", {
    method: "POST", body: other,
  });
  expect(screen.getByRole("combobox", { name: "Codex 版本与路径" })).toHaveValue(other.path);
  await open("Claude Code");
  expect(screen.getByText("安装记录只读，无法在此选择版本。")).toBeVisible();
  fireEvent.click(screen.getByText("查看版本与路径"));
  expect(screen.getByText("/local/claude")).toBeVisible();
  expect(screen.queryByRole("combobox", { name: /Claude/ })).toBeNull();
});

it.each([
  ["缺少版本", undefined], ["空版本", ""], ["空白版本", " "],
])("%s的已安装候选只读显示且不能保存", async (_kind, version) => {
  const candidatePath = "/unknown/pi";
  const selection = "/api/v1/providers/pi/selection";
  const group: ProviderInstallations = {
    id: "pi", name: "Pi", candidates: [{ path: candidatePath, version, install: "installed" }],
  };
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (path === "/api/v1/providers") return [];
    if (path === "/api/v1/providers/candidates") return [group];
    if (path === selection) return options?.body;
    if (path === "/api/v1/providers/discovered") return [];
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Pi");
  const select = await screen.findByRole("combobox", { name: "Pi 版本与路径" });
  const option = within(select).getByRole("option", { name: `版本未知 ${candidatePath}` });
  const save = screen.getByRole("button", { name: "保存选择" });
  expect(option).toBeVisible();
  fireEvent.change(select, { target: { value: candidatePath } });
  expect(select).toHaveValue(candidatePath);
  await act(async () => {
    fireEvent.submit(save.closest("form")!);
  });
  expect(request).not.toHaveBeenCalledWith(selection, expect.objectContaining({ method: "POST" }));
  expect(option).toBeDisabled();
  expect(save).toBeDisabled();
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
  await open("Pi");
  const select = await screen.findByRole("combobox", { name: "Pi 版本与路径" });
  expect(select).toHaveDisplayValue("已保存的版本 1.5.2 不可用");
  expect(within(select).getByRole("option", { name: "使用启动参数" })).toBeEnabled();
  expect(screen.getByText("已保存的版本需核对")).toBeVisible();
  expect(screen.getByText("/old/pi")).toBeVisible();
  expect(screen.getByText("/custom/pi")).not.toBeVisible();
  fireEvent.click(screen.getByText("启动参数路径"));
  expect(screen.getByText("/custom/pi")).toBeVisible();
  expect(screen.getByRole("option", { name: "已保存的版本 1.5.2 不可用" })).toBeDisabled();
  expect(screen.getByRole("option", { name: /1\.4\.0.*不兼容/ })).toBeDisabled();
  expect(screen.getByRole("option", { name: /版本未知.*\/unknown\/pi/ })).toBeVisible();
  expect(screen.getByRole("button", { name: "保存选择" })).toBeDisabled();
  fireEvent.change(select, { target: { value: "" } });
  fireEvent.click(screen.getByRole("button", { name: "保存选择" }));
  expect(await screen.findByText("已恢复默认查找方式，下次执行生效。")).toBeVisible();
  expect(request).toHaveBeenCalledWith("/api/v1/providers/pi/selection", {
    method: "POST", body: { path: "" },
  });
});

it("手动连接 Pi 使用厂商和模型 ID，并显示服务端账户状态", async () => {
  let status: ProviderStatus = { ...pi, account: "unknown" };
  const choice: ConnectionModel = { provider: "offline-vendor", model: "family/offline-one" };
  const path = "/api/v1/providers/pi/configuration";
  const request = vi.fn(async (target: string, options?: Parameters<ApiRequest>[1]) => {
    if (target === "/api/v1/providers") return [status];
    if (target === "/api/v1/providers/candidates") return [];
    if (target === path) {
      const selection = options?.body as Partial<ConnectionModel>;
      status = selection.provider && selection.model ?
        { ...status, account: "logged_in", connection: { selected_model: selection as ConnectionModel } } :
        { ...status, account: "unknown", connection: undefined };
      return selection.provider ? selection : { provider: "", model: "" };
    }
    if (target === "/api/v1/providers/discovered") return [];
    throw new Error(target);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Pi");
  fireEvent.change(await screen.findByLabelText("Pi 厂商"), { target: { value: choice.provider } });
  fireEvent.change(screen.getByLabelText("Pi 模型 ID"), { target: { value: choice.model } });
  fireEvent.click(screen.getByRole("button", { name: "检测并连接 Pi" }));
  expect(await detail().findByText("已登录")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: choice });
  expect(detail().getByText("未检测")).toBeVisible();
  expect(screen.getByLabelText("Pi 模型 ID")).toHaveValue(choice.model);
  fireEvent.click(screen.getByRole("button", { name: "恢复自动选择" }));
  expect(await detail().findByText("未知")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: {} });
  expect(screen.getByLabelText("Pi 模型 ID")).toHaveValue("");
});

it("Pi 自动登录后显示实际厂商和模型，并允许显式选择", async () => {
  const automatic: ConnectionModel = { provider: "auto-vendor", model: "family/automatic" };
  const choice: ConnectionModel = { provider: "manual-vendor", model: "family/manual" };
  const path = "/api/v1/providers/pi/configuration";
  let status: ProviderStatus = { ...pi, connection: { resolved_model: automatic, account_provider: automatic.provider } };
  const request = vi.fn(async (target: string, options?: Parameters<ApiRequest>[1]) => {
    if (target === "/api/v1/providers") return [status];
    if (target === "/api/v1/providers/candidates") return [];
    if (target === path) {
      const selected = options?.body as ConnectionModel;
      status = { ...status, connection: { selected_model: selected, resolved_model: selected, account_provider: selected.provider } };
      return selected;
    }
    if (target === "/api/v1/providers/discovered") return [];
    throw new Error(target);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  await open("Pi");
  expect(await detail().findByText("已登录")).toBeVisible();
  expect(screen.getByText("账户厂商").nextElementSibling).toHaveTextContent(automatic.provider);
  expect(screen.getByText("当前模型").nextElementSibling).toHaveTextContent(`${automatic.provider}/${automatic.model}`);
  const provider = screen.getByLabelText("Pi 厂商"), model = screen.getByLabelText("Pi 模型 ID");
  expect(provider).toHaveValue("");
  expect(model).toHaveValue("");
  fireEvent.change(provider, { target: { value: choice.provider } });
  fireEvent.change(model, { target: { value: choice.model } });
  fireEvent.click(screen.getByRole("button", { name: "检测并连接 Pi" }));
  expect(await screen.findByText("已保存 Pi 模型选择。")).toBeVisible();
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: choice });
  expect(await screen.findByText(`${choice.provider}/${choice.model}`)).toBeVisible();
});

it("Pi 候选保留带斜杠的 ID，切换和恢复自动选择不覆盖最近回执", async () => {
  const first = { provider: "gateway", model: "group/deepseek", local_http: true };
  const second = { provider: "local", model: "folder/group/two" };
  let status: ProviderStatus = {
    ...pi, connection: {
      candidates: [first, second], resolved_model: first, default_model: first, config_revision: "current",
      last_run: {
        connection: { resolved_model: second, config_revision: "previous", account_provider: "previous-vendor" },
        observed_at: "2026-12-02T00:16:00Z", selection: { id: "pi", path: "/pi", version: "1.5.2", transport: "rpc" },
      },
      route: { observed_at: "2026-12-02T00:12:00Z", reason: "暂不支持结构化选人" },
    },
  };
  const path = "/api/v1/providers/pi/configuration";
  const request = vi.fn(async (target: string, options?: Parameters<ApiRequest>[1]) => {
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
  await open("Pi");
  const selection = await screen.findByLabelText("Pi 模型选择");
  expect(selection).toHaveValue("");
  expect(screen.queryByText(/本地 HTTP|明文传输|无法验证服务进程身份/)).toBeNull();
  expect(screen.getByText("最近实际模型").nextElementSibling).toHaveTextContent("local/folder/group/two");
  const lastRunCell = screen.getByText("最近模型回执").nextElementSibling!;
  expect(lastRunCell).toHaveTextContent(formatDateTime("2026-12-02T00:16:00Z"));
  expect(lastRunCell.querySelector("time")).toHaveAttribute("datetime", "2026-12-02T00:16:00Z");
  expect(screen.getByText("暂不支持结构化选人")).toBeVisible();
  fireEvent.change(selection, { target: { value: "local/folder/group/two" } });
  expect(screen.queryByText(/无法验证服务进程身份/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "检测并连接 Pi" }));
  expect(await screen.findByRole("button", { name: "恢复自动选择" })).toBeVisible();
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: second });
  expect(screen.getByText("Pi 默认模型").nextElementSibling).toHaveTextContent("gateway/group/deepseek");
  expect(screen.queryByText(/本地 HTTP|明文传输|无法验证服务进程身份/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "恢复自动选择" }));
  expect(await screen.findByText("已恢复 Pi 自动选择。")).toBeVisible();
  await waitFor(() => expect(screen.getByLabelText("Pi 模型选择")).toHaveValue(""));
  expect(request).toHaveBeenCalledWith(path, { method: "POST", body: {} });
  expect(screen.getByText("最近实际模型").nextElementSibling).toHaveTextContent("local/folder/group/two");
  fireEvent.click(screen.getByText("检测详情与回执"));
  expect(screen.getByText("当前配置版本").nextElementSibling).toHaveTextContent("current");
  expect(screen.getByText("最近运行配置版本").nextElementSibling).toHaveTextContent("previous");
  expect(screen.getByText("最近运行账户厂商").nextElementSibling).toHaveTextContent("previous-vendor");
});

it("服务商只展示 Agent，同一可执行程序合并本机发现与运行状态", async () => {
  const discovered: DiscoveredAgent[] = [
    { id: "codex", name: "Codex", website: "https://openai.com/codex", description: "OpenAI CLI", installed: true, path: "/local/codex" },
    { id: "cursor", name: "Cursor CLI", website: "https://cursor.com", description: "Cursor coding agent", installed: true, path: "/usr/local/bin/cursor-agent" },
    { id: "qwen", name: "Qwen Code", website: "https://github.com/QwenLM/qwen-code", description: "Terminal coding agent", installed: false },
  ];
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [codex];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") return discovered;
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  const connected = within(await screen.findByRole("region", { name: "已安装的受管 Agent" }));
  expect(connected.getAllByRole("button")).toHaveLength(1);
  expect(connected.getByRole("button", { name: /^Codex/ })).toBeVisible();

  const found = within(screen.getByRole("region", { name: "本机已发现" }));
  expect(found.getByRole("button", { name: "Cursor CLI" })).toBeVisible();
  expect(found.getByText(/暂未接入工作区运行/)).toBeVisible();
  expect(connected.getAllByText(/已登录/)).toHaveLength(1);

  const more = within(screen.getByRole("region", { name: "更多 Agent" }));
  expect(more.getAllByRole("button")).toHaveLength(1);
  expect(more.getByRole("button", { name: /^Qwen Code/ })).toBeVisible();
  expect(request.mock.calls.map(([url]) => url)).not.toContain("/api/v1/providers/directory");
  expect(screen.queryByRole("group", { name: "服务商分类" })).toBeNull();
  expect(screen.getAllByRole("button", { name: /^Codex/ })).toHaveLength(1);

  fireEvent.click(connected.getByRole("button", { name: /^Codex/ }));
  expect(detail().getByText("OpenAI CLI")).not.toBeVisible();
  fireEvent.click(detail().getByText("本机发现说明"));
  expect(detail().getByText("OpenAI CLI")).toBeVisible();
  expect(detail().getByRole("link", { name: "https://openai.com/codex" })).toHaveAttribute("target", "_blank");
});

it("按 Agent 名称和描述搜索，清空筛选后恢复所有分组", async () => {
  const discovered: DiscoveredAgent[] = [
    { id: "dsh", name: "DeepSeek Harness", description: "plugin agent", installed: false },
    { id: "cursor", name: "Cursor CLI", description: "editor agent", installed: true, path: "/bin/cursor-agent" },
  ];
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") return discovered;
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  const search = await screen.findByRole("searchbox", { name: "查找服务商" });

  await screen.findByRole("button", { name: "Cursor CLI" });
  fireEvent.change(search, { target: { value: "deepseek" } });
  expect(screen.queryByRole("region", { name: "本机已发现" })).toBeNull();
  expect(screen.getByRole("button", { name: /^DeepSeek Harness/ })).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("显示 1 项，共 2 项");

  fireEvent.change(search, { target: { value: "editor" } });
  expect(screen.queryByRole("region", { name: "更多 Agent" })).toBeNull();
  expect(screen.getByRole("button", { name: "Cursor CLI" })).toBeVisible();
  fireEvent.change(search, { target: { value: "not-exist-provider" } });
  expect(screen.getByText("没有匹配“not-exist-provider”的服务商。")).toBeVisible();

  expect(screen.getByRole("status")).toHaveTextContent("显示 0 项，共 2 项");
  fireEvent.click(screen.getByRole("button", { name: "清除筛选" }));
  expect(search).toHaveValue("");
  expect(search).toHaveFocus();
  expect(screen.getByRole("button", { name: "Cursor CLI" })).toBeVisible();
  expect(screen.getByRole("button", { name: /^DeepSeek Harness/ })).toBeVisible();
});

it("点击仅发现的 Agent 进入详情，过滤非安全链接并支持返回保留搜索", async () => {
  const discovered: DiscoveredAgent[] = [
    { id: "cline", name: "Cline", website: "javascript:alert(1)", description: "Autonomous agent", installed: true, path: "/opt/bin/cline" },
    { id: "goose", name: "Goose", description: "Open source agent", installed: false },
  ];
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") return discovered;
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  const search = await screen.findByRole("searchbox", { name: "查找服务商" });
  fireEvent.change(search, { target: { value: "cline" } });

  fireEvent.click(await screen.findByRole("button", { name: /^Cline/ }));
  expect(screen.queryByRole("region", { name: "服务商列表" })).toBeNull();
  expect(detail().getByText("只发现了可执行文件，尚未证实已登录、能连通或能执行成员任务。")).toBeVisible();
  expect(detail().getByText("/opt/bin/cline")).toBeVisible();
  expect(detail().queryByRole("link")).toBeNull();

  const back = detail().getByRole("button", { name: "返回服务商列表" });
  expect(back.parentElement).toBe(screen.getByRole("region", { name: "服务商详情" }));
  expect(back).toHaveAttribute("type", "button");
  fireEvent.click(back);
  expect(screen.queryByRole("region", { name: "服务商详情" })).toBeNull();
  expect(screen.getByRole("button", { name: /^Cline/ })).toHaveFocus();
  expect(screen.getByRole("searchbox", { name: "查找服务商" })).toHaveValue("cline");
  fireEvent.change(screen.getByRole("searchbox", { name: "查找服务商" }), { target: { value: "" } });

  fireEvent.click(screen.getByRole("button", { name: /^Goose/ }));
  expect(detail().getByText("仅供查看程序信息与检测本机安装情况，工作区暂不支持用它运行任务。")).toBeVisible();
});

it("本机发现失败时仍保留既有运行器展示", async () => {
  const request = vi.fn(async (path: string) => {
    if (path === "/api/v1/providers") return [codex];
    if (path === "/api/v1/providers/candidates") return [];
    if (path === "/api/v1/providers/discovered") throw { problem: { message: "扫描超时" } };
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  expect(await screen.findByRole("button", { name: /^Codex/ })).toBeVisible();
  expect(screen.getByRole("alert")).toHaveTextContent("本机发现加载失败：扫描超时");
});

it("主来源失败时继续列出已读取的程序，按来源独立恢复，不重新检测", async () => {
  const root = "/api/v1/providers";
  const ready = new Set<string>();
  const request = vi.fn(async (path: string) => {
    if (path === root + "/discovered") return [{ id: "cli", name: "本机工具", installed: true }];
    if (!ready.has(path)) throw { problem: { message: path === root ? "状态未知" : "目录不可读" } };
    return path === root ? [codex] : [];
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  const tool = await screen.findByRole("button", { name: "本机工具" });
  expect(tool).toHaveAccessibleDescription("暂未接入工作区运行");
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
    root, root + "/candidates", root + "/discovered", root, root + "/candidates",
  ]);
});

it("按连通和登录优先级各留一个状态，版本不兼容只说一次，保留别名搜索和返回焦点", async () => {
  const cases = [
    ["available", "logged_out", "可用"], ["limited", "logged_out", "未登录"],
    ["limited", "logged_in", "受限"], ["unavailable", "logged_in", "不可用"], ["unchecked", "logged_in", "已登录"],
  ];
  const rows = cases.map(([connectivity, account], i) => ({ ...codex, connectivity, account, display_name: "工具" + i, id: "tool" + i }));
  const incompatible = { ...codex, search_aliases: ["openai", "chatgpt"], install: "incompatible" };
  const request = async (path: string) => path === "/api/v1/providers" ? [...rows, incompatible] : [];
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  const group = await screen.findByRole("region", { name: "已安装的受管 Agent" });
  expect(within(group).getByRole("heading")).toHaveTextContent("已安装的受管 Agent 5");
  for (const [i, row] of within(group).getAllByRole("button").entries()) {
    expect(row.querySelector(".ops-provider-mark")).toHaveTextContent(cases[i][2]);
    expect(within(row).getAllByText(cases[i][2])).toHaveLength(1);
  }
  const search = screen.getByRole("searchbox", { name: "查找服务商" });
  fireEvent.change(search, { target: { value: " chatGPT " } });
  expect(screen.getByRole("status")).toHaveTextContent("显示 1 项，共 6 项");
  fireEvent.click(screen.getByRole("button", { name: "Codex 版本不兼容" }));
  expect(screen.getByRole("region", { name: "服务商详情" })).toHaveFocus();
  fireEvent.click(detail().getByText("返回服务商列表"));
  expect(screen.getByRole("button", { name: "Codex 版本不兼容" })).toHaveFocus();
  expect(screen.getByRole("searchbox")).toHaveValue(" chatGPT ");
});

it("所选程序消失后焦点回到列表，后续读到同名程序不自动打开旧详情", async () => {
  let rows = [codex];
  const request = async (path: string) => path === "/api/v1/providers" ? rows : [];
  const view = (revision: number) => <OperationsPanel section="providers" revision={revision} members={[]} request={request as ApiRequest} />;
  const { rerender } = render(view(0));
  await open("Codex");
  expect(screen.getByRole("region", { name: "服务商详情" })).toHaveFocus();
  rows = [];
  rerender(view(1));
  await screen.findByText("没有服务商检测记录。");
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
  try {
    render(<OperationsPanel section="providers" revision={0} members={[]} request={apiRequest} />);
    const button = screen.getByRole("button", { name: "重新检测本机服务商" });
    await screen.findByText("没有服务商检测记录。");
    expect(send).toHaveBeenCalledTimes(3);
    fireEvent.click(button);
    fireEvent.click(button);
    expect(button).toBeDisabled();
    expect(screen.getByRole("status")).toHaveTextContent("重新检测，等待回执");
    expect(send).toHaveBeenCalledTimes(4);
    await act(async () => reply(Response.json([{ ...codex, id: "" }])));
    expect(screen.getByRole("alert")).toHaveTextContent("未收到有效的本机检测记录");
    expect(pendingWrites()).toHaveLength(1);
    expect(send).toHaveBeenCalledTimes(4);
    fireEvent.click(button);
    await act(async () => reply(Response.json([])));
    expect(screen.getByRole("status")).toHaveTextContent("已重新检测本机服务商。");
    expect(send).toHaveBeenCalledTimes(8);
    const posts = send.mock.calls.filter(([url]) => url === path).map(([, init]) => init);
    expect(posts).toHaveLength(2);
    expect(posts[0].method).toBe("POST");
    expect(posts[0].body).toBeUndefined();
    expect(posts[1].headers).toEqual(posts[0].headers);
    expect(pendingWrites()).toEqual([]);
  } finally {
    vi.unstubAllGlobals();
    localStorage.clear();
  }
});

it("仅发现的程序保留完整原文、路径与外链，重名和缺名程序能直接核对标识", async () => {
  const agent = { id: "a", name: "演示助手", installed: true, path: "/opt/示例/助手", description: "本机发现的演示程序。",
    website: "https://example.org/guide" };
  const items = [agent, { ...agent, id: "b", name: "同名" }, { ...agent, id: "c", name: "同名" },
    { ...agent, id: "fallback", name: "", description: "需要额外权限，不得自动启动。", website: "file:///opt/program" }];
  const request = vi.fn(async (url: string) => url.endsWith("/discovered") ? items : []);
  render(<OperationsPanel section="providers" members={[]} revision={0} request={request as ApiRequest} />);
  await open("演示助手");
  expect(detail().getByText("演示程序")).toBeVisible();
  expect(detail().getByText(agent.description)).not.toBeVisible();
  expect(detail().getByText(agent.path)).toBeVisible();
  expect(detail().getByText("暂未对接")).toBeVisible();
  const link = detail().getByRole("link", { name: agent.website });
  expect(link).toHaveAccessibleDescription("另开页面");
  expect(link).toHaveAttribute("rel", "noreferrer noopener");
  expect(link).toHaveAttribute("target", "_blank");
  fireEvent.click(detail().getByText("查看发现说明与程序标识"));
  expect(detail().getByText(agent.description)).toBeVisible();
  expect(detail().getByText(agent.id)).toBeVisible();
  await open("同名 c");
  expect(detail().getByText("c")).toBeVisible();
  await open("fallback");
  expect(detail().getByRole("heading", { name: "fallback" })).toBeVisible();
  expect(detail().getByText(items[3].description)).toBeVisible();
  expect(detail().queryByRole("link")).toBeNull();
  expect(request).toHaveBeenCalledTimes(3);
});

it("只读记录按份配对版本与路径，空候选回退发现路径，两者都缺时说明尚无记录", async () => {
  const local = { name: "样例程序", id: "binary", candidates: [
    { path: "/one", version: "v2" }, { path: "/two", version: "  " },
  ], discovery_only: true };
  const request = vi.fn(async (url: string) => {
    if (url.endsWith("/discovered")) return [{ id: "demo", name: "发现路径", path: "/other", installed: true }];
    if (url.endsWith("/candidates")) return [local, { ...local, id: "demo", name: "发现路径", candidates: [] },
      { ...local, id: "none", name: "没有路径", candidates: [] }];
    return [];
  });
  render(<OperationsPanel section="providers" members={[]} revision={0} request={request as ApiRequest} />);
  await open("样例程序");
  expect(detail().getByText("安装记录只读，无法在此选择版本。")).toBeVisible();
  expect(detail().queryByRole("combobox")).toBeNull();
  expect(detail().queryByRole("button", { name: "保存选择" })).toBeNull();
  fireEvent.click(detail().getByText("查看版本与路径"));
  const [first, last] = detail().getAllByRole("listitem");
  expect(first).toHaveTextContent(/版本v2.*可执行路径\/one/);
  expect(last).toHaveTextContent(/版本未知.*可执行路径\/two/);
  await open("发现路径");
  fireEvent.click(detail().getByText("查看版本与路径"));
  expect(detail().getByRole("listitem")).toHaveTextContent(/版本未知.*\/other/);
  await open("没有路径");
  fireEvent.click(detail().getByText("查看版本与路径"));
  expect(detail().getByText("未记录可执行路径。")).toBeVisible();
  expect(request).toHaveBeenCalledTimes(3);
});
