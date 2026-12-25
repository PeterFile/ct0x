import type { DiffPreview, DiffPreviewLine } from "../../api/types";

const hunkHeader = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/;

export function extractDiffPreview(patch: string | undefined, maxLines = 6): DiffPreview | undefined {
  if (!patch) return undefined;
  const rawLines = patch.replace(/\r\n?/g, "\n").split("\n");
  const hunks: DiffPreviewLine[][] = [];
  let current: DiffPreviewLine[] | null = null;
  let oldLine = 0;
  let newLine = 0;

  for (const raw of rawLines) {
    const match = hunkHeader.exec(raw);
    if (match) {
      oldLine = Number.parseInt(match[1], 10);
      newLine = Number.parseInt(match[2], 10);
      current = [];
      hunks.push(current);
      continue;
    }
    if (!current || !raw) continue;
    if (raw.startsWith("\\ ")) continue;
    const prefix = raw[0];
    const text = raw.slice(1);
    if (prefix === "+") {
      current.push({ kind: "add", new_line: newLine++, text });
    } else if (prefix === "-") {
      current.push({ kind: "del", old_line: oldLine++, text });
    } else if (prefix === " ") {
      current.push({ kind: "context", old_line: oldLine++, new_line: newLine++, text });
    }
  }

  for (let h = hunks.length - 1; h >= 0; h--) {
    const lines = hunks[h];
    let lastChanged = -1;
    for (let i = lines.length - 1; i >= 0; i--) {
      if (lines[i].kind !== "context") {
        lastChanged = i;
        break;
      }
    }
    if (lastChanged < 0) continue;

    let firstChanged = lastChanged;
    while (firstChanged > 0 && lines[firstChanged - 1].kind !== "context") {
      firstChanged--;
    }

    let start = Math.max(0, firstChanged - 1);
    let end = lastChanged + 1;
    if (end < lines.length && end - start < maxLines) {
      end = Math.min(lines.length, end + 1);
    }
    let truncated = false;
    if (end - start > maxLines) {
      start = end - maxLines;
      truncated = true;
    }
    const slice = lines.slice(start, end);
    const first = slice[0];
    const startLine = first?.new_line ?? first?.old_line ?? 1;
    return { start_line: startLine, lines: slice, truncated };
  }
  return undefined;
}
