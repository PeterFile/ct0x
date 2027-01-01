import { t } from "../../i18n/members";
import { useId, useLayoutEffect, useReducer, useRef, useState } from "react";
import { api } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AgentProfile, Bot, BranchSource, ProviderStatus } from "../../api/types";
import { Avatar, Portrait, storedAppearance } from "../../Avatar";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Input } from "../../ui/Input";
import { Data } from "../../ui/ReadState";
import { PageHeader } from "../../ui/PageHeader";
import { matching } from "./catalogLink";
import { BotDocuments } from "./BotDocuments";
import { BotWorkLog } from "./BotWorkLog";
import { ProfileDialog } from "./Profiles";
import { BotSourceControl, ProfileEditor, type BotSource } from "./ProfileEditor";
import { ProfileSummary } from "./ProfileSummary";
import "./bots.css";

export function BotPortrait({ bot, size = 32 }: { bot: Pick<Bot, "id" | "avatar">; size?: number }) {
  return <Portrait appearance={storedAppearance(bot.id, bot.avatar)} size={size} seed={bot.id} />;
}

export function CatalogStatus({ label, error, loading, retry }: {
  label: string; error?: string; loading: boolean; retry: () => void;
}) {
  const reasonId = useId();
  if (loading) return <Data data={undefined} skeleton="rows" label={label} />;
  if (!error) return null;
  return <AlertBanner variant="danger" size="sm"
    title={<span id={reasonId}>{t("{0}读取失败，{1}", label, error)}</span>}
    action={{ label: t("重新读取{0}", label), onClick: retry, describedBy: reasonId }} />;
}

export function BotChoices<T extends AgentProfile | Bot>({ items, providers, onChoose, joined, template, loading, error, retry }: {
  items?: T[]; providers: ProviderStatus[]; onChoose: (item: T) => void; joined?: Set<string>; template?: boolean;
  loading: boolean; error?: string; retry: () => void;
}) {
  const [query, setQuery] = useState("");
  const results = useRef<HTMLDivElement>(null);
  const options = matching(items, providers, query);
  const label = template ? t("模板") : t(" Bot");
  const filtering = !!query.trim();
  const groups = new Map<string, T[]>();
  for (const item of options) {
    const vendor = item.model?.includes("/") ? item.model.split("/")[0] : "";
    const group = template ? [item.provider_id, vendor].filter(Boolean).join(" ") || t("其他") : label;
    if (!groups.has(group)) groups.set(group, []);
    groups.get(group)!.push(item);
  }
  return <div className="bot-templates">
    <Input type="search" autoFocus aria-label={template ? t("搜索模板") : t("搜索 Bot")} placeholder={t("搜索名称、角色、Agent 或模型")} value={query}
      onValueChange={setQuery}
      onKeyDown={event => {
        if (event.key !== "Enter" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
            error || loading || options.length !== 1 || joined?.has(options[0].id)) return;
        event.preventDefault();
        onChoose(options[0]);
      }} />
    <div className="template-results" ref={results} tabIndex={template ? -1 : undefined}
      role={template ? "group" : undefined} aria-label={template ? t("模板选择结果") : undefined}>
      <CatalogStatus label={label} error={error} loading={loading} retry={() => {
        if (template) results.current?.focus({ preventScroll: true });
        retry();
      }} />
      {!loading && !error && !options.length && <EmptyState compact variant={filtering ? "no-results" : "first-use"}
        title={filtering ? (template ? t("没有匹配的模板") : t("没有匹配的 Bot")) : template ? t("暂无可用模板") : t("暂无可选 Bot，请先在侧栏的「Bot」中创建。")} />}
      {!error && <div role="group" aria-label={template ? t("模板列表") : t(" Bot列表")}>
        {[...groups].map(([group, items]) => <div key={group} role="group" aria-label={group}>
          {groups.size > 1 && <small>{group}</small>}
          {items.map(item => {
            const active = joined?.has(item.id);
            return <button key={item.id} type="button" aria-label={item.name}
              aria-description={[active && t("已加入"), item.role, item.provider_id, item.model].filter(Boolean).join(" ")}
              disabled={active || loading || !!error} onClick={() => onChoose(item)}>
              {"avatar" in item ? <BotPortrait bot={item} /> : <Avatar id={item.id} size={32} />}
              <span className="template-description">
                <strong>{item.name}</strong>
                <small>{item.role}</small>
                <ProfileSummary profile={item} providers={providers} showId={groups.size === 1} />
              </span>
              {active && <small className="muted">{t("已加入")}</small>}
            </button>;
          })}
        </div>)}
      </div>}
    </div>
  </div>;
}

