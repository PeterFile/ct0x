import { useCallback, useEffect, useReducer, useState } from "react";
import { documentNames, readDocument } from "../../api/botDocuments";
import { readMemory } from "../../api/botMemory";
import { api } from "../../api/client";
import { useCatalog, useQuery, useRead } from "../../api/queries";
import type { Bot, BranchSource, DirectChat, SkillSnapshot } from "../../api/types";
import { Icon } from "../../Icon";
import { t } from "../../i18n/shell";
import { Disclosure } from "../../ui/Accordion";
import { Data } from "../../ui/ReadState";
import { BotWorkLog } from "../members/BotWorkLog";
import { SkillRecord } from "../operations/SkillRecord";

function Document({ botId, kind, revision }: { botId: string; kind: "user" | "soul"; revision: number }) {
  const [attempt, retry] = useReducer(n => n + 1, 0);
  const read = useCallback((id: string, signal: AbortSignal) => readDocument(id, kind, signal), [kind]);
  const current = revision + attempt;
  const result = useRead(botId, current, read);
  const error = result.error || (result.data?.conflict ? t("文档有冲突，请先在 Bot 文档中核对。") : undefined);
  const data = !error && result.revision === current ? result.data : undefined;
  const name = documentNames[kind];
  return <section className="direct-library-text">
    <h4>{name} · {kind === "user" ? t("工作区偏好") : t("角色设定")}</h4>
    <Data data={data} error={error} label={name} retry={retry}>
      <p>{data?.content || t("暂无内容")}</p>
    </Data>
  </section>;
}

function Memory({ chat, revision }: { chat: DirectChat; revision: number }) {
  const [attempt, retry] = useReducer(n => n + 1, 0);
  const current = revision + attempt;
  const memory = useRead(chat.bot_id, current, readMemory);
  const error = memory.error || (memory.data?.conflict ? t("记忆有冲突，请先在 Bot 文档中核对。") : undefined);
  const data = !error && memory.revision === current ? memory.data : undefined;
  const [tick, setTick] = useState(Date.now);
  const now = Math.max(tick, Date.now());
  const items = data?.items.filter(item => !item.revoked && !item.issue && !item.channel_id &&
    (!item.project_id || item.project_id === chat.project_id) && (!item.expires_at || Date.parse(item.expires_at) > now));
  const expiry = items?.reduce((next, item) => item.expires_at ? Math.min(next, Date.parse(item.expires_at)) : next, Infinity);

  useEffect(() => {
    if (!expiry || !Number.isFinite(expiry)) return;
    const timer = window.setTimeout(() => setTick(Date.now()), Math.min(expiry - Date.now(), 2147483647));
    return () => window.clearTimeout(timer);
  }, [expiry, tick]);

  return <Data data={items} label={t("记忆")} error={error} retry={retry} empty={t("此私聊暂无可用记忆")}>
    {items?.map(item => <section className="direct-library-text" key={item.id}>
      <h4>{item.project_id ? chat.project_name || t("当前项目") : t("全部项目")}{item.private && t(" · 仅私聊")}</h4>
      <p>{item.content}</p>
    </section>)}
  </Data>;
}

function Skill({ id, revision }: { id: string; revision: number }) {
  const [attempt, retry] = useReducer(n => n + 1, 0);
  const { data, error } = useQuery<SkillSnapshot>(api + "/skills/" + encodeURIComponent(id), revision + attempt);
  const skill = !error && data?.id === id && !data.project_id && !data.channel_id &&
    (data.source === "user" || data.source === "builtin") ? data : undefined;
  return <Data data={skill} label={t("技能")} error={error || (data && !skill ? t("技能与绑定版本不符。") : undefined)} retry={retry}>
    {skill && <section className="ws-stack"><SkillRecord skill={skill} /></section>}
  </Data>;
}

const pinned = (key: string) => /^[a-f0-9]{64}$/.test(key);

function Skills({ bot, revision }: { bot: Bot; revision: number }) {
  const [attempt, retry] = useReducer(n => n + 1, 0);
  const keys = Array.from(new Set(bot.skills));
  const byName = keys.some(key => !pinned(key));
  const catalog = useCatalog<SkillSnapshot>(byName ? api + "/skills" : "", revision + attempt);
  if (!keys.length) return <p>{t("尚未绑定技能")}</p>;
  const bindings = keys.map(key => {
    if (pinned(key)) return key;
    const matches = catalog.data?.filter(item => item.name === key && (item.source === "user" || item.source === "builtin") &&
      !item.project_id && !item.channel_id && !item.source_missing && !item.conflict);
    return matches?.length === 1 ? matches[0].id : key;
  });
  const data = byName && (!catalog.data || catalog.error) ? undefined : bindings;
  return <Data data={data} label={t("技能")} error={catalog.error} retry={retry}>
    {Array.from(new Set(bindings)).map(key => pinned(key) ? <Skill key={key} id={key} revision={revision} /> :
      <p key={key}>{t("按名称绑定「{0}」，未找到唯一的工作区版本。", key)}</p>)}
  </Data>;
}

const sections = [
  ["documents", "个人文档", "file"], ["memory", "记忆", "brain"], ["skills", "技能", "skills"], ["log", "工作日志", "journal"],
] as const;

export function BotLibrary({ chat, bot, visible, botRevision, workRevision, skillRevision, onMessageJump }: {
  chat: DirectChat; bot: Bot; visible: boolean; botRevision: number; workRevision: number; skillRevision: number;
  onMessageJump: (source: BranchSource) => void;
}) {
  const [selected, select] = useState<typeof sections[number][0]>();
  const [attempt, refresh] = useReducer(n => n + 1, 0);
  useEffect(() => {
    if (!visible || !selected) return;
    const check = () => { if (!document.hidden) refresh(); };
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", check);
    return () => {
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", check);
    };
  }, [selected, visible]);
  const revision = botRevision + attempt;
  return <div className="direct-library">
    {sections.map(([id, label, icon]) => <Disclosure key={id} variant="plain" open={selected === id}
      summaryProps={{ onKeyDown: event => {
        if (event.key !== "Escape" || selected !== id || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        event.preventDefault();
        select(undefined);
      } }}
      onOpenChange={open => select(open ? id : undefined)} label={<><Icon name={icon} size={17} />{t(label)}</>}>
      {visible && selected === id && (id === "log" ?
        <BotWorkLog botId={bot.id} revision={workRevision + attempt} onMessageJump={onMessageJump} /> :
        id === "skills" ? <Skills bot={bot} revision={skillRevision + revision} /> :
        id === "memory" ? <Memory chat={chat} revision={revision} /> : <>
          <Document botId={bot.id} kind="user" revision={revision} />
          <Document botId={bot.id} kind="soul" revision={revision} />
        </>)}
    </Disclosure>)}
  </div>;
}
