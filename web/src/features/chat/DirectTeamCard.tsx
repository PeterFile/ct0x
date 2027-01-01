import { useEffect, useReducer, useState } from "react";
import { ApiError, api, errorText, request } from "../../api/client";
import { directPath, validId } from "../../api/directChats";
import { useQuery } from "../../api/queries";
import { maxBotGroupMembers, minBotGroupMembers, type BotAvatar, type BotModel, type DirectChat } from "../../api/types";
import { t } from "../../i18n/chat";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Switch } from "../../ui/Switch";
import { BotPortrait } from "../members/Bots";
import type { DirectList } from "../workspace/DirectChats";
import "./direct-team-card.css";

type TeamPlan = {
  chat_id: string;
  message_id: string;
  model: BotModel;
  state: "pending" | "created" | "dismissed" | "expired";
  expires_at: string;
  bots: { bot_id?: string; name: string; role: string; avatar: BotAvatar }[];
  review?: string;
  can_publish?: boolean;
  roles_published?: boolean;
  group?: { project_id: string; channel_id?: string; name?: string };
};

type Decision = "create" | "dismiss" | "create_group" | "group";

type TeamCheck = { source: TeamPlan; action: Decision; publish: boolean };

function matchesTeam({ source: plan, action, publish }: TeamCheck, result: TeamPlan) {
  if (result?.chat_id !== plan.chat_id || result.message_id !== plan.message_id ||
      result.state !== (action === "dismiss" ? "dismissed" : "created") || result.bots?.length !== plan.bots.length ||
      !plan.bots.every((bot, i) => {
        const saved = result.bots[i];
        return saved?.name === bot.name && saved.role === bot.role && (!bot.bot_id || saved.bot_id === bot.bot_id);
      })) return false;
  if (!!result.roles_published !== (publish || !!plan.roles_published)) return false;
  if (action !== "create_group" && action !== "group") return !result.group;
  return validId(result.group?.project_id) && validId(result.group?.channel_id) && !!result.group?.name &&
    result.bots.every(bot => validId(bot.bot_id)) && new Set(result.bots.map(bot => bot.bot_id)).size === plan.bots.length;
}

