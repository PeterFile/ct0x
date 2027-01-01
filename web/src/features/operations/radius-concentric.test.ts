import { readdirSync, readFileSync } from "node:fs";
import { relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";

const srcRoot = resolve(import.meta.dirname, "../..");
const scopedDirs = [
  "features/accounts/",
  "features/changes/",
  "features/directories/",
  "features/members/",
  "features/operations/",
  "features/remote/",
  "features/schedules/",
  "features/suggestions/",
  "features/usage/",
  "features/workspace/",
  "portraits/",
] as const;

function walk(dir: string, match: (name: string) => boolean): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = resolve(dir, entry.name);
    if (entry.isDirectory()) out.push(...walk(full, match));
    else if (entry.isFile() && match(entry.name)) out.push(full);
  }
  return out.sort();
}

function stripComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, "");
}

function inScope(rel: string): boolean {
  return rel === "avatar-group.css" || scopedDirs.some(prefix => rel.startsWith(prefix));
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
  if (cleaned === "0" || cleaned === "inherit" || cleaned === "50%") return true;
  if (/\b9999?px\b/.test(cleaned)) return false;
  return splitRadiusParts(cleaned).every(part => {
    if (part === "0" || part === "inherit" || part === "50%") return true;
    if (/^var\(--radius-[\w-]+\)$/.test(part)) return true;
    return /^(?:calc|min|max|clamp)\(/.test(part) && part.includes("var(--");
  });
}

function extractLeafBlocks(source: string): Array<{ selector: string; body: string }> {
  const blocks: Array<{ selector: string; body: string }> = [];
  const stack: number[] = [];
  for (let i = 0; i < source.length; i++) {
    const ch = source[i];
    if (ch === "{") {
      stack.push(i);
    } else if (ch === "}" && stack.length > 0) {
      const start = stack.pop()!;
      const body = source.slice(start + 1, i);
      if (!body.includes("{")) {
        const before = source.slice(0, start);
        const boundary = Math.max(before.lastIndexOf("}"), before.lastIndexOf("{"), before.lastIndexOf(";"));
        const selector = before.slice(boundary + 1).trim();
        blocks.push({ selector, body });
      }
    }
  }
  return blocks;
}

function extractRuleBody(rel: string, selector: string): string {
  const source = stripComments(readFileSync(resolve(srcRoot, rel), "utf8"));
  const block = extractLeafBlocks(source).find(entry => entry.selector.replace(/\s+/g, " ") === selector.replace(/\s+/g, " "));
  expect(block, `missing CSS block for ${selector} in ${rel}`).toBeDefined();
  return block!.body;
}

function parseRadiusScales(): { fallback: Map<string, number>; superellipse: Map<string, number> } {
  const tokensSource = stripComments(readFileSync(resolve(srcRoot, "tokens.css"), "utf8"));
  const parseMap = (chunk: string) => {
    const map = new Map<string, number>();
    for (const [, name, value] of chunk.matchAll(/^\s*(--radius-[\w-]+)\s*:\s*(\d+)px;/gm)) {
      map.set(name, Number.parseInt(value, 10));
    }
    return map;
  };
  const fallback = parseMap(tokensSource.split("@media")[0]);
  const supports = tokensSource.match(/@supports\s*\(corner-shape:\s*superellipse\(1\.5\)\)\s*\{\s*:root\s*\{([^}]*)\}\s*\}/);
  expect(supports).not.toBeNull();
  const superellipse = new Map(fallback);
  for (const [key, val] of parseMap(supports![1])) {
    superellipse.set(key, val);
  }
  return { fallback, superellipse };
}

function evalRadiusPx(expr: string, scale: Map<string, number>): number {
  const trimmed = expr.trim();
  const direct = trimmed.match(/^var\((--radius-[\w-]+)\)$/);
  if (direct) return scale.get(direct[1])!;
  const sub = trimmed.match(/^calc\(var\((--radius-[\w-]+)\)\s*-\s*(\d+(?:\.\d+)?)px\)$/);
  if (sub) return scale.get(sub[1])! - Number.parseFloat(sub[2]);
  const div = trimmed.match(/^calc\(var\((--radius-[\w-]+)\)\s*\/\s*(\d+(?:\.\d+)?)\)$/);
  if (div) return scale.get(div[1])! / Number.parseFloat(div[2]);
  throw new Error(`unsupported radius expression: ${expr}`);
}

