import { useReducer } from "react";
import { api } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Bot, BranchSource, DirectChat, Workspace } from "../../api/types";
import { Icon } from "../../Icon";
import { t as chatText } from "../../i18n/chat";
import { t } from "../../i18n/shell";
import { Button } from "../../ui/Button";
import { Data } from "../../ui/ReadState";
import { Tabs } from "../../ui/Tabs";
import { BotPortrait } from "../members/Bots";
import { BotSchedules } from "../schedules/BotSchedules";
import type { ScheduleChoices } from "../schedules/ScheduleEditor";
import { BotLibrary } from "./BotLibrary";
import "./bot-panel.css";

type Props = {
  chat: DirectChat;
  workspace?: Workspace;
  error?: string;
  checking: boolean;
  mobile: boolean;
  botRevision: number;
  workRevision: number;
  skillRevision: number;
  chatRevision: number;
  scopeRevision: number;
  libraryVisible: boolean;
  choices: Omit<ScheduleChoices, "bots" | "botError">;
  onMessageJump: (source: BranchSource) => void;
  onMemory: () => void;
  onPlan: (id: string) => void;
  onClose: () => void;
};

export function BotPanel({ chat, workspace, error, checking, mobile, botRevision, workRevision, skillRevision, chatRevision, scopeRevision, libraryVisible,
  choices, onMessageJump, onMemory, onPlan, onClose }: Props) {
  const [attempt, reload] = useReducer(n => n + 1, 0);
  const revision = botRevision + attempt;
  const profile = useQuery<Bot>(api + "/bots/" + encodeURIComponent(chat.bot_id), revision);
  const record = profile.data;
  const mismatch = record && workspace && (record.id !== chat.bot_id || record.workspace_id !== workspace.id ||
    chat.team_host_id !== undefined && chat.team_host_id !== workspace.team_host_id);
  const problem = error || profile.error || (mismatch ? t("Bot 与当前私聊不符，请重新读取。") : undefined);
  const bot = workspace && !mismatch ? record : undefined;
  const retry = () => { reload(); choices.refresh(); };
  const readOnly = chat.read_only || chat.handoff;
  const details = bot && <>
    {!problem && <section className="direct-role">
      <h3>{t("角色")}</h3>
      <p>{bot.role || t("未设置角色")}</p>
    </section>}
    {readOnly ? <p role="status">{chat.handoff ? chatText("此交接会话仅供核对，请在原私聊继续。") : t("此私聊仅保留历史记录。")}</p> :
      <BotSchedules chat={chat} bot={bot} revision={revision + chatRevision} scopeRevision={scopeRevision}
        problem={problem} blocked={checking || profile.revision !== revision}
        choices={{ ...choices, bots: [bot], refresh: retry }} onMessageJump={onMessageJump} onMemory={onMemory} onPlan={onPlan} />}
  </>;

  return <div className="direct-panel" data-unavailable={!!problem || undefined}>
    <header>
      <Button type="button" variant="icon" aria-label={mobile ? t("返回聊天") : t("关闭详情")}
        onClick={onClose}><Icon name={mobile ? "back" : "close"} size={18} /></Button>
      <BotPortrait bot={{ id: chat.bot_id, avatar: chat.bot_avatar }} size={mobile ? 52 : 104} />
      <h2 title={chat.bot_name}>{chat.bot_name}</h2>
    </header>
    {(!bot || problem) && <Data data={undefined} label={t("Bot 详情")} error={problem} retry={retry} skeleton="detail">{null}</Data>}
    {bot && (readOnly ? details :
        <Tabs className="direct-panel-tabs" label={t("Bot 侧栏")} variant="pill" focusPanel={false} items={[
          { value: "details", label: t("详情"), content: details },
          { value: "library", label: t("资料库"), content: <BotLibrary bot={bot} chat={chat} botRevision={revision + chatRevision + scopeRevision}
            visible={libraryVisible && !problem} skillRevision={skillRevision} workRevision={workRevision} onMessageJump={onMessageJump} /> },
        ]} />)}
  </div>;
}
