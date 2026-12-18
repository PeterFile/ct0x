import { createContext, useContext, useEffect, useMemo, useReducer, type ReactNode } from "react";
import { readLocal, writeLocal } from "./api/client";
import type { Member } from "./api/types";

export const shapes = [
  { id: "orbit", name: "星环", body: "M20 8a13 13 0 1 1 0 26 13 13 0 0 1 0-26ZM7 21l-4 2 1 5 5-1Zm26 0 4-5-2-3-4 2Z" },
  { id: "ears", name: "尖耳", body: "M6 10Q6 6 10 8l6 4q4-1 8 0l6-4q4-2 4 2v14c0 13-28 13-28 0Z" },
  { id: "peak", name: "小山", body: "M15 8q5-8 10 0l10 17q4 8-5 8H10q-9 0-5-8Z" },
  { id: "cloud", name: "云朵", body: "M10 14C12 2 28 2 30 14c10 1 10 17-1 17H11C0 31 0 15 10 14" },
  { id: "spark", name: "闪星", body: "M17 6q3-6 6 0l4 6 6 1q6 1 2 6l-4 5 1 6q1 6-5 4l-7-3-7 3q-6 2-5-4l1-6-4-5q-4-5 2-6l6-1Z" },
  { id: "box", name: "天线", body: "M18 13V9a3.5 3.5 0 1 1 4 0v4h7q5 0 5 5v9q0 5-5 5H11q-5 0-5-5v-9q0-5 5-5Z" },
  { id: "bud", name: "嫩芽", body: "M20 11Q11 12 10 4q7-1 10 5 2-6 9-5 0 6-7 7c16 1 17 23-2 23S2 11 20 11Z" },
  { id: "flower", name: "花瓣", body: "M20 9c7-10 20 1 13 9 10 7-1 19-9 13-2 8-15 5-14-3C-2 28 1 13 9 14 8 4 17 3 20 9Z" }
] as const;
export const tints = [
  { id: "mint", name: "薄荷绿", color: "#75d9b1" },
  { id: "violet", name: "藤紫", color: "#c5aaff" },
  { id: "orange", name: "杏橙", color: "#ffac84" },
  { id: "lime", name: "青柠", color: "#b4df83" },
  { id: "pink", name: "桃粉", color: "#ff98b8" },
  { id: "yellow", name: "麦黄", color: "#f6d376" },
  { id: "blue", name: "天蓝", color: "#82caff" },
  { id: "lilac", name: "丁香紫", color: "#e9a2ed" }
] as const;

export type Appearance = { shape: typeof shapes[number]; tint: typeof tints[number] };
type Identity = Appearance & { suffix?: string };
const Identities = createContext<ReadonlyMap<string, Identity>>(new Map());
const avatarKey = "aw:v1:avatar:";

export function defaultAppearance(id: string): Appearance {
  let hash = 2166136261;
  for (const char of id) hash = Math.imul(hash ^ char.codePointAt(0)!, 16777619);
  return { shape: shapes[(hash >>> 0) % shapes.length], tint: tints[(hash >>> 24) % tints.length] };
}

export function readAppearance(id: string): Appearance {
  const value = readLocal<{ shape?: string; tint?: string } | null>(avatarKey + id, null);
  const shape = shapes.find(item => item.id === value?.shape);
  const tint = tints.find(item => item.id === value?.tint);
  return shape && tint ? { shape, tint } : defaultAppearance(id);
}

export function saveAppearance(id: string, { shape, tint }: Appearance) {
  const initial = defaultAppearance(id);
  if (shape === initial.shape && tint === initial.tint) localStorage.removeItem(avatarKey + id);
  else writeLocal(avatarKey + id, { shape: shape.id, tint: tint.id });
  window.dispatchEvent(new Event("aw:avatar"));
}

export function MemberIdentities({ members, children }: { members: Member[]; children: ReactNode }) {
  const [revision, refresh] = useReducer(value => value + 1, 0);
  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (!event.key || event.key.startsWith(avatarKey)) refresh();
    };
    window.addEventListener("storage", onStorage);
    window.addEventListener("aw:avatar", refresh);
    return () => {
      window.removeEventListener("storage", onStorage);
      window.removeEventListener("aw:avatar", refresh);
    };
  }, []);
  const identities = useMemo(() => {
    const names = new Map<string, number>();
    for (const { name = "" } of members) names.set(name, (names.get(name) ?? 0) + 1);
    const assigned = new Map<string, Identity>();
    for (const { id, name = "", role } of members) {
      assigned.set(id, {
        ...readAppearance(id),
        suffix: (names.get(name) ?? 0) > 1 ? role || id.slice(0, 6) : undefined,
      });
    }
    return assigned;
  }, [members, revision]);
  return <Identities value={identities}>{children}</Identities>;
}

