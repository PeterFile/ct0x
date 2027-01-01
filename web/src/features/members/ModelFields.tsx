import { reasoningLevel, t } from "../../i18n/members";
import { ScrollRail } from "../../ui/ScrollRail";
import { newAgentModel } from "../accounts/defaultModel";
import { AccountField } from "./AccountField";
import { createContext, useContext, useId, useLayoutEffect, useReducer, useRef, useState, type KeyboardEvent } from "react";
import type { MemberInput, ProviderModel, ProviderStatus } from "../../api/types";
import { providerBrands } from "../operations/providerBrands";
import { ProviderIcon } from "../operations/ProviderIcon";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Popover } from "../../ui/Popover";
import { Input } from "../../ui/Input";
import { Icon } from "../../Icon";
import { connectionCandidates, connectionModelRef } from "../ConnectionModelSelect";
import "./model-picker.css";

const custom = "@custom";
export const AgentDirectory = createContext<{ loading?: boolean; error?: string; retry?: () => void }>({});
const levelNames = new Map(Object.entries({
  off: "关闭", none: "无", minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "极高",
  max: "最高", ultra: "超高", persistent: "持续", auto: "自动",
} as const));

export const levels = {
  get(level: string) {
    const name = levelNames.get(level);
    return name && reasoningLevel(name);
  },
};

type Selection = { agent: string; model: string; level: string };
type Agent = { id: string; name: string; detail?: string; models: ProviderModel[]; inherited?: string };

function agentOptions(providers: ProviderStatus[], selection: Selection) {
  const agents: Agent[] = providers.filter(provider => provider.transport !== "pty" || provider.pty_agent).map(provider => {
    const models: ProviderModel[] = provider.models?.length ? provider.models :
      connectionCandidates(provider).map(entry => ({ id: connectionModelRef(entry) }));
    return {
      id: provider.id, name: provider.display_name || provider.id, models,
      inherited: models.find(entry => entry.is_default)?.id ?? connectionModelRef(provider.connection?.resolved_model),
      detail: provider.install === "missing" ? t("未安装") : provider.install === "incompatible" ? t("不兼容") : provider.version,
    };
  });
  if (selection.agent && !providers.some(provider => provider.id === selection.agent)) {
    agents.push({ id: selection.agent, name: selection.agent, detail: t("仅有已存记录"), models: [] });
  }
  return agents;
}

function matches(item: { name?: string; id: string }, query: string) {
  return [item.name, item.id].some(text => text?.toLowerCase().includes(query));
}

function describe(selection: Selection, agent?: Agent) {
  const model = agent?.models.find(entry => entry.id === selection.model);
  return [
    agent?.name || selection.agent,
    model?.name || selection.model || t("默认模型"),
    selection.level ? levels.get(selection.level) ?? selection.level : t("默认推理"),
  ].join(" ");
}

