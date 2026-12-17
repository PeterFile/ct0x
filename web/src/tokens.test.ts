import { readdirSync, readFileSync } from "node:fs";
import { relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";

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

  it("scopes danger hover to buttons and excludes range inputs from text-field borders", () => {
    expect(stylesSource).not.toMatch(/^\.danger:hover/m);
    expect(stylesSource).toContain("button.danger:hover:not(:disabled)");
    expect(stylesSource).toContain("[type=range]");
  });
});
