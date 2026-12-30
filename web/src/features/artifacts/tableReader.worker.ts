import { readDelimited, readWorkbook } from "./tableRead";
import type { TextOptions } from "./tableModel";

self.onmessage = async ({ data }: MessageEvent<{ url: string; path: string; options: TextOptions }>) => {
  try {
    const response = await fetch(data.url, { mode: "same-origin", redirect: "error" });
    if (!response.ok) throw new Error("无法读取这个版本的表格");
    const bytes = new Uint8Array(await response.arrayBuffer());
    if (bytes.length > 64 << 20) throw new Error("表格超过 64 MiB，无法在线预览");
    const book = /\.xls[xm]$/i.test(data.path)
      ? await readWorkbook(bytes)
      : readDelimited(bytes, /\.tsv$/i.test(data.path), data.options);
    self.postMessage({ book });
  } catch (error) {
    const message = error instanceof Error && /^[\u4e00-\u9fa5]/.test(error.message) ? error.message : "表格已损坏或无法读取";
    self.postMessage({ error: message });
  }
};