export function useIdentity(id: string): Identity {
  const identities = useContext(Identities);
  return useMemo(() => identities.get(id) ?? readAppearance(id), [identities, id]);
}

const faces = {
  idle: ["M15 19v4m10-4v4", "M18 26q2 2 4 0"],
  thinking: ["M16 17v4m10-4v4", "M19 25h4", "M35 12a4 4 0 1 1-4-4", "#fee292"],
  working: ["M13 19l4 2m10-2-4 2", "M18 26h4", "M35 12a4 4 0 1 1-4-4", "#fee292"],
  responding: ["M15 19v3m10-3v3", "M18 25q2 5 4 0Z", "M35 12a4 4 0 1 1-4-4", "#fee292"],
  waiting: ["M13 22h4m6 0h4", "M18 26h4"],
  question: ["M15 17v5m10-5v5", "M18 26a2 2 0 1 1 4 0 2 2 0 1 1-4 0", "M31 9v4m0 3v.2", "#fee292"],
  blocked: ["M13 22l4-3m10 3-4-3", "M17 27q3-3 6 0", "M27 12h8", "#ff9c96"],
  completed: ["M13 21q2-5 4 0m6 0q2-5 4 0", "M16 25q4 5 8 0", "M27 12l3 3 5-6", "#79e6ac"],
  unknown: ["M15 21h.1m10 0h.1", "M18 26h4", "M28 10q3-4 6 0 0 2-3 3m0 3v.2", "#d2d8e3"],
} as const;
export type AvatarMood = keyof typeof faces;

export function Portrait({ appearance: { shape, tint }, size, mood }: { appearance: Appearance; size: number; mood?: AvatarMood }) {
  const [eyes, mouth, mark, color] = faces[mood ?? "idle"];
  return <svg width={size} height={size} viewBox="0 0 40 40" aria-hidden="true" className="avatar-art" data-mood={mood} fill={tint.color}>
    <circle cx="20" cy="20" r="20" opacity=".14" />
    <g className="avatar-figure">
      <path d={shape.body} />
      <g fill="none" stroke="#182034" strokeLinecap="round">
        <path className="avatar-eyes" d={eyes} strokeWidth="3.6" />
        <path className="avatar-mouth" d={mouth} strokeWidth="1.9" />
      </g>
    </g>
    {mark && <g className="avatar-mark" transform="translate(0 19)">
      <circle cx="31" cy="12" r="8" fill="#242535" />
      <path strokeLinecap="round" fill="none" strokeWidth="2.5" stroke={color} d={mark} />
    </g>}
  </svg>;
}

export function MemberName({ id, children, distinguish }: { id?: string; children: ReactNode; distinguish?: boolean }) {
  const identity = useIdentity(id ?? "");
  return <strong style={{ color: id ? identity.tint.color : undefined }}>
    {children}{distinguish && identity.suffix && ` · ${identity.suffix}`}
  </strong>;
}

export function Avatar({ id, size = 40, kind = "member", mood }: { id: string; size?: number; kind?: "member" | "user" | "system"; mood?: AvatarMood }) {
  const identity = useIdentity(id);
  if (kind === "member") return <Portrait appearance={identity} size={size} mood={mood} />;
  const color = kind === "user" ? "#6571ef" : "#596379";
  return <svg width={size} height={size} viewBox="0 0 40 40" aria-hidden="true" className="avatar-art">
    <circle cx="20" cy="20" r="20" fill={color} />
    {kind === "user" ? <>
      <path d="M1 32Q6 22 5 15C4 5 13 1 20 8c12-6 17 1 16 10l2 11-6 7H8Z" fill="#434bab"/>
      <path d="M6 29C6 19 10 14 15 15q7 0 9-5 11 6 10 19-13 10-28 0" fill="#f8f8ff"/>
      <path d="M14 22v3m11-3v3" stroke="#303575" strokeLinecap="round" strokeWidth="3"/>
      <path d="M9 27h4m14 0h4" stroke="#ffaba7" strokeWidth="2"/>
    </> : <path fill="#fff" d="M20 6c2 10 4 12 14 14-10 2-12 4-14 14-2-10-4-12-14-14 10-2 12-4 14-14" />}
  </svg>;
}
