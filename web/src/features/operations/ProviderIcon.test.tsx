import { stubDialogMethods } from "../../test/dialog";
import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import { providerStatus } from "../../test/provider";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

import { ProviderIcon } from "./ProviderIcon";
import { providerBrand, providerBrands } from "./providerBrands";

stubDialogMethods();

afterEach(() => { window.history.replaceState(null, "", "/"); });

it("品牌图标只读取已分发的本地静态资源且无未映射孤立文件", () => {
  const dir = resolve(import.meta.dirname, "../../../public/brands");
  const mappedFiles = new Set(providerBrands.values());
  const diskFiles = readdirSync(dir).filter(name => name !== "NOTICE.txt").sort();
  expect(diskFiles.filter(name => !mappedFiles.has(name))).toEqual([]);
  for (const file of mappedFiles) {
    expect(file).toMatch(/^[a-z0-9-]+\.(svg|png)$/);
    const bytes = readFileSync(resolve(dir, file));
    if (file.endsWith(".png")) {
      expect(bytes.subarray(1, 4).toString()).toBe("PNG");
    } else {
      const svg = bytes.toString();
      expect(svg).toContain("<svg");
      expect(svg).not.toMatch(/<(script|foreignObject)|\son\w+=|href="(?!#|data:image\/png;)/i);
    }
  }
});

it("支持 Agent 与模型厂商标识映射，未知标识与图片失败保留类别图标", () => {
  expect(providerBrand("agent:vscodium")).toBe("vscode.svg");
  expect(providerBrand("vendor:deepseek")).toBe("deepseek-color.svg");
  expect(providerBrand("vendor:OpenRouter")).toBe("openrouter.svg");
  const icon = (identity: string) => <ProviderIcon identity={identity} fallback="terminal" />;
  const { container, rerender } = render(icon("agent:claude"));
  const image = container.querySelector("img")!;
  expect(image).toHaveAttribute("src", "/brands/claudecode-color.svg");
  fireEvent.error(image);
  expect(container.querySelector("svg")).toBeTruthy();
  rerender(icon("agent:codex"));
  expect(container.querySelector("img")).toHaveAttribute("src", "/brands/codex-color.svg");
  rerender(icon("vendor:ollama"));
  expect(container.querySelector("img")).toHaveAttribute("src", "/brands/ollama.svg");
  rerender(icon("agent:unknown"));
  expect(container.querySelector("img")).toBeNull();
  expect(container.querySelector("svg")).toBeTruthy();
});

it.each([["ChatGPT", "codex", "Codex", "codex-color"], ["Anthropic", "claude", "Claude Code", "claudecode-color"]])(
  "按 %s 找到对应服务商，列表与详情图标一致", async (term, id, name, file) => {
    const request = async (path: string) => path === "/api/v1/providers"
      ? [{ ...providerStatus, id, display_name: name, search_aliases: [term.toLowerCase()] }, providerStatus] : [];
    render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
    fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
    fireEvent.change(await screen.findByRole("searchbox"), { target: { value: term } });
    const row = await screen.findByRole("button", { name: new RegExp("^" + name) });
    expect(screen.queryByText("本机助手")).toBeNull();
    expect(row.querySelector("img")).toHaveAttribute("src", `/brands/${file}.svg`);
    fireEvent.click(row);
    expect(screen.getByRole("heading", { name }).querySelector("img")).toHaveAttribute("src", `/brands/${file}.svg`);
  },
);