function readBorderRadius(rel: string, selector: string): string {
  const body = extractRuleBody(rel, selector);
  const match = body.match(/(?:^|;)\s*border(?:-[a-z-]+)?-radius\s*:\s*([^;]+)/);
  expect(match, `missing border-radius in ${rel} (${selector})`).not.toBeNull();
  return match![1].trim();
}

describe("feature and portrait progressive border-radius and corner-shape exemptions", () => {
  const scopedCssFiles = walk(srcRoot, name => name.endsWith(".css"))
    .map(file => ({ rel: relative(srcRoot, file).replaceAll("\\", "/"), file }))
    .filter(entry => inScope(entry.rel));

  it("enforces token-only radii and explicit corner-shape: round exemptions across all scoped stylesheets", () => {
    expect(scopedCssFiles.length).toBe(59);
    expect(scopedCssFiles.map(item => item.rel)).toContain("features/operations/execution-recovery.css");

    const rawRadiusViolations: string[] = [];
    const missingRoundExemptions: string[] = [];

    for (const { rel, file } of scopedCssFiles) {
      const source = stripComments(readFileSync(file, "utf8"));
      for (const block of extractLeafBlocks(source)) {
        const decls = block.body.split(";").map(d => d.trim()).filter(Boolean);
        let needsRound = false;
        let hasRound = false;
        for (const decl of decls) {
          const corner = decl.match(/^corner-shape\s*:\s*(.+)$/);
          if (corner && corner[1].trim() === "round") {
            hasRound = true;
          }
          const radius = decl.match(/^border(?:-[a-z-]+)?-radius\s*:\s*(.+)$/);
          if (!radius) continue;
          const value = radius[1].trim();
          if (!isAllowedRadiusValue(value)) {
            rawRadiusViolations.push(`${rel} (${block.selector}): ${value}`);
          }
          if (/\b50%/.test(value) || value.includes("var(--radius-pill)") || value.includes("--segment-height")) {
            needsRound = true;
          }
        }
        if (needsRound && !hasRound) missingRoundExemptions.push(`${rel} (${block.selector})`);
      }
    }

    expect(rawRadiusViolations).toEqual([]);
    expect(missingRoundExemptions).toEqual([]);
    expect(readBorderRadius("features/operations/sessions.css", ".session-history li::before")).toBe("50%");
    expect(readBorderRadius("features/operations/task-participants.css", ".participant-avatar .status-mark")).toBe("50%");
    expect(readBorderRadius("avatar-group.css", ".avatar-group > span")).toBe("var(--radius-pill)");
    expect(readBorderRadius("features/workspace/project-tree.css", ".tree-bot[data-unread] .tree-bot-avatar::after")).toBe("50%");
  });

  it("keeps scoped TSX files free of raw Tailwind rounded-* utilities", () => {
    const tsxFiles = walk(srcRoot, name => name.endsWith(".tsx") && !name.endsWith(".test.tsx"))
      .map(file => ({ rel: relative(srcRoot, file).replaceAll("\\", "/"), file }))
      .filter(entry => inScope(entry.rel));

    const violations: string[] = [];
    for (const { rel, file } of tsxFiles) {
      const lines = readFileSync(file, "utf8").split("\n");
      lines.forEach((line, idx) => {
        for (const match of line.matchAll(/\b(?:[a-z0-9_-]+:)*rounded(?:-[a-zA-Z0-9[\]()_.,/-]+)?/g)) {
          const base = match[0].split(":").pop()!;
          if (
            base === "rounded" ||
            base === "rounded-full" ||
            base === "rounded-none" ||
            base === "rounded-[inherit]" ||
            /^rounded-ui-(?:xs|sm|control|card|overlay|surface|modal|pill)$/.test(base) ||
            /^rounded-\[(?:var\(--radius-[\w-]+\)|(?:calc|max|min)\([^)]*var\(--radius-[\w-]+\)[^)]*\))\]$/.test(base)
          ) {
            continue;
          }
          violations.push(`${rel}:${idx + 1}: ${match[0]}`);
        }
      });
    }
    expect(violations).toEqual([]);
  });

  it("maintains concentric nesting and role alignment across key feature surfaces on both radius scales", () => {
    const scales = parseRadiusScales();

    expect(readBorderRadius("features/accounts/quota.css", ".quota-chip .ops-provider-icon img, .quota-chip .ops-provider-icon svg")).toBe("var(--radius-xs)");
    expect(readBorderRadius("features/accounts/quota.css", ".quota-popover .ops-provider-icon img, .quota-popover .ops-provider-icon svg")).toBe("var(--radius-xs)");
    expect(readBorderRadius("features/changes/changes.css", ".diffstat-cell")).toBe("calc(var(--radius-xs) / 2)");
    expect(readBorderRadius("features/remote/remote-actions.css", ".ui-layer.ui-drawer.remote-actions")).toBe("var(--radius-surface)");
    expect(readBorderRadius("features/suggestions/suggestions.css", ".ui-dialog.ui-layer.suggestions")).toBe("var(--radius-modal)");
    expect(readBorderRadius("features/usage/budgets.css", ".budget-row .ui-spend")).toBe("var(--radius-card)");
    expect(readBorderRadius("features/usage/budgets.css", ".budget-choices")).toBe("var(--radius-card)");
    expect(readBorderRadius("features/usage/usage.css", ".usage-detail")).toBe("var(--radius-card)");

    const treeConnector = extractRuleBody("features/workspace/project-tree.css", ".tree-guide > .tree-entry:last-child > .tree-scope-row::before");
    expect(treeConnector).toContain("border-bottom-left-radius: var(--radius-sm);");
    const subareaConnector = extractRuleBody("features/workspace/project-tree.css", ".tree-subarea::before");
    expect(subareaConnector).toContain("border-radius: 0 0 0 var(--radius-sm);");
    for (const selector of [".tree-project-actions .icon-button", ".tree-scope-row .channel-settings"]) {
      const body = extractRuleBody("features/workspace/project-tree.css", selector);
      expect(body).toContain("border-radius: var(--radius-pill);");
      expect(body).toContain("corner-shape: round;");
    }

    const nestedPairs: Array<{ rel: string; outer: string; inner: string; minInset: number; exact?: boolean }> = [
      { rel: "features/accounts/quota.css", outer: ".ui-popover-panel.quota-popover", inner: ".quota-popover-footer .quota-popover-link", minInset: 7, exact: true },
      { rel: "features/changes/changes.css", outer: ".chat-changes", inner: ".chat-changes-list", minInset: 7, exact: true },
      { rel: "features/directories/directories.css", outer: ".directory-picker-list", inner: ".directory-picker-list button", minInset: 5, exact: true },
      { rel: "features/members/avatar.css", outer: ".member-popup", inner: ".member-popup > button", minInset: 7, exact: true },
      { rel: "features/members/avatar.css", outer: ".avatar-editor", inner: ".avatar-editor label", minInset: 8 },
      { rel: "features/operations/worktree-review.css", outer: ".worktree-patch-actions > [role=group]", inner: ".worktree-patch-actions > [role=group] :is(a, button)", minInset: 5, exact: true },
      { rel: "features/suggestions/suggestions.css", outer: ".ui-dialog.ui-layer.suggestions", inner: ".suggestions select.ui-select", minInset: 10 },
      { rel: "features/suggestions/suggestions.css", outer: ".ui-dialog.ui-layer.suggestions", inner: ".suggestion-evidence", minInset: 12 },
      { rel: "features/usage/usage.css", outer: ".usage-detail", inner: ".usage-detail .usage-numbers > div", minInset: 8 },
      { rel: "features/usage/budgets.css", outer: ".budget-choices", inner: '.budget-choices [role="option"]', minInset: 6, exact: true },
    ];

    for (const pair of nestedPairs) {
      const outerExpr = readBorderRadius(pair.rel, pair.outer);
      const innerExpr = readBorderRadius(pair.rel, pair.inner);
      for (const [label, scale] of [
        ["fallback", scales.fallback],
        ["superellipse", scales.superellipse],
      ] as const) {
        const outerPx = evalRadiusPx(outerExpr, scale);
        const innerPx = evalRadiusPx(innerExpr, scale);
        expect(innerPx, `${pair.rel} ${pair.inner} (${label}) must be positive`).toBeGreaterThan(0);
        if (pair.exact) {
          expect(innerPx, `${pair.rel} ${pair.inner} (${label}) concentric match`).toBe(outerPx - pair.minInset);
        } else {
          expect(innerPx, `${pair.rel} ${pair.inner} (${label}) <= outer - inset`).toBeLessThanOrEqual(outerPx - pair.minInset);
        }
      }
    }
  });
});
