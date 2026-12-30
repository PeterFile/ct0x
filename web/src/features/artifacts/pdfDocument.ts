import { getDocument, GlobalWorkerOptions } from "pdfjs-dist";
import worker from "pdfjs-dist/build/pdf.worker.min.mjs?url";
export { TextLayer } from "pdfjs-dist";

GlobalWorkerOptions.workerSrc = worker;
const resources = import.meta.glob<string>([
  "/node_modules/pdfjs-dist/cmaps/*.bcmap",
  "/node_modules/pdfjs-dist/standard_fonts/*.{ttf,pfb}",
  "/node_modules/pdfjs-dist/wasm/*.wasm",
], { eager: true, query: "?url&no-inline", import: "default" });

class PdfResources {
  async fetch({ filename, kind }: { filename: string; kind: string }) {
    const directory = kind === "cMapUrl" ? "cmaps" : kind === "standardFontDataUrl" ? "standard_fonts" : "wasm";
    const path = `/node_modules/pdfjs-dist/${directory}/${filename}`;
    if (!Object.hasOwn(resources, path)) throw Error("文档引用了未知的解码资源");
    const response = await fetch(resources[path], { mode: "same-origin", redirect: "error" });
    if (!response.ok) throw Error("无法读取本地解码资源");
    return new Uint8Array(await response.arrayBuffer());
  }
}

export function loadPdf(url: string) {
  return getDocument({
    url, disableAutoFetch: true, disableStream: true, rangeChunkSize: 65536,
    isEvalSupported: false, enableXfa: false, stopAtErrors: true, useWorkerFetch: false,
    BinaryDataFactory: PdfResources, maxImageSize: 32_000_000, canvasMaxAreaInBytes: 32 << 20,
  });
}
