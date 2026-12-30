import { parse } from "es-module-lexer/js";
import type { PreviewSource } from "./preview";

const virtualRoot = "https://snapshot.invalid/";
const maxPage = 4 << 20;
const maxBundle = 48 << 20;
const mediaTypes: Record<string, string> = {
  js: "text/javascript", mjs: "text/javascript", css: "text/css", json: "application/json",
  txt: "text/plain", csv: "text/csv", xml: "application/xml", svg: "image/svg+xml",
  png: "image/png", gif: "image/gif", webp: "image/webp", avif: "image/avif",
  jpg: "image/jpeg", jpeg: "image/jpeg", ico: "image/x-icon", bmp: "image/bmp",
  ttf: "font/ttf", otf: "font/otf", woff: "font/woff", woff2: "font/woff2",
  mp4: "video/mp4", webm: "video/webm", mp3: "audio/mpeg", wav: "audio/wav", ogg: "audio/ogg",
};

export type HtmlBundle = {
  source: string;
  base: string;
  assets: { url: string; file: Blob }[];
  incomplete: boolean;
};

function virtualURL(path: string) {
  return virtualRoot + path.split("/").map(encodeURIComponent).join("/");
}

function rebaseModule(source: string, url: string) {
  const [imports] = parse(source);
  let offset = 0;
  const output: string[] = [];
  for (const { n, s, e, d } of imports) {
    if (d === -2) {
      output.push(source.slice(offset, s), "({url:" + JSON.stringify(url) + "})");
    } else if (n && /^(?:\.{1,2})?\//.test(n)) {
      const name = new URL(n, url).href;
      output.push(source.slice(offset, s), d === -1 ? name.replaceAll("'", "%27") : JSON.stringify(name));
    } else {
      continue;
    }
    offset = e;
  }
  output.push(source.slice(offset));
  return output.join("");
}

async function read(url: string, size: number, signal: AbortSignal) {
  const result = await fetch(url, { signal, mode: "same-origin", redirect: "error", cache: "no-store" });
  if (!result.ok) throw new Error("无法读取这个版本的网页，请检查访问权限和留存记录。");
  const data = await result.blob();
  if (data.size !== size) throw new Error("网页内容与留存记录不符。");
  return data;
}

export async function loadHtmlBundle({ version, url, resourceURL }: PreviewSource, signal: AbortSignal): Promise<HtmlBundle> {
  if (version.size > maxPage) throw new Error("网页源码超过 4 MiB，请切换到源码查看。");
  const files = version.resources ?? [];
  if (files.length > 256 || files.reduce((sum, file) => sum + file.size, version.size) > maxBundle) {
    throw new Error("网页依赖超过 256 个或总体积超过 48 MiB，请切换到源码查看。");
  }
  const html = await read(url, version.size, signal);
  const result: HtmlBundle = { source: await html.text(), base: virtualURL(version.path), assets: [], incomplete: false };
  for (let start = 0; start < files.length; start += 6) {
    signal.throwIfAborted();
    await Promise.all(files.slice(start, start + 6).map(async item => {
      if (item.unavailable || item.path.includes("\\") || item.path.split("/").some(p => !p || p === "." || p === "..")) {
        result.incomplete = true;
        return;
      }
      const path = virtualURL(item.path);
      const type = mediaTypes[item.path.split(".").pop()!.toLowerCase()] ?? "application/octet-stream";
      try {
        const blob = await read(resourceURL(item.path), item.size, signal);
        const file = type === "text/javascript"
          ? new Blob([rebaseModule(await blob.text(), path)], { type })
          : blob.slice(0, blob.size, type);
        result.assets.push({ url: path, file });
      } catch {
        signal.throwIfAborted();
        result.incomplete = true;
      }
    }));
  }
  return result;
}
