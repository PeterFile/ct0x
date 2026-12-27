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

it("本机发现说明和检测回执可同时展开，检测更新后可分别收起", () => {
  const view = (path: string) => <>
    <ProviderSummary status={status} description="本机发现的命令行工具。" />
    <ProviderReport status={{ ...status, path }} />
  </>;
  const { rerender } = render(view("/first"));
  const description = screen.getByText("本机发现说明");
  const report = screen.getByText("检测详情与回执");
  fireEvent.click(description);
  fireEvent.click(report);
  rerender(view("/second"));
  expect(screen.getByText("本机发现的命令行工具。")).toBeVisible();
  expect(screen.getByText("/second")).toBeVisible();
  fireEvent.click(description);
  expect(screen.getByText("本机发现的命令行工具。")).not.toBeVisible();
  expect(screen.getByText("/second")).toBeVisible();
  fireEvent.click(report);
  expect(screen.getByText("/second")).not.toBeVisible();
});

it("安装和账户独立于连通性，阻断依据、终端限制及最近限流在收起时仍可见", () => {
  render(<><ProviderSummary status={status} description="需要额外配置。"/><ProviderReport status={status} /></>);
  for (const label of ["已安装", "未登录", "受限", "需要额外配置。", "模型请求被限流", "此终端仅供人工控制，不能用于成员执行。"]) {
    expect(screen.getByText(label)).toBeVisible();
  }
  expect(screen.getByText("原生执行").parentElement).toHaveTextContent("原生运行需要本机权限。");
  expect(screen.getByText(status.evidence!)).toBeVisible();
  expect(screen.getByText("本地检测时间").closest("dl")).toBe(screen.getByText("本地检测证据").closest("dl"));
  expect(screen.getByText("本地检测时间")).toBeVisible();
  const at = status.connectivity_evidence!.observed_at;
  const stamp = screen.getByRole("button", { name: formatDateTime(at) });
  expect(stamp).toHaveAttribute("data-tip", at);
  expect(stamp).toHaveAccessibleDescription(at);
  expect(screen.getByText("/opt/codex")).not.toBeVisible();
  const toggle = screen.getByText("检测详情与回执");
  fireEvent.click(toggle);
  expect(screen.getByText(status.version!)).toBeVisible();
  expect(screen.getByText(status.path!)).toBeVisible();
  expect(screen.getByRole("button", { name: "未检测" })).toHaveAccessibleDescription(status.checked_at);
  expect(screen.getByText("终端（人工控制）")).toBeVisible();
  for (const [label, values] of [["支持", ["继续会话", "压缩", "用量"]], ["未证实支持", ["追加输入", "MCP", "沙箱"]]] as const) {
    const group = screen.getByRole("list", { name: label });
    expect(within(group).getAllByRole("listitem").map(el => el.textContent)).toEqual(values);
  }
  fireEvent.click(toggle);
  expect(screen.getByText("模型请求被限流")).toBeVisible();
  expect(screen.getByText("原生执行").parentElement).toBeVisible();
});

it("本地检测、连通性、选人和最近模型各有独立来源和原始时刻", () => {
  const selection = { id: "orbit", transport: "rpc", path: "/old/orbit", version: "v1" };
  const route = { observed_at: "2026-12-03T10:00:01Z", reason: "不支持结构化选人" };
  const last = { observed_at: "2026-12-03T10:00:02Z", selection, connection: { resolved_model: { provider: "actual", model: "seen" } } };
  const value: ProviderStatus = { ...providerStatus, id: "orbit", install: "installed", account: "logged_in", connectivity: "available",
    capabilities: { ...providerStatus.capabilities, connection_config: true },
    connection: { route, last_run: last, resolved_model: { provider: "active", model: "selected" } },
    path: "/now/orbit", version: "v2", evidence: "已读取本机版本", checked_at: "2026-12-03T10:00:03Z",
    connectivity_evidence: { outcome: "model_response", observed_at: "2026-12-03T10:00:04Z", resets_at: "2026-12-03T10:00:05Z" } };
  const view = (record: ProviderStatus) => <><ProviderSummary status={record} /><ProviderReport status={record} /></>;
  const { rerender } = render(view(value));
  expect(screen.getByText("最近模型回执")).toBeVisible();
  expect(screen.getByText("本地检测时间")).not.toBeVisible();
  fireEvent.click(screen.getByText("检测详情与回执"));
  const pairs = [
    ["后台结构化选人", "选人核验时间", route.reason, route.observed_at],
    ["最近实际模型", "最近模型回执", "actual/seen", last.observed_at],
    ["本地检测证据", "本地检测时间", value.evidence!, value.checked_at],
    ["模型连通性事件", "模型观测时间", "模型已响应", value.connectivity_evidence!.observed_at],
  ];
  for (const [name, label, text, raw] of pairs) {
    const group = screen.getByText(name).closest("dl")!;
    expect(within(group).getAllByRole("term").map(el => el.textContent)).toEqual([name, label]);
    expect(within(group).getByText(text)).toBeVisible();
    expect(within(group).getByRole("button")).toHaveAccessibleDescription(raw);
  }
  expect(screen.getByText("当前模型").nextElementSibling).toHaveTextContent("active/selected");
  expect(screen.getByText("额度重置时间").nextElementSibling?.querySelector("time")).toHaveAttribute("datetime", value.connectivity_evidence!.resets_at);
  const binary = screen.getByText("本次检测路径").closest("dl")!;
  expect(binary).toHaveTextContent("/now/orbit");
  expect(within(binary).getByText("本次检测版本").nextElementSibling).toHaveTextContent("v2");
  expect(screen.queryByText("/old/orbit")).toBeNull();
  rerender(view({ ...value, path: undefined, evidence: undefined, checked_at: "无效",
    connection: { last_run: { selection, observed_at: last.observed_at }, route: { observed_at: status.checked_at } } }));
  expect(screen.queryByText("本次检测路径")).toBeNull();
  expect(screen.getByText("本次检测版本").nextElementSibling).toHaveTextContent("v2");
  expect(screen.queryByText("最近实际模型")).toBeNull();
  expect(screen.getByText("最近模型回执").nextElementSibling?.querySelector("time")).toHaveAttribute("datetime", last.observed_at);
  expect(screen.queryByText("后台结构化选人")).toBeNull();
  expect(screen.getByText("选人核验时间").nextElementSibling).toHaveTextContent("未检测");
  expect(screen.queryByText("本地检测证据")).toBeNull();
  expect(screen.getByRole("button", { name: "无效时间" })).toHaveAccessibleDescription("无效");
});