export function TemplatePicker({ profiles, providers, loading, error, retry, onChoose, onBlank }: {
  profiles?: AgentProfile[]; providers: ProviderStatus[]; loading: boolean; error?: string;
  retry: () => void; onChoose: (item: AgentProfile) => void; onBlank?: () => void;
}) {
  const [trigger, setTrigger] = useState<HTMLButtonElement>();
  return <>
    <BotChoices template items={profiles?.filter(item => !item.archived_at)} providers={providers}
      loading={loading} error={error} retry={retry} onChoose={onChoose} />
    <div className="button-row">
      {onBlank && <Button type="button" variant="ghost" onClick={onBlank}><Icon name="plus" />{t("从空白开始")}</Button>}
      <Button type="button" variant="secondary" aria-haspopup="dialog"
        onClick={event => setTrigger(event.currentTarget)}>{t("管理模板")}</Button>
    </div>
    {trigger && <ProfileDialog trigger={trigger} profiles={loading && !profiles?.length ? undefined : profiles} providers={providers} error={error}
      updating={loading} onMutation={retry} onClose={() => setTrigger(undefined)} />}
  </>;
}

export type BotTarget = { kind: "new" | "copy" } | { kind: "edit" | "documents" | "log"; id: string; memory?: boolean };

export function Bots({ target, providers, revision, templateRevision, workRevision, onMessageJump, onMutation, onTemplatesChanged, close }: {
  target: BotTarget; providers: ProviderStatus[]; revision: number; templateRevision: number;
  workRevision?: number; onMessageJump?: (source: BranchSource) => void;
  onMutation: (chatId?: string) => void; onTemplatesChanged?: () => void; close: () => void;
}) {
  const [refresh, retry] = useReducer(n => n + 1, 0);
  const [record, setRecord] = useState<Bot>();
  const [source, setSource] = useState<BotSource>(target.kind === "copy" ? { kind: "template" } : { kind: "blank" });
  const fromTemplate = source.kind === "template";
  const copying = source.kind === "copy";
  const existing = "id" in target;
  const version = (fromTemplate ? templateRevision : revision) + refresh;
  const bots = useCatalog<Bot>(existing || copying ? api + "/bots" : "", version);
  const profiles = useCatalog<AgentProfile>(fromTemplate ? api + "/agent-profiles" : "", version);
  const catalog = fromTemplate ? profiles : bots;
  const loading = catalog.revision !== version;
  const bot = existing ? bots.data?.find(item => item.id === target.id) : undefined;

  useLayoutEffect(() => {
    if (bot && target.kind !== "log" && !record && !loading && !bots.error) setRecord(bot);
  }, [bot, target.kind, record, loading, bots.error]);

  const current = existing ? record : source.item;
  const latest = existing ? bot : catalog.data?.find(item => item.id === current?.id && !("archived_at" in item && item.archived_at));
  const label = fromTemplate ? t("模板") : t(" Bot");
  const status = loading || catalog.error ?
    <CatalogStatus label={label} loading={loading} error={catalog.error} retry={retry} /> : undefined;
  const blocked = current && (status ?? (latest?.updated_at !== current.updated_at &&
    <p role="alert">{fromTemplate ? t("模板已变更或不可用。请保留所需内容，返回列表后重新选择。") : t("Bot 已变更或不可用。请保留所需内容，返回列表后重新选择。")}</p>));

  if (target.kind === "log" && bot && !bots.error) {
    return <div className="workspace-page ws-stack profiles bot-library bot-log-home" onKeyDown={event => {
      if (event.key !== "Escape" || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
      event.preventDefault();
      event.stopPropagation();
      close();
    }}>
      <div className="page-heading">
        <Button type="button" variant="icon" autoFocus aria-label={t("返回 Bot 列表")} data-tip={t("返回")}
          onClick={close}><Icon name="back" size={16} /></Button>
        <h2>{t("{0}的工作日志", bot.name)}</h2>
      </div>
      <BotWorkLog key={bot.id} botId={bot.id} revision={workRevision ?? revision} onMessageJump={onMessageJump} />
    </div>;
  }
  return <div className="workspace-page ws-stack profiles bot-library">
    {target.kind === "documents" && record ? <BotDocuments bot={record} initialMemory={target.memory} revision={revision} close={close} /> :
      !current && (existing || fromTemplate || copying) ? <div className="ws-stack" onKeyDown={event => {
        if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        event.preventDefault();
        event.stopPropagation();
        close();
      }}>
        <PageHeader rowClassName="page-heading" title={<h2>{fromTemplate ? t("从模板创建") : copying ? t("新建 Bot") :
          target.kind === "edit" ? t("编辑 Bot") : target.kind === "log" ? t("工作日志") : t("Bot 文档")}</h2>}
          actions={<Button type="button" variant="secondary" onClick={close}>{t("返回 Bot 列表")}</Button>} />
        {!existing && <BotSourceControl source={source} onChange={setSource} />}
        {fromTemplate ? <TemplatePicker profiles={profiles.data} providers={providers} loading={loading} error={profiles.error}
          retry={onTemplatesChanged ?? retry} onChoose={item => setSource({ kind: "template", item })} /> :
          copying ? <BotChoices items={bots.data} providers={providers} loading={loading} error={bots.error}
            retry={retry} onChoose={item => setSource({ kind: "copy", item })} /> :
          status ?? <p role="alert">{t("未找到此 Bot，请重新选择。")}</p>}
      </div> :
      <ProfileEditor key={current?.id ?? source.kind} kind="bot" record={record} source={source}
        onSourceChange={existing ? undefined : setSource} providers={providers}
        blocked={blocked} close={close} saved={onMutation} />}
  </div>;
}
