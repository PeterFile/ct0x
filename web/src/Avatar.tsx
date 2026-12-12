import { createContext, useContext, useMemo, type ReactNode } from "react";
import type { Member } from "./api/types";

function identityHash(id: string) {
  let hash = 0;
  for (const char of id) hash = (hash * 31 + char.codePointAt(0)!) | 0;
  return hash >>> 0;
}

const emblems = [
  { color: "#75d9b1", art: <>
    <path d="M20 4 9 18h5L5 29h12v6h6v-6h12l-9-11h5Z" />
    <path d="M20 4v14H9Zm0 14v11H5Z" fill="#326757" />
    <circle cx="30" cy="10" r="3" fill="white" />
  </> },
  { color: "#c5aaff", art: <>
    <path d="M29 28A14 14 0 0 1 16 6a15 15 0 1 0 13 22Z" />
    <path d="m26 6 2.6 6.4L35 15l-6.4 2.6L26 24l-2.6-6.4L17 15l6.4-2.6Z" fill="white" />
  </> },
  { color: "#ffac84", art: <>
    <path d="M6 8q6 1 10 5 4-1 8 0 4-4 10-5l-1 12c3 18-29 18-26 0Z" />
    <path d="M14 21v3m12-3v3" stroke="white" strokeWidth="3" strokeLinecap="round" />
    <path d="M18 25h4l-2 2Z" fill="#ffac84" />
  </> },
  { color: "#b4df83", art: <>
    <path d="M8 22C6 9 21 11 31 6c5 18-4 30-19 25L7 36l-3-3 23-20-17 10Z" />
    <path d="m13 26 7-6-1 6Z" fill="white" />
  </> },
  { color: "#ff98b8", art: <>
    <path d="M20 9C26-1 36 7 31 16c11 4 4 16-5 13-1 11-15 8-14-2C0 30 0 15 10 14 8 4 18 2 20 9Z" />
    <circle cx="20" cy="20" r="6" fill="#ffda88" />
  </> },
  { color: "#f6d376", art: <>
    <path d="m20 4 5 10 11 2-8 8 2 11-10-6-10 6 2-11-8-8 11-2Z" />
    <path d="M16 19v3m8-3v3" stroke="white" strokeWidth="2.8" strokeLinecap="round" />
  </> },
  { color: "#82caff", art: <>
    <path d="M5 22c-1-11 16-15 22-1 0-5 0-7-4-11q6-1 9 4l5-2C37 33 8 39 5 22Z" />
    <path d="M6 25q9 5 24-2C26 33 10 35 6 25Z" fill="white" />
    <circle cx="12" cy="20" r="2" fill="white" />
  </> },
  { color: "#e9a2ed", art: <>
    <path d="M20 6C10 6 3 14 4 21q0 3 5 3h6l-2 7q-1 4 7 4t7-4l-2-7h6q5 0 5-3C37 14 30 6 20 6Z" />
    <g fill="white"><circle cx="13" cy="16" r="3" /><circle cx="24" cy="13" r="3.5" /><circle cx="29" cy="19" r="1.8" /></g>
  </> },
];

type Identity = { art: ReactNode; color: string; suffix?: string };
const Identities = createContext<ReadonlyMap<string, Identity>>(new Map());

export function MemberIdentities({ members, children }: { members: Member[]; children: ReactNode }) {
  const identities = useMemo(() => {
    const ordered = [...members].sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
    const names = new Map<string, number>();
    for (const { name = "" } of ordered) names.set(name, (names.get(name) ?? 0) + 1);
    const assigned = new Map<string, Identity>();
    const taken = new Set<number>();
    for (const { id, name = "", role } of ordered) {
      if (taken.size === emblems.length) taken.clear();
      let index = identityHash(id) % emblems.length;
      while (taken.has(index)) index = (index + 1) % emblems.length;
      taken.add(index);
      const cycle = Math.floor(assigned.size / emblems.length);
      assigned.set(id, {
        art: emblems[index].art,
        color: emblems[(index + cycle) % emblems.length].color,
        suffix: (names.get(name) ?? 0) > 1 ? role || id.slice(0, 6) : undefined,
      });
    }
    return assigned;
  }, [members]);
  return <Identities value={identities}>{children}</Identities>;
}

function useIdentity(id: string): Identity {
  return useContext(Identities).get(id) ?? emblems[identityHash(id) % emblems.length];
}

export function MemberName({ id, children, distinguish }: { id?: string; children: ReactNode; distinguish?: boolean }) {
  const identity = useIdentity(id ?? "");
  return <strong style={{ color: id ? identity.color : undefined }}>
    {children}{distinguish && identity.suffix && ` · ${identity.suffix}`}
  </strong>;
}

export function Avatar({ id, size = 40, kind = "member" }: { id: string; size?: number; kind?: "member" | "user" | "system" }) {
  const identity = useIdentity(id);
  const color = kind === "user" ? "#6571ef" : kind === "system" ? "#596379" : identity.color;
  return <svg width={size} height={size} viewBox="0 0 40 40" aria-hidden="true" className="avatar-art">
    <circle cx="20" cy="20" r="20" fill={color} />
    {kind === "member" ? <g fill="#1b2335">{identity.art}</g> : kind === "user" ? <>
      <path d="M1 32Q6 22 5 15C4 5 13 1 20 8c12-6 17 1 16 10l2 11-6 7H8Z" fill="#434bab"/>
      <path d="M6 29C6 19 10 14 15 15q7 0 9-5 11 6 10 19-13 10-28 0" fill="#f8f8ff"/>
      <path d="M14 22v3m11-3v3" stroke="#303575" strokeLinecap="round" strokeWidth="3"/>
      <path d="M9 27h4m14 0h4" stroke="#ffaba7" strokeWidth="2"/>
    </> : <path fill="#fff" d="M20 6c2 10 4 12 14 14-10 2-12 4-14 14-2-10-4-12-14-14 10-2 12-4 14-14" />}
  </svg>;
}
