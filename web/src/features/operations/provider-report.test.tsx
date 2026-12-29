import { setLocale } from "../../i18n";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import type { ProviderStatus } from "../../api/types";
import { providerStatus } from "../../test/provider";
import { formatDateTime } from "../../ui/format";
import { ProviderReport, ProviderSummary } from "./ProviderReport";

const status: ProviderStatus = {
  ...providerStatus, id: "codex", display_name: "Codex", install: "installed", account: "logged_out", connectivity: "limited",
  version: "v2", transport: "pty", path: "/opt/codex",
  native_execution: { ready: false, reason: "原生运行需要本机权限。" },
  capabilities: { ...providerStatus.capabilities, terminal: true },
  observed_capabilities: { ...providerStatus.observed_capabilities, resume: true, compact: true, usage: true },
  evidence: "本机检测返回权限限制", checked_at: "0001-01-01T00:00:00Z",
  connectivity_evidence: { outcome: "model_rate_limited", observed_at: "2026-12-02T18:02:12.123+08:00" },
};

it("健康服务商不渲染顶部异常横幅，所有诊断信息收敛至底部诊断详情", () => {
  const healthy: ProviderStatus = {
    ...providerStatus, id: "codex", display_name: "Codex", install: "installed", account: "logged_in", connectivity: "available",
    version: "v2", transport: "rpc", path: "/opt/codex", evidence: "已读取本机版本", checked_at: "2026-12-03T10:00:03Z",
    connection: {
      config_revision: "stat:0123456789abcdef".repeat(10),
      resolved_model: { provider: "openai", model: "gpt-5" },
    },
  };
  render(<><ProviderSummary status={healthy} /><ProviderReport status={healthy} /></>);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText("本机发现说明")).toBeNull();
  expect(screen.queryByText(/stat:0123456789abcdef/)).toBeNull();
  expect(screen.getByText("/opt/codex")).not.toBeVisible();
  fireEvent.click(screen.getByText("诊断详情"));
  expect(screen.getByText("/opt/codex")).toBeVisible();
  expect(screen.getByText("已读取本机版本")).toBeVisible();
  expect(screen.queryByText(/stat:0123456789abcdef/)).toBeNull();
});

it("异常服务商仅用顶部警告横幅说明问题，详细路径和能力折叠在诊断详情中", () => {
  render(<><ProviderSummary status={status} /><ProviderReport status={status} /></>);
  const alert = screen.getByRole("alert");
  expect(alert).toHaveTextContent("当前未登录，请先在本机完成登录。");
  expect(alert).toHaveTextContent("模型请求被限流");
  expect(alert).toHaveTextContent("此终端仅供人工控制，不能用于成员执行。");
  expect(alert).toHaveTextContent("原生运行需要本机权限。");
  expect(screen.getByText("/opt/codex")).not.toBeVisible();
  const toggle = screen.getByText("诊断详情");
  fireEvent.click(toggle);
  expect(screen.getByText(status.version!)).toBeVisible();
  expect(screen.getByText(status.path!)).toBeVisible();
  expect(screen.getByRole("button", { name: "未检测" })).toHaveAccessibleDescription(status.checked_at);
  expect(screen.getByText("终端（人工控制）")).toBeVisible();
  const at = status.connectivity_evidence!.observed_at;
  const stamp = screen.getByRole("button", { name: formatDateTime(at) });
  expect(stamp).toHaveAttribute("data-tip", at);
  expect(stamp).toHaveAccessibleDescription(at);
  for (const [label, values] of [["支持", ["继续会话", "压缩", "用量"]], ["未证实支持", ["追加输入", "MCP", "沙箱"]]] as const) {
    const group = screen.getByRole("list", { name: label });
    expect(within(group).getAllByRole("listitem").map(el => el.textContent)).toEqual(values);
  }
  fireEvent.click(toggle);
  expect(screen.getByText("/opt/codex")).not.toBeVisible();
});

