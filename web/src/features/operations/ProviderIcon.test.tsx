import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";
import { ProviderIcon } from "./ProviderIcon";
import { providerBrands } from "./providerBrands";

it("品牌图标只读取已分发的本地静态资源", () => {
  for (const file of new Set(providerBrands.values())) {
    expect(file).toMatch(/^[a-z0-9-]+\.(svg|png)$/);
    const bytes = readFileSync(resolve(import.meta.dirname, "../../../public/brands", file));
    if (file.endsWith(".png")) {
      expect(bytes.subarray(1, 4).toString()).toBe("PNG");
    } else {
      const svg = bytes.toString();
      expect(svg).toContain("<svg");
      expect(svg).not.toMatch(/<(script|foreignObject)|\son\w+=|href="(?!#|data:image\/png;)/i);
    }
  }
});

it("区分厂商和命令行产品，未知标识与图片失败保留类别图标", () => {
  const icon = (identity: string) => <ProviderIcon identity={identity} fallback="terminal" />;
  const { container, rerender } = render(icon("agent:claude"));
  const image = container.querySelector("img")!;
  expect(image).toHaveAttribute("src", "/brands/claudecode-color.svg");
  fireEvent.error(image);
  expect(container.querySelector("svg")).toBeTruthy();
  rerender(icon("directory:claude"));
  expect(container.querySelector("img")).toHaveAttribute("src", "/brands/claude-color.svg");
  rerender(icon("agent:unknown"));
  expect(container.querySelector("img")).toBeNull();
  expect(container.querySelector("svg")).toBeTruthy();
});

it.each([["ChatGPT", "openai", "OpenAI", "openai"], ["Claude", "anthropic", "Anthropic", "claude-color"]])(
  "按 %s 找到对应厂商，列表与详情图标一致", async (term, id, name, file) => {
    const request = async (path: string) => path.endsWith("/directory")
      ? [{ id, name, kind: "vendor" }, { id: "other", name: "其他", kind: "vendor" }] : [];
    render(<OperationsPanel section="providers" revision={0} members={[]} request={request as ApiRequest} />);
    fireEvent.change(await screen.findByRole("searchbox"), { target: { value: term } });
    const row = await screen.findByRole("button", { name: new RegExp("^" + name) });
    expect(screen.queryByText("其他")).toBeNull();
    expect(row.querySelector("img")).toHaveAttribute("src", `/brands/${file}.svg`);
    fireEvent.click(row);
    expect(screen.getByRole("heading", { name }).querySelector("img")).toHaveAttribute("src", `/brands/${file}.svg`);
  },
);
