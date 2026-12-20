import { createContext, useContext, useEffect, useMemo, useReducer, type ReactNode } from "react";
import { avatarKey, readAppearance, type Appearance } from "./portraits/appearance";
import type { Member } from "./api/types";
import { Portrait, type AvatarMood } from "./portraits/Portrait";

export { Portrait, type AvatarMood };
export { defaultAppearance, readAppearance, readAvatarDraft, resolveAppearance, saveAppearance, shapes, tints, type Appearance } from "./portraits/appearance";

type Identity = Appearance & { suffix?: string };
const Identities = createContext<ReadonlyMap<string, Identity>>(new Map());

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

export function MemberName({ id, children, distinguish }: { id?: string; children: ReactNode; distinguish?: boolean }) {
  const identity = useIdentity(id ?? "");
  return <strong>
    {children}{distinguish && identity.suffix && ` · ${identity.suffix}`}
  </strong>;
}

export function Avatar({ id, size = 40, kind = "member", mood }: { id: string; size?: number; kind?: "member" | "user" | "system"; mood?: AvatarMood }) {
  const identity = useIdentity(id);
  if (kind === "member") return <Portrait appearance={identity} size={size} mood={mood} seed={id} />;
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