it("未提交设置不能证明原生执行结果，也不把模型响应记为选人通过", () => {
  const orbit: ProviderStatus = { ...status, id: "orbit", display_name: "Orbit", native_execution: { ready: true }, transport: "rpc", checked_at: "无效记录",
    capabilities: { ...status.capabilities, connection_config: true, machine_model: true },
    connection: { account_provider: "vendor", resolved_model: { provider: "active", model: "a/b" } },
    account: "logged_in", connectivity: "available", evidence: "已找到",
    connectivity_evidence: { outcome: "model_response", observed_at: "2026-12-03T02:03:04Z" } };
  const { rerender } = render(<><ProviderSummary status={orbit} /><ProviderReport status={orbit} /></>);
  expect(screen.getByText("原生执行").parentElement).toHaveTextContent("可启动，执行后仍需核验内核回执。");
  expect(screen.getByText("后台结构化选人").nextElementSibling).toHaveTextContent("未验证");
  expect(screen.getByText("账户厂商").nextElementSibling).toHaveTextContent("vendor");
  expect(screen.getByText("当前模型").nextElementSibling).toHaveTextContent("active/a/b");
  expect(screen.queryByText("选人核验时间")).toBeNull();
  expect(screen.getByText("模型已响应")).not.toBeVisible();
  fireEvent.click(screen.getByText("检测详情与回执"));
  expect(screen.getByRole("button", { name: "无效时间" })).toHaveAccessibleDescription("无效记录");
  rerender(<ProviderSummary status={{ ...orbit, capabilities: { ...orbit.capabilities, machine_model: false },
    connection: { route: { observed_at: "2026-12-02T10:15:01Z" } } }} />);
  expect(screen.getByText("后台结构化选人").nextElementSibling).toHaveTextContent("已验证");
  const selectedAt = "2026-12-02T10:15:01Z";
  expect(screen.getByRole("button", { name: formatDateTime(selectedAt) })).toHaveAccessibleDescription(selectedAt);
  rerender(<ProviderSummary status={{ ...orbit, connection: { route: { observed_at: status.checked_at } }, evidence: "模型选择已保存，尚未完成检测" }} />);
  expect(screen.getByText("后台结构化选人").nextElementSibling).toHaveTextContent("未验证");
  expect(screen.queryByText(/模型选择已保存/)).toBeNull();
  expect(screen.getByText("可用")).toBeVisible();
});

it.each([
  ["codex", "提供方选择已保存，尚未完成检测", "服务商选择已保存，检测尚未完成。"],
  ["Pi", "模型选择已保存，尚未完成检测", "Pi 模型选择已保存，检测尚未完成。"],
  ["Orbit", "模型选择已保存，尚未完成检测", "Orbit 模型选择已保存，检测尚未完成。"],
])("只在 %s 确认选择但尚未检测时显示一次临时证据", (id, evidence, text) => {
  const saved: ProviderStatus = { ...providerStatus, id: id.toLowerCase(), display_name: id, install: "installed", path: "/selected", version: "v2", evidence,
    checked_at: "0001-01-01T00:00:00Z" };
  const view = (value: ProviderStatus) => <><ProviderSummary status={value} /><ProviderReport status={value} /></>;
  const { rerender } = render(view(saved));
  expect(screen.getByRole("status")).toHaveTextContent(text);
  expect(screen.getByText("账户").nextElementSibling).toHaveTextContent("未知");
  expect(screen.getByText("连通性").nextElementSibling).toHaveTextContent("未检测");
  expect(screen.queryByText("已验证")).toBeNull();
  fireEvent.click(screen.getByText("检测详情与回执"));
  expect(screen.getAllByText(/选择已保存/)).toHaveLength(1);
  expect(screen.getByText("/selected")).toBeVisible();
  expect(screen.getByText("v2")).toBeVisible();
  rerender(view({ ...saved, checked_at: "2026-12-21T11:00:00Z", evidence: "只核验了本机版本" }));
  expect(screen.queryByText(/选择已保存/)).toBeNull();
  expect(screen.getByText("只核验了本机版本")).toBeVisible();
  rerender(view({ ...saved, evidence: "权限受限，" + evidence }));
  expect(screen.getByText("权限受限，" + evidence)).toBeVisible();
  expect(screen.queryByText(text)).toBeNull();
});
