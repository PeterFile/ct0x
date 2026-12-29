import { ScrollRail } from "../../ui/ScrollRail";
import { AccountField } from "./AccountField";
import { createContext, useContext, useId, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import type { MemberInput, ProviderModel, ProviderStatus } from "../../api/types";
import { createPortal } from "react-dom";
import { providerBrands } from "../operations/providerBrands";
import { ProviderIcon } from "../operations/ProviderIcon";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { DialogSurface, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { Input } from "../../ui/Input";
import { Icon } from "../../Icon";
import { connectionCandidates, connectionModelRef } from "../ConnectionModelSelect";
import "./model-picker.css";

const custom = "@custom";
export const AgentDirectory = createContext<{ loading?: boolean; error?: string; retry?: () => void }>({});
export const levels = new Map(Object.entries({
  off: "关闭", none: "无", minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "极高",
  max: "最高", ultra: "超高", persistent: "持续", auto: "自动",
}));

type Selection = { agent: string; model: string; level: string };
type PickerAnchor = { anchor: HTMLButtonElement; origin: DOMRect };
type Agent = { id: string; name: string; detail?: string; models: ProviderModel[]; inherited?: string };

function agentOptions(providers: ProviderStatus[], selection: Selection) {
  const agents: Agent[] = providers.filter(provider => provider.transport !== "pty" || provider.pty_agent).map(provider => {
    const models: ProviderModel[] = provider.models?.length ? provider.models :
      connectionCandidates(provider).map(entry => ({ id: connectionModelRef(entry) }));
    return {
      id: provider.id, name: provider.display_name || provider.id, models,
      inherited: models.find(entry => entry.is_default)?.id ?? connectionModelRef(provider.connection?.resolved_model),
      detail: provider.install === "missing" ? "未安装" : provider.install === "incompatible" ? "不兼容" : provider.version,
    };
  });
  if (selection.agent && !providers.some(provider => provider.id === selection.agent)) {
    agents.push({ id: selection.agent, name: selection.agent, detail: "仅有已存记录", models: [] });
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
    model?.name || selection.model || "默认模型",
    selection.level ? levels.get(selection.level) ?? selection.level : "默认推理",
  ].join(" ");
}

function localHTTP(providers: ProviderStatus[], value: Selection, agent?: Agent) {
  const model = value.model || agent?.inherited;
  const manual = value.model && !agent?.models.some(item => item.id === value.model);
  return connectionCandidates(providers.find(provider => provider.id === value.agent)).some(entry =>
    entry.local_http && (manual || connectionModelRef(entry) === model));
}

const warning = "HTTP 会明文传输消息和凭据，请仅使用可信的服务和网络。平台核对配置和模型 ID，无法验证服务进程身份。";

export function ModelFields({ providers, initial, owner, invalid, onApply, withAccount = true }: {
  providers: ProviderStatus[]; initial?: MemberInput; owner?: string; invalid?: boolean; onApply?: (value: Selection) => void;
  withAccount?: boolean;
}) {
  const errorId = useId();
  const [value, setValue] = useState<Selection>({
    agent: initial?.provider_id ?? "", model: initial?.model ?? "", level: initial?.thinking_level ?? "",
  });
  const [picker, setPicker, key] = useDialogEntry<PickerAnchor>();
  const [expanded, setExpanded] = useState(false);
  const agents = agentOptions(providers, value);
  const selected = agents.find(agent => agent.id === value.agent);
  const label = value.agent ? describe(value, selected) : "选择 Agent（必选），模型和推理可沿用默认";
  function open(anchor: HTMLButtonElement) {
    setPicker({ anchor, origin: anchor.getBoundingClientRect() });
    setExpanded(true);
  }

  return <div className="model-field">
    <input type="hidden" name="provider" value={value.agent} />
    <input type="hidden" name="model" value={value.model} />
    <input type="hidden" name="thinking" value={value.level} />
    <button type="button" className="model-trigger" aria-haspopup="dialog" aria-expanded={expanded}
      aria-invalid={invalid || undefined} aria-describedby={invalid ? errorId : undefined}
      aria-label={value.agent ? "选择 Agent 和模型，当前 " + label : label}
      onClick={event => open(event.currentTarget)} onKeyDown={event => {
        if (event.key === "ArrowDown" && !event.nativeEvent.isComposing && event.keyCode !== 229) {
          event.preventDefault();
          open(event.currentTarget);
        }
      }}>
      {value.agent ? <ProviderIcon identity={`agent:${value.agent}`} fallback="terminal" /> : <Icon name="cpu" size={18} />}
      <span>{value.agent ? label : <>选择 Agent<span className="ws-required" aria-hidden="true"> *</span><small>模型和推理可沿用默认</small></>}</span>
      <Icon name="down" size={16} />
    </button>
    {invalid && <span id={errorId} className="people-error" role="alert">请选择 Agent。</span>}
    {withAccount && <AccountField key={value.agent} provider={providers.find(p => p.id === value.agent)} owner={owner}
      changed={!!initial?.provider_id && initial.provider_id !== value.agent} />}
    {!expanded && localHTTP(providers, value, selected) && <AlertBanner variant="warning" size="sm" announce={false} title={warning} />}
    {picker && createPortal(<ModelPicker key={key} {...picker} providers={providers} initial={value} saved={initial}
      onClose={() => setExpanded(false)} onExitComplete={() => setPicker(undefined)} onApply={next => {
        setValue(next);
        onApply?.(next);
      }} />, document.body)}
  </div>;
}

function ModelPicker({ anchor, origin, initial, saved, providers, onClose, onExitComplete, onApply }: PickerAnchor & {
  initial: Selection; saved?: MemberInput; providers: ProviderStatus[];
  onClose: () => void; onExitComplete: () => void; onApply: (next: Selection) => void;
}) {
  const dialog = useDialogExit(onExitComplete);
  const modal = useRef<HTMLDialogElement>(null);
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
  const chosen = agents.find(item => item.id === next.agent);
  const showWarning = localHTTP(providers, next, chosen);
  const editing = selected && customID !== undefined;
  const reasoningHint = searchingModels ? "选定型号后可调整" : editing ? "自定义时不可选" :
    !strengths.length && !level ? "未提供可选级别" : "";
  const required = !agent || unavailable ? "" : searchingModels ? "请选择匹配的型号" :
    !selected ? "请选择 Agent 或模型" : editing && !customID.trim() ? "请输入模型 ID" : "";
  const canApply = !!chosen && selected && !unavailable && !required;

  useLayoutEffect(() => {
    if (!dialog.open) return;
    const node = modal.current!;
    node.querySelector<HTMLElement>('.picker-agents [aria-pressed=true]')?.scrollIntoView?.({ block: "nearest" });
    function position() {
      const rect = anchor.getClientRects().length ? anchor.getBoundingClientRect() : origin;
      const { offsetWidth: width, offsetHeight: height } = node;
      const below = rect.bottom + 6;
      const above = rect.top - height - 6;
      node.style.left = Math.max(8, Math.min(rect.left, window.innerWidth - width - 8)) + "px";
      node.style.top = (below + height <= window.innerHeight - 8 ? below : above >= 8 ? above :
        Math.max(8, (window.innerHeight - height) / 2)) + "px";
      node.querySelector<HTMLElement>(".picker-column :focus")?.scrollIntoView?.({ block: "nearest" });
    }
    position();
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(position);
    observer?.observe(node);
    window.addEventListener("resize", position);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", position);
    };
  }, [anchor, origin, dialog.open]);

  useLayoutEffect(() => {
    if (!editing) return;
    modal.current?.querySelector<HTMLInputElement>(".picker-models input")?.scrollIntoView?.({ block: "nearest" });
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

  function onKeyDown(event: KeyboardEvent<HTMLDialogElement>) {
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    if (event.key === "Escape") {
      event.preventDefault();
      dialog.onDismiss();
      return;
    }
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

  return <DialogSurface {...dialog} ref={modal} trigger={anchor} initialFocus={search} onClose={onClose}
    className="model-picker" aria-label="选择 Agent 和模型" onKeyDown={onKeyDown}>
    <div className="picker-layout">
      <Input className="picker-search" ref={search} type="search" leadingIcon={<Icon name="search" size={16} />}
        placeholder="搜索所有 Agent 和模型…" aria-label="搜索所有 Agent 和模型" value={query} onValueChange={setQuery} />
      {directory.error && !directory.loading && <div className="picker-failure" data-empty={unavailable}>
        <AlertBanner variant="danger" size="sm" className="w-full"
          title={<>Agent 目录读取失败。{directory.error}{providers.length > 0 && " 当前显示上次读取的目录。"}</>}
          action={{ label: "重试", onClick: directory.retry }} />
      </div>}
      {unavailable ? directory.loading && <p role="status">正在读取 Agent 目录…</p> : agent ? <div className="picker-columns">
        <div className="picker-column picker-agents" role="group" aria-label="Agent">
          {filtered.map(item => <button type="button" key={item.id} aria-label={item.name}
            aria-description={item.detail}
            aria-pressed={item.id === draft.agent} data-preview={item.id === agent.id}
            onClick={() => pickAgent(item.id)}>
            {providerBrands.has(`agent:${item.id}`) ? <ProviderIcon identity={`agent:${item.id}`} fallback="terminal" /> :
              <span className="agent-initial">{Array.from(item.name)[0]?.toUpperCase()}</span>}
          </button>)}
        </div>
        <div className="picker-column picker-models" key={agent.id} role="group" aria-label="模型">
          <ScrollRail mode="menu" />
          <strong aria-live="polite"><span>{agent.name}{!selected && <em>预览</em>}</span>
            {agent.detail && <small>{agent.detail}</small>}
          </strong>
          {!searchingModels && <button type="button" aria-pressed={selected && !model && customID === undefined} onClick={() => pickModel("")}>
            <span>沿用 Agent 默认模型{agent.inherited && <small> {agent.inherited}</small>}</span>
          </button>}
          {visible.map(item => <button type="button" key={item.id}
            aria-label={[item.name || item.id, item.name && item.name.toLowerCase() !== item.id.toLowerCase() && item.id,
              item.id === agent.inherited && "默认"].filter(Boolean).join(" ")}
            aria-pressed={item.id === model && customID === undefined} onClick={() => pickModel(item)}>
            <span>{item.name || item.id}{item.name && item.name.toLowerCase() !== item.id.toLowerCase() && <small>{item.id}</small>}</span>
            {item.id === agent.inherited && <small>默认</small>}
          </button>)}
          {!term && hidden.length > 0 && <button type="button" aria-expanded={showHidden} onClick={() => setExpanded(!showHidden)}>
            旧版模型（{hidden.length}）<Icon name={showHidden ? "up" : "down"} size={14} />
          </button>}
          {!searchingModels && <>
            {model && !current && customID === undefined && <button type="button" aria-pressed="true" onClick={() => setCustom(model)}>
              <span>{model}<small>{stored ? "已保存" : "表单值"} 不在当前目录</small></span>
            </button>}
            <button type="button" aria-pressed={selected && customID !== undefined} onClick={() => pickModel(custom)}>自定义模型<Icon name="edit" size={14} /></button>
            {selected && customID !== undefined && <Input autoFocus aria-label="模型 ID" placeholder="输入模型 ID"
              value={customID} onValueChange={setCustom} />}
          </>}
        </div>
        <div className="picker-column picker-levels" role="group" aria-label="推理级别">
          <strong>推理级别</strong>
          <button type="button" disabled={!!reasoningHint} aria-description={reasoningHint || undefined}
            aria-pressed={selected && !next.level} onClick={() => setDraft({ agent: agent.id, model, level: "" })}>沿用默认</button>
          {reasoningHint && <small>{reasoningHint}</small>}
          {!searchingModels && !editing && strengths.map(item => <button key={item} type="button" aria-pressed={level === item}
            aria-label={[levels.get(item) ?? item, current?.default_thinking_level === item && "默认"].filter(Boolean).join(" ")}
            onClick={() => setDraft({ agent: agent.id, model, level: item })}>
            <span>{levels.get(item) ?? item}</span>{current?.default_thinking_level === item && <small>默认</small>}
          </button>)}
          {!searchingModels && selected && next.level && (editing || !strengths.includes(next.level)) &&
            <button type="button" aria-pressed="true" disabled>
              <span>{levels.get(next.level) ?? next.level} <small>{editing ? "沿用原值" :
                (stored && saved?.thinking_level === next.level ? "已保存" : "表单值") + " 当前型号未列出"}</small></span>
            </button>}
        </div>
      </div> : <EmptyState compact align="center" variant={term ? "no-results" : "first-use"}
        title={term ? "没有匹配的 Agent 或模型" : "暂无可选 Agent"} />}
      {showWarning && <AlertBanner variant="warning" size="sm" announce={false} title={warning} />}
      <footer>
        <small aria-live="polite">{chosen && <span>{describe(next, chosen)}</span>}
          {required && <span>{required}</span>}
        </small>
        <Button type="button" variant="ghost" onClick={dialog.onDismiss}>取消</Button>
        <Button type="button" variant="primary" disabled={!canApply} onClick={() => {
          if (!modal.current?.open) return;
          onApply(next);
          dialog.onDismiss();
        }}>应用选择</Button>
      </footer>
    </div>
  </DialogSurface>;
}
