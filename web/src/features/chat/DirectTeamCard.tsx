import { useEffect, useReducer, useState } from "react";
import { api, errorText, request } from "../../api/client";
import { directPath } from "../../api/directChats";
import { useQuery } from "../../api/queries";
import type { BotAvatar, BotModel, DirectChat } from "../../api/types";
import { t } from "../../i18n/chat";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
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
};

export function DirectTeamCard({ chat, message, revision, readOnly, list }: {
  chat: string; message: string; revision: number; readOnly: boolean; list?: DirectList;
}) {
  const path = directPath(chat) + "/team-plans/" + encodeURIComponent(message);
  const [receipt, setReceipt] = useState<TeamPlan>();
  const [tick, reload] = useReducer(n => n + 1, 0);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const { data, error: queryError, revision: loaded } = useQuery<TeamPlan>(receipt ? "" : path, revision + tick);
  const plan = receipt ?? data;
  const matches = plan?.chat_id === chat && plan.message_id === message;
  const checking = loaded !== revision + tick;

  useEffect(() => {
    if (matches && !receipt && plan.state !== "pending") {
      setReceipt(plan);
      setError("");
    }
  }, [matches, plan, receipt]);

  async function decide(action: "create" | "dismiss") {
    if (busy || readOnly || checking) return;
    setBusy(action);
    setError("");
    try {
      const result = await request<TeamPlan>(path, { method: "POST", body: { action } });
      if (result?.chat_id !== chat || result.message_id !== message || result.state !== (action === "create" ? "created" : "dismissed")) {
        setError(t("正在核对组队结果，请稍候。"));
        reload();
        return;
      }
      setReceipt(result);
      list?.refresh();
    } catch (err) {
      setError(errorText(err));
      reload();
    } finally {
      setBusy("");
    }
  }

  async function open(id: string, trigger: HTMLButtonElement) {
    if (!list || busy || readOnly) return;
    setBusy(id);
    setError("");
    try {
      const direct = await request<DirectChat>(api + "/bots/" + encodeURIComponent(id) + "/primary-chat", { method: "POST", body: {} });
      if (trigger.isConnected && direct.bot_id === id) {
        list.refresh();
        list.open(direct.id);
      }
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy("");
    }
  }

  if (!matches || queryError) return queryError || plan ?
    <AlertBanner variant="danger" size="sm" title={queryError || t("无法核对组队方案。")}
      action={{ label: t("重新读取"), onClick: reload }} /> :
    <p role="status" className="muted">{t("正在读取组队方案…")}</p>;

  const pending = plan.state === "pending";
  return <section className="direct-team" aria-label={t("Bot 团队方案")}>
    <div className="direct-team-heading">
      <strong>{plan.bots.length === 1 ? t("专属 Bot") : t("团队分工")}</strong>
      <span role="status">{plan.state === "created" ? t("已创建") : plan.state === "dismissed" ? t("已忽略") :
        plan.state === "expired" ? t("已过期") : t("待确认")}</span>
    </div>
    <ul>{plan.bots.map(({ bot_id: id, name, role, avatar }, i) => {
      const title = <><BotPortrait bot={{ id: id || message + i, avatar }} size={24} />{name}</>;
      return <li key={name}>
        {id && list && !readOnly ? <Button type="button" variant="link" className="direct-team-name" disabled={!!busy}
          aria-label={t("与{0}私聊", name)} onClick={event => void open(id, event.currentTarget)}>{title}</Button> :
          <strong className="direct-team-name">{title}</strong>}
        <p>{role}</p>
      </li>;
    })}</ul>
    <small>{[plan.model.provider_id, plan.model.model, plan.model.thinking_level].filter(Boolean).join(" · ")}</small>
    {pending && !readOnly && <>
      <p>{t("仅创建 Bot，默认不分配任务或开通新权限。")}</p>
      <div className="direct-team-actions">
        <Button type="button" size="sm" shape="pill" disabled={!!busy || checking} loading={busy === "create"} onClick={() => void decide("create")}>
          {t("创建 {0} 个 Bot", plan.bots.length)}
        </Button>
        <Button type="button" size="sm" variant="ghost" shape="pill" disabled={!!busy || checking} loading={busy === "dismiss"} onClick={() => void decide("dismiss")}>
          {t("忽略")}
        </Button>
      </div>
    </>}
    {error && <AlertBanner variant="danger" size="sm" title={error} />}
  </section>;
}
