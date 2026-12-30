import { validId } from "./directChats";
import type { Write } from "./client";
import type { Scope } from "./types";

export const teamGroupsPath = "/api/v1/bot-groups";
export const addTeamMemberPath = (path: string) => path + "/bot-group/members";
const addMember = /^\/api\/v1\/projects\/([\w-]+)\/channels\/([\w-]+)\/bot-group\/members$/;

export type TeamBotRef = { team_host_id: string; bot_id: string; name: string; public_role?: string };
export type TeamGroupInput = { group_name: string; bots: TeamBotRef[] };
export type TeamGroupReceipt = TeamGroupInput & Required<Scope> & { member_id?: string };

export function teamGroupCommand(path: string) {
  return path === teamGroupsPath || addMember.test(path);
}

function teamRefs({ path, body }: Write) {
  const refs = path === teamGroupsPath ? (body as TeamGroupInput)?.bots : [body as TeamBotRef];
  if (!Array.isArray(refs) || (path === teamGroupsPath && (refs.length < 2 || refs.length > 6))) return;
  if (!refs.every(ref => validId(ref?.team_host_id) && ref.team_host_id === refs[0].team_host_id && validId(ref.bot_id) &&
      typeof ref.name === "string" && ref.name.trim() && (ref.public_role === undefined || typeof ref.public_role === "string"))) return;
  if (new Set(refs.map(ref => ref.bot_id)).size === refs.length) return refs;
}

export function teamWriteMatchesHost(write: Write, host?: string) {
  if (teamGroupCommand(write.path)) return !!host && teamRefs(write)?.[0].team_host_id === host;
  const body = write.body as { team_host_id?: string };
  return !write.path.endsWith("/messages") || body?.team_host_id === undefined || body.team_host_id === host;
}

export function confirmedTeamGroup(write: Write, value: unknown) {
  const refs = teamRefs(write);
  const result = value as TeamGroupReceipt;
  if (!refs || !validId(result?.project_id) || !validId(result.channel_id) || !Array.isArray(result.bots) ||
      refs.length !== result.bots.length || !refs.every((ref, index) => {
        const bot = result.bots[index];
        return ref.team_host_id === bot?.team_host_id && ref.bot_id === bot.bot_id && ref.name === bot.name &&
          ref.public_role === bot.public_role;
      })) return false;
  if (write.path === teamGroupsPath) {
    const name = (write.body as TeamGroupInput).group_name;
    return typeof name === "string" && !!name.trim() && result.group_name === name.trim() && result.member_id === undefined;
  }
  const path = addMember.exec(write.path);
  return validId(result.member_id) && result.project_id === path?.[1] && result.channel_id === path[2];
}
