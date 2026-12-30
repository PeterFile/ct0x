const mib = 1 << 20;
const damaged = "文档已损坏或采用了不支持的压缩格式";
const oversized = "文档解压后超出安全预览范围";
const crcTable = Uint32Array.from({ length: 256 }, (_, i) => {
  for (let bit = 0; bit < 8; bit++) i = (i >>> 1) ^ ((i & 1) ? 0xedb88320 : 0);
  return i;
});

type Entry = { start: number; compressed: number; size: number; crc: number; method: number };

function decode(data: Uint8Array) {
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(data);
  } catch {
    throw new Error("文档内容不是有效的 UTF-8 文本");
  }
}

export class OfficeZip {
  private readonly entries = new Map<string, Entry>();
  private remaining = 96 * mib;

  constructor(private readonly bytes: Uint8Array, private readonly signal?: AbortSignal) {
    signal?.throwIfAborted();
    if (bytes.length > 64 * mib) throw new Error("文档超过 64 MiB，无法在线预览");
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.length);
    const u16 = (pos: number) => view.getUint16(pos, true);
    const u32 = (pos: number) => view.getUint32(pos, true);
    let end = bytes.length - 22;
    const lower = Math.max(0, end - 65535);
    while (end >= lower && (u32(end) !== 0x06054b50 || end + 22 + u16(end + 20) !== bytes.length)) end--;
    if (end < lower || u32(end + 4) || u16(end + 8) !== u16(end + 10)) throw new Error(damaged);
    const count = u16(end + 10);
    const start = u32(end + 16);
    if (start + u32(end + 12) !== end) throw new Error(damaged);
    if (count > 8192 || end - start > 8 * mib) throw new Error(oversized);
    let pos = start;
    let total = 0;
    for (let i = 0; i < count; i++) {
      if (pos + 46 > end || u32(pos) !== 0x02014b50 || u16(pos + 34)) throw new Error(damaged);
      const flags = u16(pos + 8);
      const method = u16(pos + 10);
      const crc = u32(pos + 16);
      const compressed = u32(pos + 20);
      const size = u32(pos + 24);
      const length = u16(pos + 28);
      const local = u32(pos + 42);
      if (flags & 1) throw new Error("无法预览加密文档");
      if ((method !== 0 && method !== 8) || local + 30 > start || u32(local) !== 0x04034b50 ||
          u16(local + 6) !== flags || u16(local + 8) !== method || u16(local + 26) !== length ||
          (!(flags & 8) && (u32(local + 14) !== crc || u32(local + 18) !== compressed || u32(local + 22) !== size))) {
        throw new Error(damaged);
      }
      const data = local + 30 + length + u16(local + 28);
      total += size;
      if (total > 96 * mib || length > 2048) throw new Error(oversized);
      if (data + compressed > start || (method === 0 && compressed !== size) || pos + 46 + length > end) throw new Error(damaged);
      const name = decode(bytes.subarray(pos + 46, pos + 46 + length));
      if (!name || /[\\\0]|^\/|\/\/|(^|\/)\.{1,2}(\/|$)/.test(name) || this.entries.has(name) ||
          decode(bytes.subarray(local + 30, local + 30 + length)) !== name) throw new Error(damaged);
      this.entries.set(name, { start: data, compressed, size, crc, method });
      pos += 46 + length + u16(pos + 30) + u16(pos + 32);
    }
    if (pos !== end) throw new Error(damaged);
  }

  get paths() {
    return [...this.entries.keys()];
  }

  has(name: string) {
    return this.entries.has(name);
  }

  async text(name: string, maxBytes?: number) {
    return decode(await this.read(name, maxBytes));
  }

  async read(name: string, maxBytes = 32 * mib): Promise<Uint8Array<ArrayBuffer>> {
    this.signal?.throwIfAborted();
    const entry = this.entries.get(name);
    if (!entry) throw new Error("文档缺少必要的内容");
    const { start, compressed, size, crc, method } = entry;
    this.remaining -= size;
    if (size > maxBytes || this.remaining < 0) throw new Error(oversized);
    const output = new Uint8Array(size);
    if (method === 0) {
      output.set(this.bytes.subarray(start, start + size));
    } else {
      let inflater: DecompressionStream;
      try {
        inflater = new DecompressionStream("deflate-raw");
      } catch {
        throw new Error("当前浏览器不支持文档解压，请更新浏览器");
      }
      let cursor = start;
      const data = new ReadableStream<Uint8Array<ArrayBuffer>>({
        pull: controller => {
          const next = Math.min(start + compressed, cursor + 8192);
          if (cursor < next) controller.enqueue(new Uint8Array(this.bytes.subarray(cursor, next)));
          if (next === start + compressed) controller.close();
          cursor = next;
        },
      });
      const reader = data.pipeThrough(inflater, { signal: this.signal }).getReader();
      let offset = 0;
      try {
        while (true) {
          const { done, value } = await reader.read();
          if (done) break;
          if (value.length > size - offset) throw new Error(damaged);
          output.set(value, offset);
          offset += value.length;
        }
        if (offset !== size) throw new Error(damaged);
      } catch {
        await reader.cancel().catch(() => undefined);
        this.signal?.throwIfAborted();
        throw new Error(damaged);
      }
    }
    let sum = -1;
    for (let offset = 0; offset < output.length;) {
      const end = Math.min(offset + mib, output.length);
      for (; offset < end; offset++) sum = (sum >>> 8) ^ crcTable[(sum ^ output[offset]) & 255];
      if (offset < output.length) {
        await new Promise(resolve => setTimeout(resolve, 0));
        this.signal?.throwIfAborted();
      }
    }
    if ((~sum >>> 0) !== crc) throw new Error(damaged);
    return output;
  }
}
