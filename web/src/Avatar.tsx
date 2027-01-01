import { t } from "./i18n/ui";
import { createContext, useContext, useEffect, useMemo, useReducer, useState, type ReactNode, type Ref } from "react";
import { createPlayback, Playback } from "./portraits/playback";
import { avatarKey, readAppearance, resolveAppearance, storedAppearance, type Appearance } from "./portraits/appearance";
import type { DirectChat, Member } from "./api/types";
import { Icon } from "./Icon";
import { memberLabels } from "./memberLabels";
import { Portrait, type AvatarMood } from "./portraits/Portrait";
import "./avatar-group.css";

export { Portrait, type AvatarMood };
export { defaultAppearance, readAppearance, readAvatarDraft, resolveAppearance, saveAppearance, shapes, storedAppearance, tints, type Appearance } from "./portraits/appearance";

type Identity = Appearance & { suffix?: string; identifier?: string };
const Identities = createContext<ReadonlyMap<string, Identity>>(new Map());

export function MemberIdentities({ members, direct, chats, children }: {
  members: Member[]; direct?: DirectChat; chats?: DirectChat[]; children: ReactNode;
}) {
  const [playback] = useState(createPlayback);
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
    const assigned = new Map<string, Identity>();
    const labels = memberLabels(members);
    for (const { id, bot_id, avatar } of members) {
      const { suffix, identifier } = labels.get(id)!;
      const appearance = bot_id ? resolveAppearance(storedAppearance(bot_id, avatar)) : readAppearance(id);
      assigned.set(id, { ...appearance, suffix, identifier });
    }
    if (direct) {
      assigned.set(direct.bot_id, resolveAppearance(storedAppearance(direct.bot_id, direct.bot_avatar)));
      for (const chat of chats ?? []) {
        if (chat.handoff && !assigned.has(chat.bot_id)) {
          assigned.set(chat.bot_id, resolveAppearance(storedAppearance(chat.bot_id, chat.bot_avatar)));
        }
      }
    }
    return assigned;
  }, [members, direct, chats, revision]);
  return <Identities value={identities}><Playback value={playback}>{children}</Playback></Identities>;
}

export function useIdentity(id: string): Identity {
  const identities = useContext(Identities);
  return useMemo(() => identities.get(id) ?? readAppearance(id), [identities, id]);
}

export function MemberName({ id, children, distinguish, tinted }: {
  id?: string; children: ReactNode; distinguish?: boolean; tinted?: boolean;
}) {
  const identity = useIdentity(id ?? "");
  return <strong data-member-tint={tinted && id ? identity.tint.id : undefined}>
    {children}{distinguish && identity.suffix && ` ${identity.suffix}`}
  </strong>;
}

export function AdminMark() {
  return <span className="admin-mark" role="img" aria-label={t("管理员")} data-tip={t("管理员")}>
    <Icon name="crown" size={14} />
  </span>;
}

type AvatarPerson = {
  id: string;
  kind?: "member" | "user" | "system";
  mood?: AvatarMood;
  once?: boolean | string;
};

export function Avatar({ id, size = 40, kind = "member", mood, pointer, once }: AvatarPerson & {
  size?: number; pointer?: { x: number; y: number } | null;
}) {
  const identity = useIdentity(id);
  if (kind === "member") return <Portrait appearance={identity} size={size} mood={mood} seed={id} pointer={pointer} once={once} />;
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

export function AvatarGroup({ people, size = 32, max = 4, ref }: {
  ref?: Ref<HTMLSpanElement>;
  people: readonly (AvatarPerson & { name?: string })[]; size?: number; max?: number;
}) {
  if (!people.length) return null;
  const visible = people.slice(0, max);
  const extra = people.length - visible.length;
  const center = (visible.length + Number(extra > 0) - 1) / 2;
  const position = (index: number) => ({ transform: `translateX(calc(${index - center} * var(--avatar-spread)))` });
  return <span ref={ref} className="avatar-group" data-tip-group aria-hidden="true" style={{ fontSize: size }}>
    {visible.map(({ name, ...person }, index) =>
      <span key={person.id} data-avatar-id={person.id} className="avatar-group-face" data-avatar-name={name} data-kind={person.kind} style={position(index)}>
        <Avatar {...person} size={size} />
      </span>)}
    {extra > 0 && <span className="avatar-group-count" style={position(visible.length)}>
      <span>+{extra}</span>
    </span>}
  </span>;
}
