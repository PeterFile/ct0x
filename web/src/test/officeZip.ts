import { crc32, deflateRawSync } from "node:zlib";

export function officeZip(files: Record<string, string | Uint8Array>, deflate = false): Uint8Array<ArrayBuffer> {
  const records: Uint8Array[] = [], headers: Buffer[] = [];
  let offset = 0;
  for (const [name, value] of Object.entries(files)) {
    const path = Buffer.from(name);
    const source = typeof value === "string" ? Buffer.from(value) : value;
    const data = deflate ? deflateRawSync(source) : source;
    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50);
    local.writeUInt16LE(deflate ? 8 : 0, 8);
    local.writeUInt32LE(crc32(source), 14);
    local.writeUInt32LE(data.length, 18);
    local.writeUInt32LE(source.length, 22);
    local.writeUInt16LE(path.length, 26);
    const entry = Buffer.alloc(46);
    entry.writeUInt32LE(0x02014b50);
    local.copy(entry, 8, 6, 28);
    entry.writeUInt32LE(offset, 42);
    records.push(local, path, data);
    headers.push(entry, path);
    offset += local.length + path.length + data.length;
  }
  const directory = Buffer.concat(headers);
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50);
  end.writeUInt16LE(headers.length / 2, 8);
  end.writeUInt16LE(headers.length / 2, 10);
  end.writeUInt32LE(directory.length, 12);
  end.writeUInt32LE(offset, 16);
  return new Uint8Array(Buffer.concat([...records, directory, end]));
}