export function ModelFields({ providers, initial, owner, invalid, onApply, newAgent, withAccount = true }: {
  providers: ProviderStatus[]; initial?: MemberInput; owner?: string; invalid?: boolean; onApply?: (value: Selection) => void;
  withAccount?: boolean; newAgent?: boolean;
}) {
  const errorId = useId();
  const [value, setValue] = useState<Selection>(() => {
    const model = initial ?? (newAgent ? newAgentModel(providers) : undefined);
    return { agent: model?.provider_id ?? "", model: model?.model ?? "", level: initial?.thinking_level ?? "" };
  });
  useLayoutEffect(() => {
    if (!newAgent || initial || value.agent) return;
    const preferred = newAgentModel(providers);
    if (preferred) setValue({ agent: preferred.provider_id, model: preferred.model, level: "" });
  }, [initial, newAgent, providers, value.agent]);
  const trigger = useRef<HTMLButtonElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [session, restart] = useReducer(n => n + 1, 0);
  function toggle(open: boolean) {
    if (open) restart();
    setExpanded(open);
  }
  const agents = agentOptions(providers, value);
  const selected = agents.find(agent => agent.id === value.agent);
  const label = value.agent ? describe(value, selected) : t("选择 Agent（必选）");
  return <div className="model-field">
    <input type="hidden" name="provider" value={value.agent} />
    <input type="hidden" name="model" value={value.model} />
    <input type="hidden" name="thinking" value={value.level} />
    <Popover aria-label={t("选择 Agent 和模型")} className="model-picker" align="start" width={544} gap={6} arrow={false}
      portal={!trigger.current?.closest("dialog")} open={expanded} onOpenChange={toggle}
      trigger={<Button variant="ghost" ref={trigger} className="ui-field model-trigger"
        aria-invalid={invalid || undefined} aria-describedby={invalid ? errorId : undefined}
        aria-label={value.agent ? t("选择 Agent 和模型，当前 {0}", label) : label}
        onKeyDown={event => {
          if (event.key === "ArrowDown" && !event.nativeEvent.isComposing && event.keyCode !== 229) {
            event.preventDefault();
            if (!expanded) event.currentTarget.click();
          }
        }}>
        <span className="model-label">{value.agent ? label : <>{t("选择 Agent")}<span className="ws-required" aria-hidden="true"> *</span></>}</span>
        <Icon name="down" size={16} />
      </Button>}>
      {({ close }) => <ModelPicker key={session} providers={providers} initial={value} saved={initial} onClose={() => {
        close();
        trigger.current?.focus({ preventScroll: true });
      }} onApply={next => {
        setValue(next);
        onApply?.(next);
      }} />}
    </Popover>
    {invalid && <span id={errorId} className="people-error" role="alert">{t("请选择 Agent。")}</span>}
    {withAccount && <AccountField key={value.agent} provider={providers.find(p => p.id === value.agent)} owner={owner}
      changed={!!initial?.provider_id && initial.provider_id !== value.agent} />}
  </div>;
}

