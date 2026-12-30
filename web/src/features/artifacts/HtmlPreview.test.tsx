import { Blob as TestBlob } from "node:buffer";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import HtmlPreview from "./HtmlPreview";
import { loadHtmlBundle } from "./htmlBundle";
import type { PreviewSource } from "./preview";

const html = "<button>审阅网页</button>";
const app = `import {step} from "../step.js"; const data = await import("./数据.js"); const url = new URL('notice.json',import.meta.url);`;
const size = (text: string) => new TextEncoder().encode(text).length;
function fixture(id: string, version: number): PreviewSource {
  return {
    version: {
      id, version, artifact_id: "site", project_id: "p", channel_id: "chat", run_id: "run", member_id: "a",
      source: "project", path: "site/index.html", created_at: "2026-01-01T06:00:00Z", size: size(html),
      resources: [
        { path: "site/js/app.js", size: size(app) },
        { path: "site/step.js", size: 1 },
      ],
    },
    url: "/" + id,
    resourceURL: path => "/" + id + "?resource=" + path,
  };
}

function mockAssets() {
  vi.stubGlobal("Blob", TestBlob);
  const get = vi.fn(async (url: string) => ({
    ok: true,
    blob: async () => new TestBlob([url.endsWith("app.js") ? app : url.endsWith("step.js") ? "1" : html]),
  }));
  vi.stubGlobal("fetch", get);
  return get;
}

afterEach(() => vi.unstubAllGlobals());

it("版本内解析模块、动态导入与模块相对路径，未留存或越界资源不发请求", async () => {
  const get = mockAssets();
  const source = fixture("v1", 1);
  source.version.resources?.push(
    { path: "../other/config.json", size: 0 },
    { path: "site/lost.js", size: 0, unavailable: "未留存" },
  );
  const bundle = await loadHtmlBundle(source, new AbortController().signal);
  expect(get.mock.calls.map(([url]) => url)).toEqual(["/v1", "/v1?resource=site/js/app.js", "/v1?resource=site/step.js"]);
  expect(bundle.incomplete).toBe(true);
  expect(bundle.base).toBe("https://snapshot.invalid/site/index.html");
  const module = bundle.assets.find(asset => asset.url.endsWith("app.js"));
  const text = await module?.file.text();
  expect(text).toContain('from "https://snapshot.invalid/site/step.js"');
  expect(text).toContain('import("https://snapshot.invalid/site/js/%E6%95%B0%E6%8D%AE.js")');
  expect(text).toContain('https://snapshot.invalid/site/js/app.js');
  expect(bundle.source).toBe(html);
});

it("两版页面保留不同沙箱，切换到批注时不重载或接受伪造的窗口消息", async () => {
  const get = mockAssets();
  const onAnnotate = vi.fn();
  render(<HtmlPreview {...fixture("v2", 2)} compare={fixture("v1", 1)} onAnnotate={onAnnotate} />);
  const current = await screen.findByTitle("网页预览 · 第 2 版");
  const previous = await screen.findByTitle("网页预览 · 第 1 版");
  expect(previous).not.toBe(current);
  for (const frame of [previous, current]) {
    expect(frame).toHaveAttribute("sandbox", "allow-scripts");
    expect(frame).toHaveAttribute("referrerpolicy", "no-referrer");
    expect(frame.getAttribute("srcdoc")).not.toContain(html);
  }
  fireEvent.click(screen.getByRole("button", { name: "选元素" }));
  window.dispatchEvent(new MessageEvent("message", { data: { type: "anchor", anchor: { kind: "element", label: "伪造" } } }));
  expect(onAnnotate).not.toHaveBeenCalled();
  expect(get).toHaveBeenCalledTimes(6);
  expect(screen.getByTitle("网页预览 · 第 2 版")).toBe(current);
});

it("大页面不会预取依赖或启动脚本，正文大小有误时拒绝运行", async () => {
  const get = mockAssets();
  const source = fixture("unknown", 3);
  source.version.size = 5 << 20;
  render(<HtmlPreview {...source} onAnnotate={vi.fn()} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("超过 4 MiB，请下载原文件查看");
  expect(get).not.toHaveBeenCalled();
  const damaged = fixture("broken", 4);
  damaged.version.size++;
  await expect(loadHtmlBundle(damaged, new AbortController().signal)).rejects.toThrow("网页内容与留存记录不符");
  expect(get).toHaveBeenCalledTimes(1);
});
