import { t } from "./i18n/members";
import type { Member } from "./api/types";

export function memberLabels(members: Member[]) {
  const counts = new Map<string, number>();
  const names = new Map<string, number>();
  const key = (member: Member, suffix = "") => JSON.stringify([member.name?.trim() || "", suffix ? "" : member.role?.trim() || "", suffix]);
  for (const member of members) {
    const name = member.name?.trim() || "";
    names.set(name, (names.get(name) ?? 0) + 1);
    for (const k of [key(member), key(member, member.id.slice(-6))]) counts.set(k, (counts.get(k) ?? 0) + 1);
  }
  return new Map(members.map(member => {
    const name = member.name?.trim();
    const short = member.id.slice(-6);
    const matches = name && names.get(name) !== 1;
    const role = member.role?.trim();
    const identifier = name && counts.get(key(member)) === 1 && (!matches || role && role.length <= 36) ? undefined
      : counts.get(key(member, short)) === 1 ? short : member.id;
    const suffix = identifier ?? (matches ? role : undefined);
    const roster = (name || t("未命名成员")) + (identifier ? " " + identifier : "");
    return [member.id, { identifier, roster, suffix }];
  }));
}
