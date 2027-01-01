import { useEffect, useState, type ReactNode } from "react";
import type { BotConversation, Member } from "../../api/types";
import { Portrait, storedAppearance } from "../../Avatar";
import { t } from "../../i18n/remote";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { BotLink, BotLinks } from "../chat/BotLink";
import type { RecipientNames } from "../chat/mentions";
import type { TeamHost } from "./TeamGroupDialog";

function TeamBotProfile({ bot, team, close }: { bot: BotConversation; team: TeamHost; close: () => void }) {
  const dialog = useDialogExit(close);
  return <Dialog {...dialog} title={t("团队 Bot 公开资料")} description={team.label}>
    <div className="client-public-bot">
      <Portrait appearance={storedAppearance(bot.id, bot.avatar)} seed={bot.id} size={56} />
      <div><h3>{bot.name}</h3><p>{bot.public_role || t("未填写公开职责")}</p></div>
    </div>
  </Dialog>;
}

export function TeamBotLinks({ team, bots, members, children }: {
  team?: TeamHost; bots: BotConversation[]; members?: Member[]; children: ReactNode;
}) {
  const [selected, select] = useState<BotConversation>();
  const directory = team && members?.length && bots.every(bot => bot.team_host_id === team.id) &&
    new Set(bots.map(bot => bot.id)).size === bots.length ? bots : [];
  const current = selected && directory.find(bot => bot.id === selected.id &&
    bot.team_host_id === selected.team_host_id && bot.name === selected.name);
  useEffect(() => { if (!current) select(undefined); }, [current]);
  if (!team) return <>{children}</>;
  return <BotLinks bots={directory} members={members} teamHostID={team.id} onOpen={id => select(directory.find(bot => bot.id === id))}>
    {children}
    {current && <TeamBotProfile key={current.id} team={team} bot={current} close={() => select(undefined)} />}
  </BotLinks>;
}

export function TeamQuoteAuthor({ sender, names }: { sender: string; names?: RecipientNames }) {
  if (sender === "user") return t("回复 {0}", t("我"));
  const name = names?.get(sender)?.recipient;
  return name ? <>{t("回复 {0}", "")}<BotLink memberId={sender}>{name}</BotLink></> : t("回复 {0}", sender);
}