it("诊断详情保留检测来源、选人核验与原始时间戳", () => {
  const selection = { id: "orbit", transport: "rpc", path: "/old/orbit", version: "v1" };
  const route = { observed_at: "2026-12-03T10:00:01Z", reason: "不支持结构化选人" };
  const last = { observed_at: "2026-12-03T10:00:02Z", selection, connection: { resolved_model: { provider: "actual", model: "seen" } } };
  const value: ProviderStatus = {
    ...providerStatus, id: "orbit", install: "installed", account: "logged_in", connectivity: "available",
    capabilities: { ...providerStatus.capabilities, connection_config: true },
    connection: { route, last_run: last, resolved_model: { provider: "active", model: "selected" } },
    path: "/now/orbit", version: "v2", evidence: "已读取本机版本", checked_at: "2026-12-03T10:00:03Z",
    connectivity_evidence: { outcome: "model_response", observed_at: "2026-12-03T10:00:04Z", resets_at: "2026-12-03T10:00:05Z" },
  };
  const view = (record: ProviderStatus) => <><ProviderSummary status={record} /><ProviderReport status={record} /></>;
  const { rerender } = render(view(value));
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent.click(screen.getByText("诊断详情"));
  expect(screen.getByText("后台结构化选人").nextElementSibling).toHaveTextContent(route.reason);
  expect(screen.getByText("最近实际模型").nextElementSibling).toHaveTextContent("actual/seen");
  expect(screen.getByText("当前模型").nextElementSibling).toHaveTextContent("active/selected");
  expect(screen.getByText("本地检测证据").nextElementSibling).toHaveTextContent(value.evidence!);
  expect(screen.getByText("模型连通性事件").nextElementSibling).toHaveTextContent("模型已响应");
  expect(screen.getByText("检测路径").nextElementSibling).toHaveTextContent("/now/orbit");
  expect(screen.getByText("检测版本").nextElementSibling).toHaveTextContent("v2");
  expect(screen.getByText("额度重置时间").nextElementSibling?.querySelector("time")).toHaveAttribute("datetime", value.connectivity_evidence!.resets_at);
  rerender(view({
    ...value, path: undefined, evidence: undefined, checked_at: "无效",
    connection: { last_run: { selection, observed_at: last.observed_at }, route: { observed_at: status.checked_at } },
  }));
  expect(screen.queryByText("检测路径")).toBeNull();
  expect(screen.queryByText("最近实际模型")).toBeNull();
  expect(screen.getByText("最近模型回执").nextElementSibling?.querySelector("time")).toHaveAttribute("datetime", last.observed_at);
  expect(screen.getByRole("button", { name: "无效时间" })).toHaveAccessibleDescription("无效");
});

it.each([
  ["codex", "提供方选择已保存，尚未完成检测", "服务商选择已保存，检测尚未完成。"],
  ["Pi", "模型选择已保存，尚未完成检测", "Pi 模型选择已保存，检测尚未完成。"],
])("只在 %s 确认选择但尚未检测时显示一次临时回执", (id, evidence, text) => {
  const saved: ProviderStatus = {
    ...providerStatus, id: id.toLowerCase(), display_name: id, install: "installed", path: "/selected", version: "v2", evidence,
    checked_at: "0001-01-01T00:00:00Z",
  };
  const view = (value: ProviderStatus) => <><ProviderSummary status={value} /><ProviderReport status={value} /></>;
  const { rerender } = render(view(saved));
  expect(screen.getByRole("status")).toHaveTextContent(text);
  fireEvent.click(screen.getByText("诊断详情"));
  expect(screen.getAllByText(/选择已保存/)).toHaveLength(1);
  expect(screen.getByText("/selected")).toBeVisible();
  rerender(view({ ...saved, checked_at: "2026-12-21T11:00:00Z", evidence: "只核验了本机版本" }));
  expect(screen.queryByText(/选择已保存/)).toBeNull();
  expect(screen.getByText("只核验了本机版本")).toBeVisible();
});

it("检测发现的风险在折叠诊断时仍保持可见，普通介绍不占据配置区", () => {
  const healthy: ProviderStatus = { ...providerStatus, install: "installed", account: "logged_in" };
  const { rerender } = render(<ProviderSummary status={healthy} description="版本需要额外权限。" />);
  expect(screen.getByRole("alert")).toHaveTextContent("版本需要额外权限。");
  rerender(<ProviderSummary status={healthy} description="本机发现的开发工具" />);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText("本机发现的开发工具")).toBeNull();
});

it("英文界面翻译检测状态并保留原始诊断", async () => {
  await setLocale("en-US");
  try {
    render(<><ProviderSummary status={status} /><ProviderReport status={status} /></>);
    expect(screen.getByRole("alert")).toHaveTextContent("Model request rate limited");
    fireEvent.click(screen.getByText("Diagnostic details"));
    expect(screen.getByText("Installation").nextElementSibling).toHaveTextContent("Installed");
    expect(screen.getByText("Local check evidence").nextElementSibling).toHaveTextContent("本机检测返回权限限制");
    expect(screen.getByRole("list", { name: "Supported" })).toHaveTextContent("Resume session");
  } finally {
    await setLocale("zh-CN");
  }
});