export function DirectTeamCard({ chat, message, revision, fresh = true, readOnly, list }: {
  chat: string; message: string; revision: number; fresh?: boolean; readOnly: boolean; list?: DirectList;
}) {
  const path = directPath(chat) + "/team-plans/" + encodeURIComponent(message);
  const [receipt, setReceipt] = useState<{ plan: TeamPlan; version: number }>();
  const [tick, reload] = useReducer(n => n + 1, 0);
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState<{ text: string; check?: TeamCheck }>();
  const [consent, setConsent] = useState<string>();
  const version = revision + tick + (list?.botRevision ?? 0) + (list?.projectRevision ?? 0) + (list?.groupRevision ?? 0);
  const { data, error: queryError, revision: loaded } = useQuery<TeamPlan>(fresh ? path : "", version);
  const prior = receipt?.plan.chat_id === chat && receipt.plan.message_id === message ? receipt : undefined;
  const plan = prior?.version === version ? prior.plan : data ?? prior?.plan;
  const matches = plan?.chat_id === chat && plan.message_id === message;
  const checking = !fresh || loaded !== version;
  const recovered = failure?.check && matches && !checking && !queryError && matchesTeam(failure.check, plan);
  const publish = !!plan?.can_publish && !!plan.review && consent === plan.review;

  useEffect(() => {
    if (!fresh) {
      setConsent(undefined);
      reload();
    }
  }, [fresh]);

  useEffect(() => {
    if (recovered) setFailure(undefined);
    if (matches && !checking && data === plan && !queryError && prior?.version !== version) setReceipt({ plan, version });
  }, [matches, checking, data, plan, queryError, prior, version, recovered]);

  async function decide(action: Decision) {
    if (!matches || busy || readOnly || checking) return;
    const grouping = action === "create_group" || action === "group";
    const share = publish && action !== "dismiss";
    const check = { source: plan, action, publish: share };
    const body = { action, review: grouping || share ? plan.review : undefined, publish_roles: share || undefined };
    setBusy(action);
    setFailure(undefined);
    setConsent(undefined);
    try {
      const result = await request<TeamPlan>(path, { method: "POST", body });
      if (!matchesTeam(check, result)) {
        setFailure({ check, text: t("正在核对组队结果，请稍候。") });
        reload();
        return;
      }
      if (grouping) {
        list?.refreshProjects();
        reload();
      } else {
        setReceipt({ plan: result, version });
      }
      list?.refresh();
    } catch (err) {
      const unknown = err instanceof ApiError && (!err.status || err.status >= 500 && err.problem.code === "unavailable");
      setFailure({ text: errorText(err), check: unknown ? check : undefined });
      reload();
    } finally {
      setBusy("");
    }
  }

  async function open(id: string, trigger: HTMLButtonElement) {
    if (!list || busy || readOnly) return;
    setBusy(id);
    setFailure(undefined);
    try {
      const direct = await request<DirectChat>(api + "/bots/" + encodeURIComponent(id) + "/primary-chat", { method: "POST", body: {} });
      if (trigger.isConnected && direct.bot_id === id) {
        list.refresh();
        list.open(direct.id);
      }
    } catch (err) {
      setFailure({ text: errorText(err) });
    } finally {
      setBusy("");
    }
  }

  if (!matches || queryError) return queryError || plan ?
    <AlertBanner variant="danger" size="sm" title={queryError || t("无法核对组队方案。")}
      action={{ label: t("重新读取"), onClick: reload }} /> :
    <p role="status" className="muted">{t("正在读取组队方案…")}</p>;

  const pending = plan.state === "pending";
  const created = plan.state === "created";
  const group = plan.group;
  const count = plan.bots.length;
  const eligible = count >= minBotGroupMembers && count <= maxBotGroupMembers;
  const disabled = !!busy || checking;
  const canGroup = eligible && !!plan.review && !group;
  return <section className="direct-team" aria-label={t("Bot 团队方案")}>
    <div className="direct-team-heading">
      <strong>{count === 1 ? t("专属 Bot") : t("团队分工")}</strong>
      <span role="status">{created ? t("已创建") : plan.state === "dismissed" ? t("已忽略") :
        plan.state === "expired" ? t("已过期") : t("待确认")}</span>
    </div>
    <ul>{plan.bots.map(({ bot_id: id, name, role, avatar }, i) => {
      const title = <><BotPortrait bot={{ id: id || message + i, avatar }} size={24} />{name}</>;
      return <li key={name}>
        {id && list && fresh && !readOnly ? <Button type="button" variant="link" className="direct-team-name" disabled={!!busy}
          aria-label={t("与{0}私聊", name)} onClick={event => void open(id, event.currentTarget)}>{title}</Button> :
          <strong className="direct-team-name">{title}</strong>}
        <p>{role}</p>
      </li>;
    })}</ul>
    <small>{[plan.model.provider_id, plan.model.model, plan.model.thinking_level].filter(Boolean).join(" · ")}</small>
    {!fresh && <small>{t("恢复连接后可核对团队和群聊的最新状态。")}</small>}
    {!checking && plan.roles_published && <small>{t("以上职责已向工作区公开。")}</small>}
    {group && !checking && <div className="direct-team-group">
      {group.name && validId(group.project_id) && validId(group.channel_id) ? <>
        <span>{t("群聊「{0}」", group.name)}</span>
        {!readOnly && list?.openGroup && <Button type="button" size="sm" shape="pill" disabled={disabled}
          onClick={() => list.openGroup?.(group.project_id, group.channel_id!)}>{t("打开群聊")}</Button>}
      </> : <span>{t("群聊已归档或移除。")}</span>}
    </div>}
    {fresh && !readOnly && !group && (pending || created) && <>
      <small>{eligible ? t("同一主机上的 2 到 6 个 Bot 可建群。仅邀请以上成员，不分配任务或新增权限。") :
        t("建群需要同一主机上的 2 到 6 个 Bot。")}</small>
      {eligible && !canGroup && <small>{t("团队资料已变化，请重新核对成员。")}</small>}
      {(pending || canGroup) && plan.review && plan.can_publish && <Switch size="sm" checked={publish}
        onCheckedChange={checked => setConsent(checked ? plan.review : undefined)} disabled={disabled}
        label={t("向工作区公开以上职责")} description={t("确认后，其他 Bot 可按这些职责分工。")} />}
      {(pending || canGroup) && <div className="direct-team-actions">
        {canGroup && <Button type="button" size="sm" shape="pill" disabled={disabled}
          loading={busy === "create_group" || busy === "group"} onClick={() => void decide(pending ? "create_group" : "group")}>
          {pending ? t("创建并建群") : t("为 {0} 个 Bot 建群", count)}
        </Button>}
        {pending && <>
          <Button type="button" size="sm" variant={canGroup ? "secondary" : "primary"} shape="pill" disabled={disabled}
            loading={busy === "create"} onClick={() => void decide("create")}>{t("创建 {0} 个 Bot", count)}</Button>
          <Button type="button" size="sm" variant="ghost" shape="pill" disabled={disabled}
            loading={busy === "dismiss"} onClick={() => void decide("dismiss")}>{t("忽略")}</Button>
        </>}
      </div>}
    </>}
    {failure && !recovered && <AlertBanner variant="danger" size="sm" title={failure.text} />}
  </section>;
}
