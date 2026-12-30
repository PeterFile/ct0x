import type { Anchor } from "./preview";
import type { OfficeBlock, OfficeDocument, OfficePage } from "./officeDocument";

export function pageBlocks(page: OfficePage) {
  return page.notes ? [...page.blocks, page.notes] : page.blocks;
}

export function slideTitle(doc: OfficeDocument, page: OfficePage) {
  return page.title && page.title.length <= 256 && doc.pages.filter(p => p.title === page.title).length === 1 ? page.title : undefined;
}

export function selectionAnchor(area: HTMLElement, page: number, label: string): Anchor | undefined {
  const selected = window.getSelection();
  if (!selected || selected.isCollapsed || selected.rangeCount !== 1) return;
  const range = selected.getRangeAt(0);
  if (!area.contains(range.commonAncestorContainer)) return;
  const blocks = Array.from(area.querySelectorAll<HTMLElement>("[data-office-block]"));
  const parts = blocks.filter(block => range.intersectsNode(block));
  if (!parts.length) return;
  const text = blocks.map(el => el.textContent).join("");
  function offset(end: boolean) {
    const node = end ? range.endContainer : range.startContainer;
    const pos = end ? range.endOffset : range.startOffset;
    let sum = 0;
    for (const block of blocks) {
      if (block.contains(node)) {
        const partial = document.createRange();
        partial.selectNodeContents(block);
        partial.setEnd(node, pos);
        return sum + partial.toString().length;
      }
      if (!end && block === parts[0]) break;
      sum += block.textContent?.length ?? 0;
      if (end && block === parts.at(-1)) break;
    }
    return sum;
  }
  const start = offset(false), end = offset(true);
  const quote = text.slice(start, end);
  if (!quote.trim()) return;
  return {
    kind: "text", label: `${label} · ${parts[0].dataset.officeName} · ${quote.slice(0, 40)}`,
    target: parts[0].dataset.officeBlock, start, end, page, quote: quote.slice(0, 1024),
    before: text.slice(Math.max(0, start - 48), start), after: text.slice(end, end + 48),
  };
}

type Location = { page: number; anchor: Anchor };

function containingBlock(blocks: OfficeBlock[], start: number, end: number) {
  let offset = 0;
  for (const block of blocks) {
    if (offset + block.text.length <= start) {
      offset += block.text.length;
      continue;
    }
    for (const paragraph of block.rows?.flat(2) ?? block.paragraphs) {
      offset += paragraph.runs.reduce((length, run) => length + run.text.length, 0);
      if (offset > start) return offset >= end ? block : undefined;
    }
  }
}

export function locateOffice(doc: OfficeDocument, anchor: Anchor, original: boolean): Location | undefined {
  if (original && anchor.page && doc.pages[anchor.page - 1]) return { page: anchor.page, anchor };
  if (anchor.kind === "region" || anchor.kind === "file") return;
  if (anchor.kind === "slide") {
    if (!anchor.fingerprint) return;
    const pages = doc.pages.filter(p => p.title === anchor.fingerprint);
    if (pages.length === 1) return { page: doc.pages.indexOf(pages[0]) + 1, anchor };
    return;
  }
  const quote = anchor.quote;
  if (anchor.fingerprint === "ambiguous" || !quote || (anchor.end ?? 0) - (anchor.start ?? 0) > quote.length) return;
  let hit: Location | undefined;
  for (const [index, page] of doc.pages.entries()) {
    const blocks = pageBlocks(page);
    const pageNumber = index + 1;
    if (anchor.kind === "text") {
      const text = blocks.map(b => b.text).join("");
      const start = text.indexOf(quote);
      if (start < 0) continue;
      if (hit || text.includes(quote, start + 1)) return;
      const end = start + quote.length;
      const block = containingBlock(blocks, start, end);
      if (!block || (block.id === "notes") !== (anchor.target === "notes")) return;
      if (quote.trim().length < 4 && (!anchor.before && !anchor.after ||
          !text.slice(0, start).endsWith(anchor.before ?? "") || !text.slice(end).startsWith(anchor.after ?? ""))) return;
      hit = { page: pageNumber, anchor: { ...anchor, target: block.id, start, end } };
    } else {
      for (const block of blocks) {
        if (block.text !== quote) continue;
        if (hit || block.paragraphs.length !== 1 || block.paragraphs[0].runs.some(r => r.image) ||
            (block.id === "notes") !== (anchor.target === "notes")) return;
        hit = { page: pageNumber, anchor: { ...anchor, target: block.id } };
      }
    }
  }
  return hit;
}

export function checkedAnchor(doc: OfficeDocument, anchor: Anchor): Anchor {
  if (anchor.kind !== "text" && anchor.kind !== "paragraph" && anchor.kind !== "element") return anchor;
  const unique = locateOffice(doc, anchor, false);
  if (!unique || unique.page !== anchor.page) return { ...anchor, fingerprint: "ambiguous" };
  return anchor;
}

export function blockAnchor(block: OfficeBlock, page: number, label: string, slides: boolean): Anchor {
  return {
    kind: slides || block.rows || !block.text ? "element" : "paragraph",
    label: `${label} · ${block.label}${block.text ? " · " + block.text.slice(0, 40) : ""}`,
    target: block.id, page, quote: block.text.length <= 1024 ? block.text || undefined : undefined,
  };
}