function ModelPicker({ initial, saved, providers, onClose, onApply }: {
  initial: Selection; saved?: MemberInput; providers: ProviderStatus[];
  onClose: () => void; onApply: (next: Selection) => void;
}) {
  const panel = useRef<HTMLDivElement>(null);
  const composing = useRef(false);
  const directory = useContext(AgentDirectory);
  const unavailable = !providers.length && (directory.loading || !!directory.error);
  const search = useRef<HTMLInputElement>(null);
  const [draft, setDraft] = useState(initial);
  const [query, setQuery] = useState("");
  const [expanded, setExpanded] = useState<boolean>();
  const [customID, setCustom] = useState<string>();
  const term = query.trim().toLowerCase();
  const agents = agentOptions(providers, draft);
  const filtered = agents.filter(agent => matches(agent, term) || agent.models.some(model => matches(model, term)));
  const exactAgent = term && filtered.find(item => item.id.toLowerCase() === term || item.name.toLowerCase() === term);
  const exactModels = term ? filtered.filter(item => item.models.some(entry =>
    entry.id.toLowerCase() === term || entry.name?.toLowerCase() === term)) : [];
  const candidates = exactModels.length ? exactModels : filtered;
  const agent = exactAgent || candidates.find(item => item.id === draft.agent) || candidates[0];
  const selected = agent?.id === draft.agent;
  const model = selected ? draft.model : "";
  const stored = saved?.provider_id === agent?.id && (saved?.model ?? "") === model;
  const level = selected ? draft.level : "";
  const catalog = agent?.models ?? [];
  const current = catalog.find(entry => entry.id === (model || agent?.inherited));
  const strengths = current?.thinking_levels ?? [];
  const searchingModels = !!term && !!agent && !matches(agent, term);
  const results = searchingModels ? catalog.filter(item => matches(item, term)) : catalog;
  const hidden = results.filter(item => item.is_hidden);
  const showHidden = expanded ?? !!current?.is_hidden;
  const visible = term || showHidden ? results : results.filter(item => !item.is_hidden);
  const next = customID === undefined || customID.trim() === draft.model ? draft : { ...draft, model: customID.trim(), level: "" };
  const editing = selected && customID !== undefined;
  const showLevels = !searchingModels && !editing && (!!strengths.length || !!level);
  const required = !agent || unavailable ? "" : searchingModels ? t("请选择匹配的型号") :
    !selected ? t("请选择 Agent 或模型") : editing && !customID.trim() ? t("请输入模型 ID") : "";
  const canApply = selected && !unavailable && !required;

  useLayoutEffect(() => {
    if (panel.current?.closest(".bot-dialog")) panel.current.scrollIntoView?.({ block: "nearest" });
    panel.current?.querySelector<HTMLElement>('.picker-agents [aria-pressed=true]')?.scrollIntoView?.({ block: "nearest" });
  }, []);

  useLayoutEffect(() => {
    if (!editing) return;
    panel.current?.querySelector<HTMLInputElement>(".picker-models input")?.scrollIntoView?.({ block: "nearest" });
  }, [editing]);

  function pickAgent(id: string) {
    if (id !== draft.agent) {
      setDraft({ agent: id, model: "", level: "" });
      setCustom(undefined);
      setExpanded(undefined);
    }
    setQuery("");
  }

  function pickModel(item: ProviderModel | typeof custom | "") {
    if (!agent) return;
    if (item === custom) {
      pickAgent(agent.id);
      setCustom(model);
      return;
    }
    const id = item ? item.id : "";
    if (!selected || draft.model !== id) setDraft({ agent: agent.id, model: id, level: "" });
    setCustom(undefined);
    setExpanded(!!item && !!item.is_hidden);
    setQuery("");
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (composing.current || event.nativeEvent.isComposing || event.keyCode === 229) {
      if (event.key === "Escape") event.preventDefault();
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      onClose();
      return;
    }
    if (event.key === "Enter" && event.target instanceof HTMLInputElement) event.preventDefault();
    if (event.target === search.current && event.key === "Enter") {
      event.preventDefault();
      if (unavailable) return;
      if (searchingModels) {
        const exact = results.find(item => item.id.toLowerCase() === term || item.name?.toLowerCase() === term);
        if (exact || results.length === 1) pickModel(exact ?? results[0]);
      } else if (agent) pickAgent(agent.id);
      return;
    }
    if (!["ArrowDown", "ArrowUp", "ArrowLeft", "ArrowRight"].includes(event.key)) return;
    const target = event.target as HTMLElement;
    const fromSearch = target === search.current;
    const horizontal = event.key === "ArrowLeft" || event.key === "ArrowRight";
    if (target.tagName === "INPUT" && (!fromSearch || horizontal)) return;
    const columns = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(".picker-column"));
    const index = columns.findIndex(column => column.contains(target));
    if (index < 0 && !fromSearch) return;
    const direction = event.key === "ArrowDown" || event.key === "ArrowRight" ? 1 : -1;
    const column = fromSearch ? columns[searchingModels ? 1 : 0] : columns[index + (horizontal ? direction : 0)];
    if (!column) return;
    event.preventDefault();
    const buttons = Array.from(column.querySelectorAll<HTMLButtonElement>("button:enabled"));
    const active = buttons.findIndex(button => button === target);
    const focus = horizontal ? buttons.find(button => button.getAttribute("aria-pressed") === "true") ?? buttons[0] :
      buttons[active < 0 ? direction > 0 ? 0 : buttons.length - 1 : (active + direction + buttons.length) % buttons.length];
    focus?.focus();
  }

  return <div ref={panel} className="picker-layout" onKeyDown={onKeyDown}
    onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}>
    <Input className="picker-search" ref={search} type="search" leadingIcon={<Icon name="search" size={16} />}
      placeholder={t("搜索所有 Agent 和模型…")} aria-label={t("搜索所有 Agent 和模型")} value={query} onValueChange={setQuery} />
    {directory.error && !directory.loading && <div className="picker-failure" data-empty={unavailable}>
      <AlertBanner variant="danger" size="sm" className="w-full"
        title={<>{t("Agent 目录读取失败。")}{directory.error}{providers.length > 0 && t(" 当前显示上次读取的目录。")}</>}
        action={{ label: t("重试"), onClick: directory.retry }} />
    </div>}
    {unavailable ? directory.loading && <p role="status">{t("正在读取 Agent 目录…")}</p> : agent ? <div className="picker-columns">
      <div className="picker-column picker-agents" role="group" aria-label="Agent">
        {filtered.map(item => <button type="button" key={item.id} aria-label={item.name}
          aria-description={item.detail} data-tip={t("切换")}
          aria-pressed={item.id === draft.agent} data-preview={item.id === agent.id}
          onClick={() => pickAgent(item.id)}>
          {providerBrands.has(`agent:${item.id}`) ? <ProviderIcon identity={`agent:${item.id}`} fallback="terminal" /> :
            <span className="agent-initial">{Array.from(item.name)[0]?.toUpperCase()}</span>}
          {item.id === draft.agent && <Icon name="check" size={12} />}
        </button>)}
      </div>
      <div className="picker-column picker-models" key={agent.id} role="group" aria-label={t("模型")}>
        <ScrollRail mode="menu" />
        <strong aria-live="polite"><span>{agent.name}{!selected && <em>{t("预览")}</em>}</span>
          {agent.detail && <small>{agent.detail}</small>}
        </strong>
        {!searchingModels && <button type="button" aria-pressed={selected && !model && customID === undefined} onClick={() => pickModel("")}>
          <span>{t("沿用 Agent 默认模型")}{agent.inherited && <small> {agent.inherited}</small>}</span>
          {selected && !model && customID === undefined && <Icon name="check" size={14} />}
        </button>}
        {visible.map(item => <button type="button" key={item.id}
          aria-label={[item.name || item.id, item.name && item.name.toLowerCase() !== item.id.toLowerCase() && item.id,
            item.id === agent.inherited && t("默认")].filter(Boolean).join(" ")}
          aria-pressed={item.id === model && customID === undefined} onClick={() => pickModel(item)}>
          <span>{item.name || item.id}{item.name && item.name.toLowerCase() !== item.id.toLowerCase() && <small>{item.id}</small>}</span>
          {item.id === agent.inherited && <small>{t("默认")}</small>}
          {item.id === model && customID === undefined && <Icon name="check" size={14} />}
        </button>)}
        {!term && hidden.length > 0 && <button type="button" aria-expanded={showHidden} onClick={() => setExpanded(!showHidden)}>
          {t("旧版模型（{0}）", hidden.length)}<Icon name={showHidden ? "up" : "down"} size={14} />
        </button>}
        {!searchingModels && <>
          {model && !current && customID === undefined && <button type="button" aria-pressed="true" onClick={() => setCustom(model)}>
            <span>{model}<small>{stored ? t("已保存") : t("当前选择")}{t(" 不在当前目录")}</small></span>
          </button>}
          <button type="button" aria-pressed={selected && customID !== undefined} onClick={() => pickModel(custom)}>{t("自定义模型")}<Icon name="edit" size={14} /></button>
          {selected && customID !== undefined && <Input autoFocus aria-label={t("模型 ID")} placeholder={t("输入模型 ID")}
            value={customID} onValueChange={setCustom} />}
        </>}
      </div>
      {showLevels && <div className="picker-column picker-levels" role="group" aria-label={t("推理级别")}>
        <strong>{t("推理级别")}</strong>
        <button type="button" aria-pressed={selected && !next.level}
          onClick={() => setDraft({ agent: agent.id, model, level: "" })}>{t("沿用默认")}{selected && !next.level && <Icon name="check" size={14} />}</button>
        {strengths.map(item => <button key={item} type="button" aria-pressed={level === item}
          aria-label={[levels.get(item) ?? item, current?.default_thinking_level === item && t("默认")].filter(Boolean).join(" ")}
          onClick={() => setDraft({ agent: agent.id, model, level: item })}>
          <span>{levels.get(item) ?? item}</span>{current?.default_thinking_level === item && <small>{t("默认")}</small>}
          {level === item && <Icon name="check" size={14} />}
        </button>)}
        {selected && next.level && !strengths.includes(next.level) &&
          <button type="button" aria-pressed="true" disabled>
            <span>{levels.get(next.level) ?? next.level} <small>{(stored && saved?.thinking_level === next.level ? t("已保存") : t("当前选择")) + t(" 当前型号未列出")}</small></span>
          </button>}
      </div>}
    </div> : <EmptyState compact align="center" variant={term ? "no-results" : "first-use"}
      title={term ? t("没有匹配的 Agent 或模型") : t("暂无可选 Agent")} />}
    <footer>
      <small aria-live="polite">{required}</small>
      <Button type="button" variant="ghost" onClick={onClose}>{t("取消")}</Button>
      <Button type="button" variant="primary" disabled={!canApply} onClick={() => {
        onApply(next);
        onClose();
      }}>{t("应用选择")}</Button>
    </footer>
  </div>;
}
