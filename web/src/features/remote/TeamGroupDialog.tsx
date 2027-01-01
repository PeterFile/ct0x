import { useLayoutEffect, useRef, useState } from "react";
import { errorText, pendingWrites, request, type Write } from "../../api/client";
import { addTeamMemberPath, teamGroupsPath, type TeamBotRef, type TeamGroupReceipt } from "../../api/teamGroups";
import type { BotConversation, Member } from "../../api/types";
import { Portrait, storedAppearance } from "../../Avatar";
import { Icon } from "../../Icon";
import { t } from "../../i18n/remote";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { Input } from "../../ui/Input";

export type TeamHost = { id: string; label: string; authors?: boolean };

type Props = {
  team: TeamHost; bots: BotConversation[]; writes: Write[];
  group?: { path: string; name: string; members: Member[] };
  saved: (result: TeamGroupReceipt) => void; close: () => void;
};

export function TeamGroupDialog({ team, bots, writes, group, saved, close }: Props) {
  const dialog = useDialogExit(close);
  const active = useRef(false);
  useLayoutEffect(() => {
    active.current = true;
    return () => { active.current = false; };
  }, []);
  const [selected, select] = useState<TeamBotRef[]>([]);
  const [name, setName] = useState("");
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);
  const joined = new Set(group?.members.filter(m => m.status === "active").map(m => m.bot_id));
  const full = joined.size >= 6;
  const path = group ? addTeamMemberPath(group.path) : teamGroupsPath;
  const pending = (write: Write) => write.method === "POST" && write.path === path;
  const changed = selected.some(ref => joined.has(ref.bot_id) || !bots.some(bot => bot.id === ref.bot_id &&
    bot.team_host_id === ref.team_host_id && bot.name === ref.name && bot.public_role === ref.public_role));
  const notice = writes.some(pending) ? t("群聊写入待确认，请先核对结果。")
    : changed ? t("目录或群成员有变化，请重新选择。")
    : full ? t("已满 6 位 Bot，无法添加。")
    : group ? joined.size === bots.length ? t("目录中的 Bot 已全部加入。") : t("群内已有 {0} 位 Bot，每次可添加一位。", joined.size)
    : bots.length < 2 ? t("团队目录中至少需要 2 位 Bot。") : t("选择 2 至 6 位 Bot，已选 {0} 位。", selected.length);
  const disabled = busy || writes.some(pending) || changed || full ||
    (group ? selected.length !== 1 : !name.trim() || selected.length < 2 || selected.length > 6);

  function toggle(bot: BotConversation) {
    setFailure("");
    const next = selected.filter(ref => ref.bot_id !== bot.id);
    if (next.length !== selected.length) return select(next);
    if (bot.team_host_id !== team.id || joined.has(bot.id)) return;
    const ref = { team_host_id: team.id, bot_id: bot.id, name: bot.name, public_role: bot.public_role };
    select(group ? [ref] : [...selected, ref]);
  }

  async function submit() {
    if (disabled || document.hidden || pendingWrites().some(pending)) return;
    setBusy(true);
    setFailure("");
    try {
      const body = group ? selected[0] : { group_name: name.trim(), bots: selected };
      const result = await request<TeamGroupReceipt>(path, { method: "POST", body });
      if (!active.current) return;
      dialog.onDismiss();
      saved(result);
    } catch (error) {
      if (pendingWrites().some(pending)) dialog.onDismiss();
      else setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return <Dialog {...dialog} title={group ? t("群成员") : t("新建团队群聊")} icon={<Icon name="members" size={18} />}
    description={group ? [team.label, group.name].join(" · ") : team.label} busy={busy} bodyClassName="ws-stack"
    footer={<Button disabled={disabled} loading={busy} onClick={() => void submit()}>{group ? t("添加成员") : t("创建群聊")}</Button>}>
    {!group && <Input label={t("群聊名称")} value={name} onValueChange={setName} disabled={busy} maxLength={120} />}
    <p role="status">{notice}</p>
    <div className="client-group-choices">
      {bots.map(bot => {
        const chosen = selected.some(ref => ref.bot_id === bot.id);
        const current = joined.has(bot.id);
        return <Button key={bot.id} variant="link" className="client-row" aria-pressed={chosen}
          disabled={busy || current || full || !group && !chosen && selected.length >= 6} onClick={() => toggle(bot)}>
          <Portrait appearance={storedAppearance(bot.id, bot.avatar)} seed={bot.id} size={32} />
          <span>{bot.name}{bot.public_role && <small>{bot.public_role}</small>}</span>
          {current ? <small>{t("已在群内")}</small> : chosen && <Icon name="check" size={16} />}
        </Button>;
      })}
    </div>
    {changed && <Button variant="link" onClick={() => select([])}>{t("重新选择")}</Button>}
    {failure && <p role="alert">{failure}</p>}
  </Dialog>;
}
