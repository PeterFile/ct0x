import { OfficeZip } from "./zip";

export type OfficeRun = {
  text: string;
  bold?: boolean;
  italic?: boolean;
  underline?: boolean;
  size?: number;
  color?: string;
  image?: { path?: string; alt: string; width?: number };
};

type Paragraph = {
  runs: OfficeRun[];
  heading?: number;
  marker?: string;
  align?: "center" | "right" | "justify";
};

export type OfficeBlock = {
  id: string;
  label: string;
  text: string;
  paragraphs: Paragraph[];
  rows?: Paragraph[][][];
  box?: { left: number; top: number; width: number; height: number; fill?: string; ellipse?: boolean };
};

export type OfficePage = {
  blocks: OfficeBlock[];
  notes?: OfficeBlock;
  title: string;
  layout?: { width: number; height: number; background?: string };
};

export type OfficeDocument = {
  slides: boolean;
  pages: OfficePage[];
  images: Map<string, Blob>;
  paper?: { width: number; padding: string };
  incomplete: boolean;
};

const invalid = "无法读取文档结构，请核对文件格式或完整性";
const complex = "文档结构过于复杂，无法安全预览";
const mib = 1 << 20;
const all = (node: Element, name: string) => Array.from(node.getElementsByTagNameNS("*", name));
const first = (node: Element | undefined, name: string) => node?.getElementsByTagNameNS("*", name)[0];
const children = (node: Element, name: string) => Array.from(node.children).filter(child => child.localName === name);
const attr = (node: Element | undefined, name: string) => Array.from(node?.attributes ?? []).find(a => a.localName === name)?.value;
const relation = (node: Element, name: string) => Array.from(node.attributes).find(a => a.localName === name && a.namespaceURI?.endsWith("/relationships"))?.value;
const value = (node: Element | undefined, key: string) => attr(first(node, key), "val");

function color(raw?: string) {
  return raw && /^[0-9a-f]{6}$/i.test(raw) ? "#" + raw : undefined;
}

