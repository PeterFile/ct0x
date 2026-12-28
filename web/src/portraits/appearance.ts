import { readLocal, removeLocal, writeLocal } from "../api/client";

export const shapes = [
  { id: "blob", name: "圆团" },
  { id: "pebble", name: "卵石" },
  { id: "bean", name: "豆子" },
  { id: "egg", name: "鸡蛋" },
  { id: "squircle", name: "圆角方块" },
  { id: "tablet", name: "药片" },
  { id: "capsule", name: "胶囊" },
  { id: "cylinder", name: "圆柱" },
  { id: "hex", name: "六边形" },
  { id: "gem", name: "宝石" },
  { id: "crystal", name: "水晶" },
  { id: "wedge", name: "小山" },
  { id: "shield", name: "盾牌" },
  { id: "dome", name: "圆顶" },
  { id: "arch", name: "拱门" },
  { id: "cloud", name: "云朵" },
  { id: "teardrop", name: "水滴" },
  { id: "leaf", name: "叶子" },
  { id: "square", name: "方块" },
  { id: "sparkle", name: "星芒" },
  { id: "clover", name: "四叶草" },
  { id: "flower", name: "花瓣" },
  { id: "heart", name: "爱心" },
  { id: "house", name: "小屋" },
  { id: "star", name: "星星" },
  { id: "pumpkin", name: "南瓜" }
] as const;
const pumpkinTint = { id: "orange", name: "橙色", color: "#FF6700" } as const;
export const tints = [
  { id: "black", name: "黑色", color: "#000" },
  { id: "brown", name: "棕色", color: "#936439" },
  { id: "red", name: "红色", color: "#FF263C" },
  pumpkinTint,
  { id: "yellow", name: "金黄", color: "#FF9800" },
  { id: "green", name: "绿色", color: "#00C972" },
  { id: "cyan", name: "青色", color: "#00BCA6" },
  { id: "blue", name: "蓝色", color: "#1084FE" },
  { id: "violet", name: "紫色", color: "#9159FE" },
  { id: "magenta", name: "玫红", color: "#FF309B" },
  { id: "gray", name: "灰色", color: "#777777" }
] as const;

export type Appearance = { shape: typeof shapes[number]; tint: typeof tints[number] };
export const avatarKey = "aw:v1:avatar:";

const defaultShapeIds: Appearance["shape"]["id"][] = [
  "blob", "pebble", "squircle", "tablet", "wedge", "hex", "cloud", "teardrop",
];
const defaultShapes = defaultShapeIds.map(id => shapes.find(shape => shape.id === id)!);
const defaultTints = tints.filter(tint => tint.id !== "black");

function avalanche(hash: number) {
  let value = Math.imul(hash ^ (hash >>> 16), 73244475);
  value = Math.imul(value ^ (value >>> 13), 3266489909);
  return (value ^ (value >>> 16)) >>> 0;
}

function mulberry32(seed: number) {
  let value = seed + 0x6d2b79f5;
  value = Math.imul(value ^ (value >>> 15), value | 1);
  value ^= value + Math.imul(value ^ (value >>> 7), value | 61);
  return ((value ^ (value >>> 14)) >>> 0) / 4294967296;
}

export function defaultAppearance(id: string): Appearance {
  let hash = 2166136261;
  for (let i = 0; i < id.length; i++) hash = Math.imul(hash ^ id.charCodeAt(i), 16777619);
  return {
    shape: defaultShapes[avalanche(hash) % defaultShapes.length],
    tint: defaultTints[Math.floor(mulberry32(hash) * defaultTints.length)],
  };
}

const legacyShapes: Record<string, Appearance["shape"]["id"]> = {
  orbit: "blob", ears: "squircle", peak: "wedge", spark: "star", box: "tablet", bud: "leaf",
};
const legacyTints: Record<string, Appearance["tint"]["id"]> = {
  mint: "cyan", lime: "green", pink: "magenta", lilac: "violet",
};

function optionId(value: unknown, aliases: Record<string, string>) {
  if (typeof value === "string") return aliases[value] ?? value;
}

export function readAvatarDraft(id: string): Appearance {
  return storedAppearance(id, readLocal<{ shape?: unknown; tint?: unknown } | null>(avatarKey + id, null));
}

export function storedAppearance(id: string, value?: { shape?: unknown; tint?: unknown } | null): Appearance {
  const initial = defaultAppearance(id);
  if (!value) return initial;
  const shape = optionId(value.shape, legacyShapes);
  const tint = optionId(value.tint, legacyTints);
  return {
    shape: shapes.find(item => item.id === shape) ?? initial.shape,
    tint: tints.find(item => item.id === tint) ?? initial.tint,
  };
}

export function resolveAppearance(draft: Appearance): Appearance {
  return draft.shape.id === "pumpkin" ? { shape: draft.shape, tint: pumpkinTint } : draft;
}

export function readAppearance(id: string): Appearance {
  return resolveAppearance(readAvatarDraft(id));
}

export function saveAppearance(id: string, { shape, tint }: Appearance) {
  const initial = defaultAppearance(id);
  if (shape === initial.shape && tint === initial.tint) removeLocal(avatarKey + id);
  else writeLocal(avatarKey + id, { shape: shape.id, tint: tint.id });
  window.dispatchEvent(new Event("aw:avatar"));
}
