import type { Member } from "../../api/types";
import { t } from "../../i18n/chat";
import { memberLabels } from "../../memberLabels";
import { recipientNames } from "./mentions";

export type ChatAuthor = { name: string; description: string };

function key(text: string) {
  return text.normalize("NFKC").trim().replace(/\s+/gu, " ").toLowerCase();
}

function distinguish(name: string, id: string, peers: string[], taken: Set<string>) {
  for (let size = Math.min(6, id.length); size <= id.length; size++) {
    const suffix = id.slice(-size);
    const candidate = name + " " + suffix;
    if (!taken.has(key(candidate)) && !peers.some(other => other !== id && other.endsWith(suffix))) return candidate;
  }
  let separator = " · ";
  while (taken.has(key(name + separator + id))) separator += "· ";
  return name + separator + id;
}

export function chatNames(members: Member[]) {
  const recipients = recipientNames(members);
  const authors = new Map<string, ChatAuthor>();
  const bots = members.filter(member => member.bot_id);
  if (!bots.length) return { recipients, authors };

  const identities = bots.length === members.length ? undefined : memberLabels(members);
  const counts = new Map<string, number>();
  const reserved = new Set<string>();
  for (const member of members) {
    const name = member.name?.trim() || t("成员");
    const base = key(name);
    counts.set(base, (counts.get(base) ?? 0) + 1);
    if (!member.bot_id) {
      reserved.add(base);
      reserved.add(key(recipients.get(member.id)!.recipient));
      const suffix = identities?.get(member.id)?.suffix;
      if (suffix) reserved.add(key(name + " " + suffix));
    }
  }

  const groups = new Map<string, string[]>();
  for (const member of bots) {
    const name = member.name?.trim() || t("成员");
    const label = member.status === "left" && counts.get(key(name))! > 1 ? t("{0}（已退出）", name) : name;
    const base = key(label);
    if (label !== name && counts.has(base)) reserved.add(base);
    const group = groups.get(base) ?? [];
    group.push(member.id);
    groups.set(base, group);
    authors.set(member.id, { name: label, description: t("成员 {0}", member.id) });
  }

  const taken = new Set([...reserved, ...counts.keys(), ...groups.keys()]);
  for (const base of [...groups.keys()].sort()) {
    const ids = groups.get(base)!;
    if (ids.length === 1 && !reserved.has(base)) continue;
    for (const id of ids.sort()) {
      const author = authors.get(id)!;
      author.name = distinguish(author.name, id, ids, taken);
      taken.add(key(author.name));
    }
  }
  return { recipients, authors };
}
