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

it("安装和账户独立于连通性，阻断依据、终端限制及最近限流在收起时仍可见", () => {
  render(<><ProviderSummary status={status} description="需要额外配置。"/><ProviderReport status={status} /></>);
  for (const label of ["已安装", "未登录", "受限", "需要额外配置。", "模型请求被限流", "此终端仅供人工控制，不能用于成员执行。"]) {
    expect(screen.getByText(label)).toBeVisible();
  }
  expect(screen.getByText("原生执行").parentElement).toHaveTextContent("原生运行需要本机权限。");
  expect(screen.getByText(status.evidence!)).toBeVisible();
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
