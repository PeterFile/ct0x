import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

const uiRoot = resolve(import.meta.dirname);

function stripComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, match => match.replace(/[^\n]/g, " "));
}

function extractLeafBlocks(source: string): { line: number; body: string }[] {
  const blocks: { line: number; body: string }[] = [];
  const stack: number[] = [];
  for (let i = 0; i < source.length; i++) {
    const ch = source[i];
    if (ch === "{") {
      stack.push(i);
    } else if (ch === "}" && stack.length > 0) {
      const start = stack.pop()!;
      const body = source.slice(start + 1, i);
      if (!body.includes("{")) {
        const line = source.slice(0, start).split("\n").length;
        blocks.push({ line, body });
      }
    }
  }
  return blocks;
}

function extractCssBlock(source: string, selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const match = source.match(new RegExp(`^\\s*${escaped}\\s*\\{([^}]*)\\}`, "m"));
  expect(match, `missing CSS block for ${selector}`).not.toBeNull();
  return match![1];
}

function splitRadiusParts(value: string): string[] {
  const cleaned = value.replace(/\s+/g, " ").trim();
  const parts: string[] = [];
  let depth = 0;
  let token = "";
  for (const ch of cleaned) {
    if (ch === "(") depth++;
    else if (ch === ")") depth--;
    if (ch === " " && depth === 0) {
      if (token) parts.push(token);
      token = "";
    } else {
      token += ch;
    }
  }
  if (token) parts.push(token);
  return parts;
}