function internalPath(source: string, target: string) {
  if (!target || /[\\:#?%\0]|\/\//.test(target)) return;
  const parts = target.startsWith("/") ? [] : source.split("/").slice(0, -1);
  for (const part of target.split("/")) {
    if (part === "..") {
      if (!parts.pop()) return;
    } else if (part && part !== ".") parts.push(part);
  }
  return parts.join("/");
}

function raster(data: Uint8Array<ArrayBuffer>) {
  const view = new DataView(data.buffer);
  if (data.length >= 24 && view.getUint32(0) === 0x89504e47 && view.getUint32(4) === 0x0d0a1a0a && view.getUint32(12) === 0x49484452) {
    return { type: "image/png", pixels: view.getUint32(16) * view.getUint32(20) };
  }
  if (data[0] !== 255 || data[1] !== 216) return;
  let at = 2;
  while (at + 9 <= data.length && data[at] === 255) {
    const marker = data[at + 1];
    if (marker >= 192 && marker <= 195) return { type: "image/jpeg", pixels: view.getUint16(at + 5) * view.getUint16(at + 7) };
    const length = view.getUint16(at + 2);
    if (length < 2) return;
    at += length + 2;
  }
}

class Package {
  readonly images = new Map<string, Blob>();
  readonly styles = new Map<string, Element>();
  incomplete = false;
  private nodes = 120000;
  private pixels = 48e6;
  private readonly attempted = new Set<string>();

  constructor(private zip: OfficeZip) {}

  async xml(path: string) {
    const source = await this.zip.text(path, 6 * mib);
    if (/<!DOCTYPE|<!ENTITY|<\?xml-stylesheet/i.test(source)) throw new Error(invalid);
    for (let i = source.indexOf("<"); i >= 0; i = source.indexOf("<", i + 1)) {
      if (--this.nodes < 0) throw new Error(complex);
    }
    const root = new DOMParser().parseFromString(source, "application/xml").documentElement;
    if (!root || root.localName === "parsererror" || first(root, "parsererror")) throw new Error(invalid);
    for (const entry of root.getElementsByTagName("*")) {
      if (entry.attributes.length > 128 || (entry.localName === "t" && entry.childElementCount)) throw new Error(complex);
      let depth = 0;
      for (let p = entry.parentElement; p; p = p.parentElement) if (++depth > 48) throw new Error(complex);
    }
    return root;
  }

  async wordStyles() {
    if (!this.zip.has("word/styles.xml")) return;
    for (const style of all(await this.xml("word/styles.xml"), "style")) {
      const id = attr(style, "styleId");
      if (id && attr(style, "type") === "paragraph") this.styles.set(id, style);
    }
  }

  async relationships(path: string) {
    const file = path.replace(/([^/]+)$/, "_rels/$1.rels");
    const links = new Map<string, string>();
    if (!this.zip.has(file)) return links;
    for (const item of all(await this.xml(file), "Relationship")) {
      if (attr(item, "TargetMode") === "External") continue;
      const id = attr(item, "Id");
      const target = internalPath(path, attr(item, "Target") ?? "");
      if (!id || !target || !this.zip.has(target)) continue;
      if (links.has(id)) throw new Error(invalid);
      links.set(id, target);
    }
    return links;
  }

  async image(path?: string) {
    if (!path || this.attempted.has(path)) return;
    this.attempted.add(path);
    if (this.attempted.size > 512) throw new Error(complex);
    const data = await this.zip.read(path, 16 * mib);
    const image = raster(data);
    if (!image?.pixels || image.pixels > 20e6 || (this.pixels -= image.pixels) < 0) return;
    this.images.set(path, new Blob([data], { type: image.type }));
  }
}

function paragraph(node: Element, links: Map<string, string>, ordinal: number, slides: boolean, styles?: Map<string, Element>): Paragraph {
  const props = first(node, "pPr");
  const code = value(props, "pStyle") ?? "";
  const reference = styles?.get(code);
  const style = value(reference, "name") ?? code;
  const heading = /^title$/i.test(style) ? 1 : Number(/^(?:heading|标题)\s*([1-6])/i.exec(style)?.[1]) || undefined;
  const alignment = value(props, "jc") ?? value(reference, "jc") ?? attr(props, "algn");
  const align = alignment === "center" || alignment === "ctr" ? "center" :
    alignment === "right" || alignment === "r" ? "right" :
    alignment === "both" || alignment === "just" ? "justify" : undefined;
  const marker = /list\s*number/i.test(style) || first(props, "buAutoNum") ? ordinal + ". " :
    first(props, "numPr") || /list\s*bullet/i.test(style) || first(props, "buChar") ? "• " : undefined;
  const runs: OfficeRun[] = [];
  const defaults = slides ? first(props, "defRPr") : first(reference, "rPr");
  for (const child of node.getElementsByTagName("*")) {
    if (child.localName === "blip") {
      const path = links.get(relation(child, "embed") ?? "");
      const paint = first(node, "docPr") ?? first(node, "cNvPr");
      const width = Number(attr(first(node, "extent"), "cx")) / 9525;
      runs.push({ text: "", image: { path, alt: attr(paint, "descr") || attr(paint, "name") || "图片", width: width || undefined } });
    } else if (child.localName === "br" || child.localName === "tab" && child.parentElement?.localName === "r") {
      runs.push({ text: child.localName === "br" ? "\n" : "\t" });
    } else if (child.localName === "t") {
      const format = first(child.parentElement ?? undefined, "rPr");
      const toggle = (name: string) => {
        const prop = first(format, name) ?? first(defaults, name);
        const raw = slides ? attr(format, name) ?? attr(defaults, name) : prop ? attr(prop, "val") ?? "1" : undefined;
        return !!raw && !/^(0|false|off|none)$/i.test(raw);
      };
      const size = slides ? Number(attr(format, "sz") ?? attr(defaults, "sz")) / 100 : Number(value(format, "sz") ?? value(defaults, "sz")) / 2;
      runs.push({
        text: child.textContent || "", bold: toggle("b"), italic: toggle("i"), underline: toggle("u"),
        size: size >= 4 && size <= 160 ? size : undefined,
        color: color(slides ? value(format, "srgbClr") ?? value(defaults, "srgbClr") : value(format, "color") ?? value(defaults, "color")),
      });
    }
  }
  return { runs, align, heading, marker };
}

function readBlock(node: Element, links: Map<string, string>, index: number, word?: { ordinal: number; styles: Map<string, Element> }): OfficeBlock {
  const slides = !word;
  const desc = first(node, "cNvPr");
  const table = node.localName === "tbl" ? node : first(node, "tbl");
  const parse = (p: Element) => paragraph(p, links, word?.ordinal || 1, slides, word?.styles);
  const rows = table ? children(table, "tr").map(row => children(row, "tc").map(cell => {
    const body = slides ? first(cell, "txBody") : cell;
    return body ? children(body, "p").map(parse) : [];
  })) : undefined;
  if (rows && rows.some(row => row.length > 256)) throw new Error(complex);
  const paragraphs = table ? [] : node.localName === "p" || node.localName === "pic" ? [parse(node)] : all(node, "p").map(parse);
  const items = rows?.flat(2) ?? paragraphs;
  const text = items.map(p => p.runs.map(run => run.text).join("")).join("");
  if (text.length > 500000 || items.length > 6000) throw new Error(complex);
  const image = items.some(p => p.runs.some(run => run.image));
  const shape = attr(desc, "id");
  const id = slides && shape && /^\d{1,10}$/.test(shape) ? "shape-" + shape : "block-" + index;
  const label = attr(desc, "name") || (table ? "表格" : image ? "图片" : "段落") + " " + index;
  return { id, label: label.slice(0, 120), text, paragraphs, rows };
}

function paperSize(root: Element) {
  const section = first(root, "sectPr");
  const width = Number(attr(first(section, "pgSz"), "w")) / 15;
  const margins = ["top", "right", "bottom", "left"].map(side => Number(attr(first(section, "pgMar"), side)) / 15);
  if (width >= 320 && width <= 2200 && margins.every(n => n >= 0 && n <= width * 0.4)) {
    return { width, padding: margins.map(n => n + "px").join(" ") };
  }
}

function wordPages(root: Element, links: Map<string, string>, pkg: Package): OfficePage[] {
  const body = first(root, "body");
  if (!body) throw new Error(invalid);
  const pages: OfficePage[] = [];
  let blocks: OfficeBlock[] = [];
  let ordinal = 0;
  let length = 0;
  const finish = () => {
    if (blocks.length) pages.push({ blocks, title: blocks.find(b => b.paragraphs[0]?.heading)?.text || "" });
    blocks = [];
    length = 0;
  };
  for (const [i, node] of Array.from(body.children).entries()) {
    if (i > 15000 || pages.length >= 500) throw new Error(complex);
    if (node.localName === "sectPr") continue;
    if (!["p", "tbl", "sdt"].includes(node.localName)) {
      pkg.incomplete = true;
      continue;
    }
    if (first(node, "pageBreakBefore") || blocks.length >= 120 || length >= 25000) finish();
    ordinal = /listnumber/i.test(value(node, "pStyle") || "") ? ordinal + 1 : 0;
    const block = readBlock(node, links, i + 1, { ordinal, styles: pkg.styles });
    blocks.push(block);
    length += block.text.length;
    if (all(node, "br").some(b => attr(b, "type") === "page")) finish();
  }
  finish();
  return pages;
}

function boxFor(node: Element, width: number, height: number) {
  const transform = first(node, "xfrm");
  const off = first(transform, "off");
  const ext = first(transform, "ext");
  const x = Number(attr(off, "x")), y = Number(attr(off, "y"));
  const w = Number(attr(ext, "cx")), h = Number(attr(ext, "cy"));
  if (!(w > 0 && h > 0 && x >= 0 && y >= 0 && x + w <= width * 1.05 && y + h <= height * 1.05)) return;
  const props = first(node, "spPr");
  const fill = color(value(first(props, "solidFill"), "srgbClr"));
  return { left: x / width, top: y / height, width: w / width, height: h / height, fill, ellipse: attr(first(props, "prstGeom"), "prst") === "ellipse" };
}

async function slidesFor(root: Element, links: Map<string, string>, pkg: Package) {
  const size = first(root, "sldSz");
  const width = Number(attr(size, "cx")), height = Number(attr(size, "cy"));
  const list = all(root, "sldId");
  if (list.length > 500) throw new Error(complex);
  const pages: OfficePage[] = [];
  const seen = new Set<string>();
  for (const item of list) {
    const path = links.get(relation(item, "id") ?? "");
    if (!path || !path.startsWith("ppt/slides/") || seen.has(path)) throw new Error(invalid);
    seen.add(path);
    const slide = await pkg.xml(path);
    const rels = await pkg.relationships(path);
    const tree = first(slide, "spTree");
    if (!tree) throw new Error(invalid);
    const blocks: OfficeBlock[] = [];
    const identifiers = new Set<string>();
    let title = "", largest = 0;
    for (const node of tree.getElementsByTagName("*")) {
      if (!["sp", "pic", "graphicFrame", "cxnSp"].includes(node.localName)) continue;
      if (blocks.length > 2048) throw new Error(complex);
      const block = readBlock(node, rels, blocks.length + 1);
      if (node.parentElement === tree) block.box = boxFor(node, width, height);
      if (!block.text && !block.rows && node.localName !== "pic" && !block.box?.fill) {
        pkg.incomplete = true;
        continue;
      }
      if (identifiers.has(block.id)) throw new Error(invalid);
      identifiers.add(block.id);
      blocks.push(block);
      const placeholder = /^(title|ctrTitle)$/.test(attr(first(node, "ph"), "type") || "");
      let font = placeholder ? 200 : 1;
      for (const p of block.paragraphs) for (const run of p.runs) font = Math.max(font, run.size || 0);
      if (block.text && font > largest) {
        title = block.text;
        largest = font;
      }
    }
    const background = color(value(first(slide, "bg"), "srgbClr"));
    const layout = blocks.every(b => b.box) && width > 100000 && width < 1e8 && height > 100000 && height < 1e8 &&
      width / height > 0.2 && width / height < 5 ? { width, height, background } : undefined;
    const page: OfficePage = { blocks, title, layout };
    const notes = [...rels.values()].find(p => p.startsWith("ppt/notesSlides/"));
    if (notes) {
      const paragraphs = all(await pkg.xml(notes), "sp")
        .filter(shape => !["sldImg", "dt", "hdr", "ftr", "sldNum"].includes(attr(first(shape, "ph"), "type") || ""))
        .flatMap(shape => all(shape, "p").map(p => paragraph(p, new Map(), 1, true)));
      const text = paragraphs.flatMap(p => p.runs.map(r => r.text)).join("");
      if (text) page.notes = { id: "notes", label: "演讲者备注", text, paragraphs };
    }
    pages.push(page);
  }
  return pages;
}

export async function readOffice(bytes: Uint8Array, slides: boolean, signal?: AbortSignal): Promise<OfficeDocument> {
  const pkg = new Package(new OfficeZip(bytes, signal));
  const path = slides ? "ppt/presentation.xml" : "word/document.xml";
  const root = await pkg.xml(path);
  const links = await pkg.relationships(path);
  if (!slides) await pkg.wordStyles();
  const pages = slides ? await slidesFor(root, links, pkg) : wordPages(root, links, pkg);
  if (!pages.length) throw new Error(invalid);
  for (const page of pages) {
    for (const block of page.blocks) {
      for (const p of block.rows?.flat(2) ?? block.paragraphs) {
        for (const run of p.runs) {
          if (!run.image) continue;
          await pkg.image(run.image.path);
          if (!run.image.path || !pkg.images.has(run.image.path)) pkg.incomplete = true;
        }
      }
    }
  }
  return { slides, pages, images: pkg.images, incomplete: pkg.incomplete, paper: slides ? undefined : paperSize(root) };
}
