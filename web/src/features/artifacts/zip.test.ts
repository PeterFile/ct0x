import { officeZip } from "../../test/officeZip";
import { describe, expect, it } from "vitest";
import { OfficeZip } from "./zip";

function zip({ name = "word/document.xml", method = 8, flags = 0, size = 9, crc = 0xcbf43926, copies = 1 } = {}) {
  const data = officeZip({ [name]: "123456789" }, method === 8);
  const view = new DataView(data.buffer);
  const directory = view.getUint32(data.length - 6, true);
  view.setUint16(6, flags, true);
  view.setUint16(directory + 8, flags, true);
  view.setUint32(14, crc, true);
  view.setUint32(directory + 16, crc, true);
  view.setUint32(22, size, true);
  view.setUint32(directory + 24, size, true);
  if (copies === 1) return data;
  const end = data.slice(-22);
  const header = data.slice(directory, -22);
  const footer = new DataView(end.buffer);
  footer.setUint16(8, 2, true);
  footer.setUint16(10, 2, true);
  footer.setUint32(12, 2 * header.length, true);
  return new Uint8Array([...data.slice(0, -22), ...header, ...end]);
}

describe("Office 文档压缩内容", () => {
  it.each([0, 8])("仅按指定名称解压并核对字节，压缩方式 %i", async method => {
    const pkg = new OfficeZip(zip({ method }));
    expect(pkg.paths).toEqual(["word/document.xml"]);
    expect(pkg.has("word/document.xml")).toBe(true);
    expect(await pkg.text("word/document.xml")).toBe("123456789");
    await expect(pkg.read("missing")).rejects.toThrow("缺少");
  });

  it("不接收加密、截断、重复或越界的条目", () => {
    for (const name of ["../", "/absolute", "word//bad", "a/../b", "a\\b", "a\0b"]) {
      expect(() => new OfficeZip(zip({ name }))).toThrow("损坏");
    }
    expect(() => new OfficeZip(zip({ flags: 1 }))).toThrow("加密");
    expect(() => new OfficeZip(zip().subarray(0, -1))).toThrow("损坏");
    expect(() => new OfficeZip(zip({ copies: 2 }))).toThrow("损坏");
  });

  it("拒绝超限、伪造长度和校验失败，不传递部分内容", async () => {
    expect(() => new OfficeZip(zip({ size: 100 << 20 }))).toThrow("安全预览");
    await expect(new OfficeZip(zip()).read("word/document.xml", 8)).rejects.toThrow("安全预览");
    for (const data of [zip({ size: 8 }), zip({ size: 10 }), zip({ crc: 0 })]) {
      await expect(new OfficeZip(data).read("word/document.xml")).rejects.toThrow("损坏");
    }
  });

  it("读取大文件可在校验途中取消", async () => {
    const run = new AbortController();
    const source = new Uint8Array(2 << 20);
    source[source.length - 1] = 71;
    const pkg = new OfficeZip(officeZip({ "ppt/media/image1.png": source }), run.signal);
    const reading = pkg.read("ppt/media/image1.png");
    run.abort();
    await expect(reading).rejects.toMatchObject({ name: "AbortError" });
  });

  it("取消预览后中止后续读取", async () => {
    const run = new AbortController();
    const pkg = new OfficeZip(zip(), run.signal);
    run.abort();
    await expect(pkg.read("word/document.xml")).rejects.toMatchObject({ name: "AbortError" });
  });
});