function isAllowedRadiusValue(value: string): boolean {
  const cleaned = value.replace(/\s+/g, " ").trim();
  if (/\b9999?px\b/.test(cleaned)) return false;
  return splitRadiusParts(cleaned).every(part => {
    if (part === "0" || part === "inherit" || part === "50%") return true;
    if (/^var\(--radius-[\w-]+\)$/.test(part)) return true;
    return /^(?:calc|min|max|clamp)\(/.test(part) && part.includes("var(--");
  });
}

function needsRoundExemption(value: string): boolean {
  return /\b50%/.test(value) || value.includes("var(--radius-pill)") || value.includes("--segment-height");
}

const uiCssFiles = readdirSync(uiRoot)
  .filter(name => name.endsWith(".css") && name !== "components.css")
  .sort()
  .map(name => ({
    name,
    source: stripComments(readFileSync(resolve(uiRoot, name), "utf8")),
  }));

const uiTsxFiles = readdirSync(uiRoot)
  .filter(name => name.endsWith(".tsx") && !name.endsWith(".test.tsx"))
  .sort()
  .map(name => ({
    name,
    source: readFileSync(resolve(uiRoot, name), "utf8"),
  }));

describe("shared UI kit concentric radii and corner-shape exemptions", () => {
  it("keeps all ui/*.css files free of raw pixel radii and 999px/9999px literals", () => {
    expect(uiCssFiles.length).toBeGreaterThanOrEqual(20);
    const violations: string[] = [];

    for (const file of uiCssFiles) {
      for (const block of extractLeafBlocks(file.source)) {
        const decls = block.body.split(";").map(entry => entry.trim()).filter(Boolean);
        for (const decl of decls) {
          const match = decl.match(/^border(?:-[a-z-]+)?-radius\s*:\s*(.+)$/);
          if (!match) continue;
          const value = match[1].trim();
          if (!isAllowedRadiusValue(value)) {
            violations.push(`${file.name}:${block.line}: ${decl}`);
          }
        }
      }
    }

    expect(violations).toEqual([]);
  });

  it("declares corner-shape: round on every circle, pill, and segment-height radius rule in ui/*.css", () => {
    const missing: string[] = [];
    let exemptedCount = 0;

    for (const file of uiCssFiles) {
      for (const block of extractLeafBlocks(file.source)) {
        const decls = block.body.split(";").map(entry => entry.trim()).filter(Boolean);
        let requiresRound = false;
        let hasRound = false;
        for (const decl of decls) {
          const cornerMatch = decl.match(/^corner-shape\s*:\s*(.+)$/);
          if (cornerMatch && cornerMatch[1].trim() === "round") {
            hasRound = true;
          }
          const radiusMatch = decl.match(/^border(?:-[a-z-]+)?-radius\s*:\s*(.+)$/);
          if (radiusMatch && needsRoundExemption(radiusMatch[1].trim())) {
            requiresRound = true;
          }
        }
        if (requiresRound) {
          exemptedCount++;
          if (!hasRound) {
            missing.push(`${file.name}:${block.line}: missing corner-shape: round`);
          }
        }
      }
    }

    expect(exemptedCount).toBeGreaterThanOrEqual(40);
    expect(missing).toEqual([]);
  });

  it("keeps all non-test ui/*.tsx components free of raw Tailwind rounded-[...px] classes", () => {
    expect(uiTsxFiles.length).toBeGreaterThanOrEqual(20);
    const violations: string[] = [];

    for (const file of uiTsxFiles) {
      const lines = file.source.split("\n");
      lines.forEach((line, index) => {
        const matches = line.matchAll(/\b(?:[a-z0-9_-]+:)*rounded(?:-[a-zA-Z0-9[\]()_.,/-]+)?/g);
        for (const match of matches) {
          const cls = match[0];
          const base = cls.split(":").pop()!;
          if (
            base === "rounded" ||
            base === "rounded-full" ||
            base === "rounded-none" ||
            base === "rounded-[inherit]" ||
            /^rounded-ui-(?:xs|sm|control|card|overlay|surface|modal|pill)$/.test(base) ||
            /^rounded-\[(?:var\(--radius-[\w-]+\)|(?:calc|min|max|clamp)\([^)]*var\(--radius-[\w-]+\)[^)]*\))\]$/.test(base)
          ) {
            continue;
          }
          violations.push(`${file.name}:${index + 1}: ${cls}`);
        }
      });
    }

    expect(violations).toEqual([]);
  });

  it("enforces concentric outer/inner radius geometry on menus, pickers, and floating panels", () => {
    const dropdownCss = stripComments(readFileSync(resolve(uiRoot, "dropdown-menu.css"), "utf8"));
    const dropdownPanel = extractCssBlock(dropdownCss, ".ui-dropdown-panel");
    expect(dropdownPanel).toContain("padding: 5px;");
    expect(dropdownPanel).toContain("border: 1px solid var(--color-control-rule);");
    expect(dropdownPanel).toContain("border-radius: var(--radius-card);");
    expect(extractCssBlock(dropdownCss, ".ui-dropdown-search")).toContain(
      "border-radius: calc(var(--radius-card) - 6px);",
    );
    expect(extractCssBlock(dropdownCss, ".ui-dropdown-panel .ui-dropdown-item")).toContain(
      "border-radius: calc(var(--radius-card) - 6px);",
    );

    const contextCss = stripComments(readFileSync(resolve(uiRoot, "context-menu.css"), "utf8"));
    const contextPanel = extractCssBlock(contextCss, ".context-menu");
    expect(contextPanel).toContain("padding: 5px;");
    expect(contextPanel).toContain("border: var(--border-strong);");
    expect(contextPanel).toContain("border-radius: var(--radius-card);");
    for (const selector of [".context-menu-row", ".context-menu-item"]) {
      expect(extractCssBlock(contextCss, selector)).toContain("border-radius: calc(var(--radius-card) - 6px);");
    }

    const selectCss = stripComments(readFileSync(resolve(uiRoot, "select.css"), "utf8"));
    expect(extractCssBlock(selectCss, "select.ui-kit.ui-field.ui-select")).toContain(
      "border-radius: var(--radius-control);",
    );
    const selectPicker = extractCssBlock(selectCss, "select.ui-select:not([multiple], [size])::picker(select)");
    expect(selectPicker).toContain("padding: 6px;");
    expect(selectPicker).toContain("border: 0;");
    expect(selectPicker).toContain("border-radius: var(--radius-card);");
    expect(extractCssBlock(selectCss, "select.ui-select:not([multiple], [size]) option")).toContain(
      "border-radius: calc(var(--radius-card) - 6px);",
    );

    const filterCss = stripComments(readFileSync(resolve(uiRoot, "filter-bar.css"), "utf8"));
    const filterSheet = extractCssBlock(filterCss, ".filter-sheet");
    expect(filterSheet).toContain("padding: 6px;");
    expect(filterSheet).toContain("border-radius: var(--radius-card);");
    expect(extractCssBlock(filterCss, ".filter-sheet .filter-search > div")).toContain(
      "border-radius: calc(var(--radius-card) - 6px);",
    );
    expect(extractCssBlock(filterCss, ".filter-panel .filter-option")).toContain(
      "border-radius: calc(var(--radius-card) - 6px);",
    );
    expect(extractCssBlock(filterCss, ".filter-check")).toContain("border-radius: var(--radius-xs);");
    const radioCheck = extractCssBlock(filterCss, "[role=radio] > .filter-check");
    expect(radioCheck).toContain("border-radius: 50%;");
    expect(radioCheck).toContain("corner-shape: round;");

    const breadcrumbTsx = readFileSync(resolve(uiRoot, "Breadcrumb.tsx"), "utf8");
    expect(breadcrumbTsx).toContain("rounded-ui-card bg-surface p-1.5");
    expect(breadcrumbTsx).toContain("rounded-[calc(var(--radius-card)-6px)]");
    expect(breadcrumbTsx).toContain("rounded-ui-sm");

    const paginationTsx = readFileSync(resolve(uiRoot, "Pagination.tsx"), "utf8");
    expect(paginationTsx).toContain("rounded-ui-card bg-surface p-1.5");
    expect(paginationTsx).toContain("rounded-[calc(var(--radius-card)-6px)]");

    const tagInputTsx = readFileSync(resolve(uiRoot, "TagInput.tsx"), "utf8");
    expect(tagInputTsx).toContain("rounded-ui-card bg-surface p-1.5");
    expect(tagInputTsx).toContain("rounded-[calc(var(--radius-card)-6px)]");
    expect(tagInputTsx.match(/rounded-ui-card bg-surface p-1\.5/g)?.length).toBe(2);
  });
});
