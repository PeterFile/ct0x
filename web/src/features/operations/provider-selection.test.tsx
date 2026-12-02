import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { ProviderBinary, ProviderInstallations } from "../../api/types";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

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
    if (path === "/api/v1/providers") return [{
      id: "codex", name: "Codex", install: "installed", account: "unknown", connectivity: "unchecked", capabilities: {},
      ...active,
    }];
    if (path === "/api/v1/providers/candidates") return candidates;
    if (path === "/api/v1/providers/codex/selection") {
      candidates[0].choice = options?.body as ProviderBinary;
      return options?.body;
    }
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  const select = await screen.findByRole("combobox", { name: "Codex 版本与路径" });
  expect(screen.getByRole("option", { name: /0\.172\.0.*\/local\/codex\/0\.172\.0\/codex/ })).toBeVisible();
  expect(screen.getByText("仅发现")).toBeVisible();
  expect(screen.getByText("/local/claude")).toBeVisible();
  expect(screen.queryByRole("combobox", { name: /Claude/ })).toBeNull();
  fireEvent.change(select, { target: { value: other.path } });
  fireEvent.click(screen.getByRole("button", { name: "保存选择" }));
  expect(await screen.findByText("已保存。将在下一次执行时使用。")).toBeVisible();
  expect(request).toHaveBeenCalledWith("/api/v1/providers/codex/selection", {
    method: "POST", body: other,
  });
  expect(screen.getByRole("combobox", { name: "Codex 版本与路径" })).toHaveValue(other.path);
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
    throw new Error(path);
  });
  render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
  const select = await screen.findByRole("combobox", { name: "Pi 版本与路径" });
  expect(screen.getByText("/old/pi")).toBeVisible();
  expect(screen.getByText("/custom/pi")).toBeVisible();
  expect(screen.getByRole("option", { name: "已保存的版本 1.5.2 不可用" })).toBeDisabled();
  expect(screen.getByRole("option", { name: /1\.4\.0.*不兼容/ })).toBeDisabled();
  expect(screen.getByRole("option", { name: /版本未知.*\/unknown\/pi/ })).toBeVisible();
  expect(screen.getByRole("button", { name: "保存选择" })).toBeDisabled();
  fireEvent.change(select, { target: { value: "" } });
  fireEvent.click(screen.getByRole("button", { name: "保存选择" }));
  expect(await screen.findByText("已恢复默认查找方式。")).toBeVisible();
  expect(request).toHaveBeenCalledWith("/api/v1/providers/pi/selection", {
    method: "POST", body: { path: "" },
  });
});
