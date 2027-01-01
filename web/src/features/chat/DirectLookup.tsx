import { useReducer } from "react";
import { directPath } from "../../api/directChats";
import { useQuery } from "../../api/queries";
import { t } from "../../i18n/chat";
import { Button } from "../../ui/Button";
import { BotLink } from "./BotLink";

type Lookup = {
  chat_id: string;
  message_id: string;
  state: "found" | "missing" | "ambiguous" | "changed";
  name: string;
  bot_id?: string;
  public_role?: string;
};

export function DirectLookup({ chat, message, revision }: { chat: string; message: string; revision: number }) {
  const [retry, reload] = useReducer(value => value + 1, 0);
  const path = directPath(chat) + "/bot-lookups/" + encodeURIComponent(message);
  const { data, error, revision: loaded } = useQuery<Lookup>(path, revision + retry);
  if (loaded !== revision + retry) return <div className="chat-markdown" role="status">{t("正在查找…")}</div>;
  const valid = !error && data?.chat_id === chat && data.message_id === message && data.name &&
    ["found", "missing", "ambiguous", "changed"].includes(data.state) && (data.state !== "found" || data.bot_id);
  if (!valid) return <div className="chat-markdown">
    {t("无法核对这条名册查询。")} <Button variant="link" size="xs" onClick={reload}>{t("重新读取")}</Button>
  </div>;
  return <div className="chat-markdown" role="group" aria-label={t("名册查询")}>
    {data.state === "found" ? <>
      <p>{t("找到了 ")}<BotLink botId={data.bot_id!}>{data.name}</BotLink></p>
      <p>{data.public_role || t("尚未公开职责。")}</p>
    </> : data.state === "changed" ? <>
      <p>{t("查询时找到了「{0}」。", data.name)}</p>
      <p>{t("这位 Bot 已改名或不再可见，请重新查询。")}</p>
    </> : <p>{data.state === "missing" ? t("查询时没有找到「{0}」。", data.name) :
      t("有多位 Bot 的名称与「{0}」仅大小写不同，请按完整名称和大小写重新查询。", data.name)}</p>}
  </div>;
}
