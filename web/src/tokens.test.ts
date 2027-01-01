import { readdirSync, readFileSync } from "node:fs";
import { relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { tints } from "./portraits/appearance";

const root = resolve(import.meta.dirname);
const mainSource = readFileSync(resolve(root, "main.tsx"), "utf8");
const tokensSource = readFileSync(resolve(root, "tokens.css"), "utf8");
const stylesSource = readFileSync(resolve(root, "styles.css"), "utf8");
const runtimeVars = ["--playhead", "--trigger-x", "--trigger-y", "--viewport-height"] as const;
const runtimeVarSet = new Set<string>(runtimeVars);
const rawColorPattern = /#[0-9a-fA-F]{3,8}\b|\b(?:rgba?|hsla?|color-mix)\(/g;

function walk(dir: string, match: (name: string) => boolean): string[] {
  const files: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = resolve(dir, entry.name);
    if (entry.isDirectory()) files.push(...walk(full, match));
    else if (entry.isFile() && match(entry.name)) files.push(full);
  }
  return files.sort();
}

function stripComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, "");
}

function relativeLuminance(hex: string): number {
  const clean = hex.slice(1);
  const channels = [0, 2, 4].map(offset => {
    const channel = Number.parseInt(clean.slice(offset, offset + 2), 16) / 255;
    return channel <= 0.03928 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * channels[0] + 0.7152 * channels[1] + 0.0722 * channels[2];
}

function contrastRatio(foreground: string, background: string): number {
  const l1 = relativeLuminance(foreground);
  const l2 = relativeLuminance(background);
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

function extractCssBlock(source: string, selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const match = source.match(new RegExp(`^${escaped}\\s*\\{([^}]*)\\}`, "m"));
  expect(match, `missing CSS block for ${selector}`).not.toBeNull();
  return match![1];
}

const cssFiles = walk(root, name => name.endsWith(".css")).map(file => ({
  name: relative(root, file).replaceAll("\\", "/"),
  source: stripComments(readFileSync(file, "utf8")),
}));

describe("design tokens and base cascade", () => {
  it("imports tokens.css and styles.css before App", () => {
    const tokensIndex = mainSource.indexOf('import "./tokens.css"');
    const stylesIndex = mainSource.indexOf('import "./styles.css"');
    const appIndex = mainSource.indexOf('import { App } from "./App"');
    expect(tokensIndex).toBeGreaterThan(-1);
    expect(stylesIndex).toBeGreaterThan(tokensIndex);
    expect(appIndex).toBeGreaterThan(stylesIndex);
  });

  it("defines unique tokens with a strictly monotonic dark elevation ladder", () => {
    const rootBlock = tokensSource.split("@media")[0];
    const definitions = [...rootBlock.matchAll(/^\s*(--[\w-]+)\s*:\s*([^;]+);/gm)];
    const map = new Map<string, string>();
    for (const [, name, value] of definitions) {
      expect(map.has(name)).toBe(false);
      map.set(name, value.trim());
    }
    const ladder = [
      "--color-canvas",
      "--color-inset",
      "--color-aside",
      "--color-panel",
      "--color-surface",
      "--color-composer",
      "--color-raised",
      "--color-floating",
      "--color-selected",
    ];
    const luminances = ladder.map(name => relativeLuminance(map.get(name)!));
    for (let i = 1; i < luminances.length; i++) {
      expect(luminances[i]).toBeGreaterThan(luminances[i - 1]);
    }
    for (const name of [...ladder, "--color-selected-strong"]) {
      const hex = map.get(name)!.slice(1);
      const channels = [0, 2, 4].map(offset => Number.parseInt(hex.slice(offset, offset + 2), 16));
      expect(Math.max(...channels) - Math.min(...channels), `${name} should stay neutral dark`).toBeLessThanOrEqual(8);
    }
  });

  it("keeps all non-token stylesheets free of raw colors, unused tokens, and dangling var() references", () => {
    const defined = new Set([...stripComments(tokensSource).matchAll(/(--[\w-]+)\s*:/g)].map(match => match[1]));
    const referenced = new Set<string>();
    const rawHits: string[] = [];
    const dangling: string[] = [];

    for (const file of cssFiles) {
      const localDefs = new Set([...file.source.matchAll(/(--[\w-]+)\s*:/g)].map(match => match[1]));
      if (file.name !== "tokens.css") {
        for (const match of file.source.matchAll(rawColorPattern)) {
          rawHits.push(`${file.name}: ${match[0]}`);
        }
      }
      for (const [, name] of file.source.matchAll(/var\((--[\w-]+)/g)) {
        referenced.add(name);
        if (!defined.has(name) && !localDefs.has(name) && !name.startsWith("--diff-") && !runtimeVarSet.has(name)) {
          dangling.push(`${file.name}: ${name}`);
        }
      }
    }

    expect(rawHits).toEqual([]);
    expect(dangling).toEqual([]);
    expect([...defined].filter(name => !referenced.has(name))).toEqual([]);

    const scripts = walk(root, name => (name.endsWith(".ts") || name.endsWith(".tsx")) && !name.endsWith(".test.ts") && !name.endsWith(".test.tsx"))
      .map(file => readFileSync(file, "utf8"));
    for (const name of runtimeVars) {
      expect(referenced.has(name), `stale runtime var ${name}`).toBe(true);
      expect(scripts.some(source => source.includes(`setProperty("${name}"`)), `unassigned runtime var ${name}`).toBe(true);
    }
  });

  it("keeps fills solid, avoids uppercase decoration or edge stripes, and keeps selection from changing text metrics", () => {
    for (const file of cssFiles) {
      let fills = file.source;
      if (file.name === "features/chat/chat.css") {
        fills = fills.replace(/mask-image:\s*linear-gradient\(var\(--color-panel\)(?: \d+%)?, transparent(?: \d+%)?\);/g, "");
      }
      expect(fills, file.name).not.toMatch(/(?:linear|radial|conic)-gradient\(/i);
      expect(file.source, file.name).not.toMatch(/\btext-transform\s*:\s*uppercase\b/i);
      expect(file.source, file.name).not.toMatch(/\bbox-shadow\s*:[^;]*\binset\s+-?[23]px\s+0\s+var\(--color-/);
      for (const [, selector, rules] of file.source.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
        if (/\[(?:aria-(?:pressed|selected|current)|data-(?:active|selected))\b/.test(selector)) {
          expect(rules, file.name + selector).not.toMatch(/\bfont(?:-weight)?\s*:/);
        }
      }
    }
  });

  it("keeps native submit styles separate from shared button variants", () => {
    const operationsSource = readFileSync(resolve(root, "features/operations/operations.css"), "utf8");
    const submit = ":where(.ops) button[type=submit]:where(:not(.ui-kit))";
    const fallback = ".ops button[type=submit]:not(.ui-kit, .danger, .icon-button, .button-link)";

    expect(stylesSource).not.toMatch(/^(?:button)?\.(?:primary|button-secondary|button-ghost|danger-solid|ui-card)(?![\w-])/m);
    expect(extractCssBlock(stylesSource, submit)).toContain("background: var(--color-brand)");
    expect(extractCssBlock(stylesSource, submit + ":hover:not(:disabled)")).toContain("background: var(--color-brand-hover)");
    expect(extractCssBlock(operationsSource, fallback)).toContain("background: var(--color-control)");
    expect(extractCssBlock(operationsSource, fallback + ":hover:not(:disabled)")).toContain("background: var(--color-control-hover)");
  });

  it("scopes danger hover to buttons and excludes range inputs from text-field borders", () => {
    expect(stylesSource).not.toMatch(/^\.danger:hover/m);
    expect(stylesSource).toContain("button.danger:hover:not(:disabled)");
    expect(stylesSource).toContain("[type=range]");
  });

  it("maintains readable dark-mode text contrast and selection luminance hierarchy", () => {
    const rootBlock = tokensSource.split("@media")[0];
    const map = new Map([...rootBlock.matchAll(/^\s*(--[\w-]+)\s*:\s*([^;]+);/gm)].map(([, name, value]) => [name, value.trim()]));

    expect(relativeLuminance(map.get("--color-selected-strong")!)).toBeGreaterThan(relativeLuminance(map.get("--color-selected")!));

    const textHierarchy = [
      "--color-heading",
      "--color-text",
      "--color-secondary",
      "--color-muted",
      "--color-placeholder",
    ];
    const textLuminances = textHierarchy.map(name => relativeLuminance(map.get(name)!));
    for (let i = 1; i < textLuminances.length; i++) {
      expect(textLuminances[i - 1]).toBeGreaterThan(textLuminances[i]);
    }

    const surface = map.get("--color-surface")!;
    expect(contrastRatio(map.get("--color-heading")!, surface)).toBeGreaterThanOrEqual(12);
    expect(contrastRatio(map.get("--color-text")!, surface)).toBeGreaterThanOrEqual(10);
    expect(contrastRatio(map.get("--color-secondary")!, surface)).toBeGreaterThanOrEqual(7);
    expect(contrastRatio(map.get("--color-muted")!, surface)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-placeholder")!, map.get("--color-field-bg")!)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-placeholder")!, map.get("--color-composer")!)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-muted")!, map.get("--color-floating")!)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-code-comment")!, map.get("--color-inset")!)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-secondary")!, map.get("--color-selected-strong")!)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-secondary")!, map.get("--color-floating")!)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-heading")!, map.get("--color-selected-strong")!)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-heading")!, map.get("--color-brand")!)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(map.get("--color-heading")!, map.get("--color-brand-hover")!)).toBeGreaterThanOrEqual(4.5);
  });

  it("keeps light theme text legible on workspace, controls, dialogs and chart tiles", () => {
    const palette = (selector: string) => new Map([...extractCssBlock(tokensSource, selector)
      .matchAll(/^\s*(--[\w-]+)\s*:\s*(#[a-f0-9]{6});/gm)].map(([, name, value]) => [name, value]));
    const light = palette(':root[data-theme="light"]');
    const controls = palette(':root[data-theme="light"] .ui-kit');
    for (const color of ["heading", "text", "secondary", "muted"]) {
      for (const bg of ["panel", "surface", "floating", "aside", "field-bg", "composer", "selected", "selected-strong"]) {
        expect(contrastRatio(light.get("--color-" + color)!, light.get("--color-" + bg)!), color + " on " + bg).toBeGreaterThanOrEqual(4.5);
      }
    }
    for (let index = 1; index <= 7; index++) {
      expect(contrastRatio(light.get("--color-secondary")!, controls.get("--treemap-" + index)!)).toBeGreaterThanOrEqual(4.5);
    }
    expect(contrastRatio(controls.get("--inverse-fg")!, controls.get("--inverse")!)).toBeGreaterThanOrEqual(4.5);
  });

  it("provides distinct, readable avatar-tinted member name tokens for every avatar tint", () => {
    const rootBlock = tokensSource.split("@media")[0];
    const map = new Map([...rootBlock.matchAll(/^\s*(--[\w-]+)\s*:\s*([^;]+);/gm)].map(([, name, value]) => [name, value.trim()]));
    const panel = map.get("--color-panel")!;
    const surface = map.get("--color-surface")!;
    const bodyText = map.get("--color-text")!.toLowerCase();
    const headingText = map.get("--color-heading")!.toLowerCase();

    for (const tint of tints) {
      const tokenName = `--color-member-name-${tint.id}`;
      const value = map.get(tokenName);
      expect(value, `missing ${tokenName}`).toMatch(/^#[0-9a-f]{6}$/i);
      const rawAvatar = tint.color.length === 4
        ? `#${tint.color[1]}${tint.color[1]}${tint.color[2]}${tint.color[2]}${tint.color[3]}${tint.color[3]}`
        : tint.color;
      expect(value!.toLowerCase(), `${tokenName} must differ from avatar color`).not.toBe(rawAvatar.toLowerCase());
      expect(value!.toLowerCase(), `${tokenName} must differ from body text`).not.toBe(bodyText);
      expect(value!.toLowerCase(), `${tokenName} must differ from heading text`).not.toBe(headingText);
      expect(contrastRatio(value!, panel), `${tokenName} contrast on panel`).toBeGreaterThanOrEqual(7);
      expect(contrastRatio(value!, surface), `${tokenName} contrast on surface`).toBeGreaterThanOrEqual(7);
    }
  });

  it("distinguishes the current option from keyboard focus in native pickers", () => {
    const source = readFileSync(resolve(root, "ui/select.css"), "utf8").replace(/^  /gm, "");
    const option = "select.ui-select:not([multiple], [size]) option";
    const focus = "select:where(.ui-select):not([multiple], [size]) option:enabled:focus-visible";
    const checked = option + ":checked";
    expect(stylesSource).not.toContain("::picker(select)");
    expect(extractCssBlock(source, option + ":enabled:not(:checked):hover")).toContain("background: var(--color-hover)");
    expect(extractCssBlock(source, checked)).toContain("background: var(--color-code-bg)");
    expect(extractCssBlock(source, focus)).toContain("background: var(--color-selected-strong)");
    expect(source.indexOf(checked)).toBeGreaterThan(source.indexOf(focus));
    expect(extractCssBlock(source, option + ":enabled:focus-visible")).toContain("outline: 2px solid var(--select-text)");
    expect(extractCssBlock(source, option)).toContain("overflow-wrap: anywhere");
  });

  it("unifies right-panel disclosure groups without a second status selector", () => {
    const operationsSource = readFileSync(resolve(root, "features/operations/operations.css"), "utf8");
    const channelTodosSource = readFileSync(resolve(root, "features/chat/channel-todos.css"), "utf8");

    const toggleBlock = extractCssBlock(operationsSource, ".ops .ops-index .channel-todos-toggle");
    const summaryBlock = extractCssBlock(operationsSource, ".ops .task-group > summary");
    const baseToggleBlock = extractCssBlock(channelTodosSource, ".channel-todos > .channel-todos-toggle");

    for (const declaration of [
      "min-height: 28px;",
      "padding: 4px 8px;",
      "gap: 6px;",
      "border-radius: var(--radius-sm);",
      "font-size: var(--text-meta);",
      "font-weight: var(--weight-semibold);",
      "color: var(--color-muted);",
    ]) {
      expect(toggleBlock).toContain(declaration);
      expect(summaryBlock).toContain(declaration);
      expect(baseToggleBlock).toContain(declaration);
    }

    expect(extractCssBlock(operationsSource, ".ops .ops-index .channel-todos-toggle:hover:not(:disabled)")).toContain("color: var(--color-heading);");
    expect(extractCssBlock(operationsSource, ".ops .task-group > summary:hover")).toContain("color: var(--color-heading);");

    const chevron = ".ops .task-group > summary > .ui-accordion-chevron";
    const chevronBlock = extractCssBlock(operationsSource, chevron);
    expect(chevronBlock).toContain("order: -1;");
    expect(chevronBlock).toContain("width: 14px;");
    expect(chevronBlock).toContain("height: 14px;");
    expect(chevronBlock).toContain("margin-inline: 0;");
    expect(chevronBlock).toContain("transform: rotate(-90deg);");
    expect(extractCssBlock(operationsSource, ".ops .task-group[open] > summary > .ui-accordion-chevron")).toContain("transform: rotate(0deg);");
    const stroke = extractCssBlock(operationsSource, chevron + " path");
    expect(stroke).toContain("stroke-width: 1.5px;");
    expect(stroke).toContain("vector-effect: non-scaling-stroke;");
    expect(operationsSource).not.toContain(".task-group > summary::after");

    expect(operationsSource).not.toContain(".task-list-toolbar select");
  });

  it("applies the neutral dark panel hierarchy and 44px top rail to workspace settings", () => {
    const shellSource = readFileSync(resolve(root, "shell/shell.css"), "utf8");
    const operationsSource = readFileSync(resolve(root, "features/operations/operations.css"), "utf8");

    expect(extractCssBlock(shellSource, ".ws-settings")).toContain("background: var(--color-panel);");
    expect(extractCssBlock(shellSource, ".ws-settings")).toContain("grid-template-columns: var(--settings-nav-width) minmax(0, 1fr);");
    expect(extractCssBlock(shellSource, ".ws-settings > header")).toContain("height: var(--header-height);");
    const navBlock = extractCssBlock(shellSource, ".ws-settings-nav");
    expect(navBlock).toContain("width: var(--settings-nav-width);");
    expect(navBlock).toContain("background: var(--color-aside);");
    expect(navBlock).toContain("border-right: var(--border-rule);");
    expect(extractCssBlock(shellSource, ".settings-identity")).toContain("height: var(--header-height);");

    const providerHeading = extractCssBlock(operationsSource, ".ops-provider-group-head > h3");
    expect(providerHeading).toContain("font-size: var(--text-compact);");
    const providerIcon = extractCssBlock(operationsSource, ".ops-provider-icon");
    expect(providerIcon).toContain("background: transparent;");
    expect(providerIcon).toContain("border: 0;");
    expect(providerIcon).toContain("border-radius: var(--radius-sm);");
    expect(operationsSource).not.toContain(".ops-provider-mark");
  });

  it("defines a progressive concentric radius ladder with superellipse enhancement and round fallback", () => {
    const parsePx = (value: string | undefined, label: string): number => {
      expect(value, `missing ${label}`).toMatch(/^\d+px$/);
      return Number.parseInt(value!, 10);
    };

    const rootBlock = tokensSource.split("@media")[0];
    const baseMap = new Map(
      [...rootBlock.matchAll(/^\s*(--[\w-]+)\s*:\s*([^;]+);/gm)].map(([, name, value]) => [name, value.trim()]),
    );
    expect(baseMap.get("--corner-shape")).toBe("round");

    const baseXs = parsePx(baseMap.get("--radius-xs"), "base --radius-xs");
    const baseSm = parsePx(baseMap.get("--radius-sm"), "base --radius-sm");
    const baseControl = parsePx(baseMap.get("--radius-control"), "base --radius-control");
    const baseCard = parsePx(baseMap.get("--radius-card"), "base --radius-card");
    const baseOverlay = parsePx(baseMap.get("--radius-overlay"), "base --radius-overlay");
    const baseSurface = parsePx(baseMap.get("--radius-surface"), "base --radius-surface");
    const baseModal = parsePx(baseMap.get("--radius-modal"), "base --radius-modal");
    const basePill = parsePx(baseMap.get("--radius-pill"), "base --radius-pill");

    expect(baseXs).toBeLessThan(baseSm);
    expect(baseSm).toBeLessThan(baseControl);
    expect(baseControl).toBeLessThan(baseCard);
    expect(baseCard).toBeLessThan(baseOverlay);
    expect(baseOverlay).toBeLessThan(baseSurface);
    expect(baseSurface).toBeLessThanOrEqual(baseModal);
    expect(baseModal).toBeLessThan(basePill);
    expect(baseCard - 6).toBe(baseControl);
    expect(baseOverlay - 8).toBe(baseControl);
    expect(baseSurface - 6).toBe(baseCard);

    const supportsMatch = tokensSource.match(
      /@supports\s*\(corner-shape:\s*superellipse\(1\.5\)\)\s*\{\s*:root\s*\{([^}]*)\}\s*\}/,
    );
    expect(supportsMatch, "missing @supports (corner-shape: superellipse(1.5)) block").not.toBeNull();
    const superMap = new Map(
      [...supportsMatch![1].matchAll(/^\s*(--[\w-]+)\s*:\s*([^;]+);/gm)].map(([, name, value]) => [name, value.trim()]),
    );
    expect(superMap.get("--corner-shape")).toBe("superellipse(1.5)");

    const superXs = parsePx(superMap.get("--radius-xs"), "superellipse --radius-xs");
    const superSm = parsePx(superMap.get("--radius-sm"), "superellipse --radius-sm");
    const superControl = parsePx(superMap.get("--radius-control"), "superellipse --radius-control");
    const superCard = parsePx(superMap.get("--radius-card"), "superellipse --radius-card");
    const superOverlay = parsePx(superMap.get("--radius-overlay"), "superellipse --radius-overlay");
    const superSurface = parsePx(superMap.get("--radius-surface"), "superellipse --radius-surface");
    const superModal = parsePx(superMap.get("--radius-modal"), "superellipse --radius-modal");

    expect([superXs, superSm, superControl, superCard, superOverlay, superSurface, superModal]).toEqual([
      5, 8, 10, 16, 18, 22, 24,
    ]);
    expect(superXs).toBeLessThan(superSm);
    expect(superSm).toBeLessThan(superControl);
    expect(superControl).toBeLessThan(superCard);
    expect(superCard).toBeLessThan(superOverlay);
    expect(superOverlay).toBeLessThan(superSurface);
    expect(superSurface).toBeLessThan(superModal);
    expect(superCard - 6).toBe(superControl);
    expect(superOverlay - 8).toBe(superControl);
    expect(superSurface - 6).toBe(superCard);
    expect(superModal - 8).toBe(superCard);
  });

  it("applies base corner-shape inheritance, round exemptions, token-only radii, and concentric picker nesting in styles.css", () => {
    const cleanStyles = stripComments(stylesSource);
    expect(extractCssBlock(cleanStyles, ":where(*)")).toContain("corner-shape: var(--corner-shape);");
    expect(extractCssBlock(cleanStyles, "*::before, *::after")).toContain("corner-shape: inherit;");
    expect(cleanStyles).not.toMatch(/:where\([^)]*::(?:before|after)/);
    expect(extractCssBlock(cleanStyles, ":where(dialog)")).toContain("border-radius: var(--radius-modal);");
    expect(extractCssBlock(cleanStyles, ".ui-dialog")).toContain("border-radius: var(--radius-modal);");

    const pickerPanel = extractCssBlock(cleanStyles, ".picker-panel");
    expect(pickerPanel).toContain("padding: 5px;");
    expect(pickerPanel).toContain("border: var(--border-strong);");
    expect(pickerPanel).toContain("border-radius: var(--radius-card);");
    expect(extractCssBlock(cleanStyles, ".picker-panel [role=option]")).toContain(
      "border-radius: calc(var(--radius-card) - 6px);",
    );

    const allowedPart = (part: string): boolean => {
      if (part === "0" || part === "inherit" || part === "50%") return true;
      if (/^var\(--radius-[\w-]+\)$/.test(part)) return true;
      return /^(?:calc|min|max|clamp)\(/.test(part) && part.includes("var(--radius-");
    };

    let exemptedBlocks = 0;
    for (const [, selector, body] of cleanStyles.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      const decls = body.split(";").map(entry => entry.trim()).filter(Boolean);
      let needsRound = false;
      let hasRound = false;
      for (const decl of decls) {
        const cornerMatch = decl.match(/^corner-shape\s*:\s*(.+)$/);
        if (cornerMatch && cornerMatch[1].trim() === "round") {
          hasRound = true;
        }
        const radiusMatch = decl.match(/^border(?:-[a-z-]+)?-radius\s*:\s*(.+)$/);
        if (!radiusMatch) continue;
        const value = radiusMatch[1].replace(/\s+/g, " ").trim();
        let depth = 0;
        let token = "";
        const parts: string[] = [];
        for (const ch of value) {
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
        expect(parts.every(allowedPart), `raw border-radius in styles.css (${selector.trim()}): ${value}`).toBe(true);
        if (/\b50%/.test(value) || value.includes("var(--radius-pill)")) {
          needsRound = true;
        }
      }
      if (needsRound) {
        exemptedBlocks++;
        expect(hasRound, `missing corner-shape: round in styles.css (${selector.trim()})`).toBe(true);
      }
    }
    expect(exemptedBlocks).toBeGreaterThanOrEqual(2);
  });

  it("maps all radius tokens in ui/components.css and exempts rounded-full from superellipse", () => {
    const componentsSource = stripComments(readFileSync(resolve(root, "ui/components.css"), "utf8"));
    const themeBlock = extractCssBlock(componentsSource, "@theme inline");
    for (const step of ["xs", "sm", "control", "card", "overlay", "surface", "modal", "pill"]) {
      expect(themeBlock).toContain(`--radius-ui-${step}: var(--radius-${step});`);
    }

    const scopeStart = componentsSource.indexOf("@scope (*) to (:scope > :not(.ui-kit))");
    const utilitiesIndex = componentsSource.indexOf("@tailwind utilities source(none);", scopeStart);
    const roundedFullMatch = componentsSource.match(/\.rounded-full\s*\{([^}]*)\}/);
    expect(scopeStart).toBeGreaterThan(-1);
    expect(utilitiesIndex).toBeGreaterThan(scopeStart);
    expect(roundedFullMatch, "missing .rounded-full corner-shape exemption").not.toBeNull();
    expect(roundedFullMatch!.index!).toBeGreaterThan(utilitiesIndex);
    expect(roundedFullMatch![1]).toMatch(/\bcorner-shape\s*:\s*round\b/);
  });
});
