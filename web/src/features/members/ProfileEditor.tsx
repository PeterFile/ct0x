import { t } from "../../i18n/members";
import { getLocale } from "../../i18n";
import { useLayoutEffect, useReducer, useRef, useState, type FormEvent, type ReactNode } from "react";
import { api, errorText, pendingWrites, request, type Write } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { AgentProfile, Bot, BotCreation, BotInput, ProfileInput, ProviderStatus, SkillSnapshot } from "../../api/types";
import { defaultAppearance, resolveAppearance, storedAppearance, type Appearance } from "../../Avatar";
import { useSettingsExit } from "../../shell/settingsExit";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { ChipInput } from "../../ui/TagInput";
import { Textarea } from "../../ui/Textarea";
import { BotAppearance } from "./AvatarEditor";
import { ModelFields } from "./ModelFields";
import { peopleInput } from "./peopleInput";
import "./template-editor.css";

const versionId = /^[a-f0-9]{64}$/;

export function SkillInput({ skills, autoFocus, onChange, workspace, botId }: {
  skills?: string[]; autoFocus?: boolean; onChange: () => void; workspace?: boolean; botId?: string;
}) {
  const [browse, setBrowse] = useState(false);
  const pinned = skills?.some(item => versionId.test(item));
  const catalog = useCatalog<SkillSnapshot>(workspace && (browse || pinned) ? api + "/skills" : "", 0);
  const suggestions = catalog.data?.filter(item => (item.source === "user" || item.source === "builtin") &&
    !item.project_id && !item.channel_id && !item.source_missing && !item.conflict &&
    !item.access?.removed && !item.access?.disabled &&
    (!item.access?.bot_ids?.length || botId && item.access.bot_ids.includes(botId))).map(item => ({
    value: item.id, matchName: item.name, label: item.name + " · " + (item.source === "builtin" ? t("内置") : t("工作区")),
    description: item.description ?? "",
  }));
  const field = <ChipInput name="skills" label={t("技能")} aria-label={t("技能")}
    placeholder={t("例如 go, sqlite, review")} autoFocus={autoFocus}
    validate={null} avatars={false} separators={/[\n,，]/} allowDuplicates commitOnBlur={false}
    suggestions={suggestions} inlineSuggestions={workspace}
    displayValue={value => versionId.test(value) ? t("已绑定版本") : value}
    hint={workspace && (catalog.error ? t("技能库读取失败，仍可输入技能名称。") : t("输入名称查找工作区技能，选择后绑定该版本。"))}
    defaultValue={skills} onValueChange={onChange} />;
  return workspace ? <div onFocusCapture={() => setBrowse(true)}>{field}</div> : field;
}

function matchesTemplate(value: unknown, body: ProfileInput, initial?: AgentProfile) {
  const profile = value as AgentProfile | undefined;
  return !!profile?.id && !profile.archived_at &&
    (!initial || initial.id === profile.id && initial.workspace_id === profile.workspace_id) &&
    profile.name === body.name && profile.role === body.role && profile.provider_id === body.provider_id &&
    (profile.model ?? "") === body.model && (profile.thinking_level ?? "") === body.thinking_level &&
    JSON.stringify(profile.skills ?? []) === JSON.stringify(body.skills ?? []);
}

export type BotSource = { kind: "blank"; item?: never } | { kind: "template"; item?: AgentProfile } | { kind: "copy"; item?: Bot };

export function BotSourceControl({ source, onChange }: { source: BotSource; onChange: (next: BotSource) => void }) {
  return <>
    <SegmentedControl<BotSource["kind"]> label={t("创建方式")} value={source.kind}
      items={[{ value: "blank", label: t("从空白开始") }, { value: "template", label: t("使用模板") },
        { value: "copy", label: t("复制已有 Bot") }]}
      onChange={kind => { if (kind !== source.kind) onChange({ kind }); }} />
    {source.kind === "copy" && <p className="people-hint">{t("复制角色、模型、头像、技能和工具限制。聊天、记忆和频道成员关系保留在原 Bot。")}</p>}
    {source.item && <div className="button-row">
      <span className="people-hint">{source.item.name}</span>
      <Button type="button" variant="link" onClick={() => onChange({ kind: source.kind })}>{t("重新选择")}</Button>
    </div>}
  </>;
}

type EditorProps = {
  providers: ProviderStatus[]; close: () => void; saved: (chatId?: string) => void; blocked?: ReactNode;
} & ({ kind: "template"; record?: AgentProfile; source?: never; onSourceChange?: never } |
  { kind: "bot"; record?: Bot; source: BotSource; onSourceChange?: (next: BotSource) => void });

export function ProfileEditor({ kind, record, source, onSourceChange, providers, close, saved, blocked }: EditorProps) {
  const bot = kind === "bot";
  const template = source?.kind === "template" ? source.item : undefined;
  const copy = source?.kind === "copy" ? source.item : undefined;
  const profile = record ?? source?.item;
  const publicRole = bot ? record?.public_role : undefined;
  const [original] = useState(() => bot && storedAppearance(record?.id ?? crypto.randomUUID(), record?.avatar ?? copy?.avatar));
  const [avatar, setAvatar] = useState<Appearance>();
  const form = useRef<HTMLFormElement>(null);
  const composing = useRef(false);
  const keep = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const submitButton = useRef<HTMLButtonElement>(null);
  const initial = useRef<string>(undefined);
  const [modified, setModified] = useState(false);
  const [invalid, setInvalid] = useState({ name: false, role: false, agent: false });
  const [revision, changed] = useReducer(n => n + 1, 0);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [pending, setPending] = useState<Write>();
  const [exit, setExit] = useState<() => void>();
  const path = api + (bot ? "/bots" : "/agent-profiles") + (record ? "/" + encodeURIComponent(record.id) : "");
  const method = record ? "PUT" : "POST";
  const dirty = modified || !!(avatar && original && (avatar.shape !== original.shape || avatar.tint !== original.tint));

  useLayoutEffect(() => {
    const data = new FormData(form.current!);
    const values = JSON.stringify([...data].filter(([key]) => !["auth_revision", "shape", "tint"].includes(key)));
    initial.current ??= values;
    setModified(values !== initial.current);
    const input = peopleInput(data);
    setInvalid(previous => ({
      name: previous.name && !input.name, role: previous.role && !input.role, agent: previous.agent && !input.provider_id,
    }));
    setFailure("");
  }, [revision]);

  useLayoutEffect(() => {
    if (exit) keep.current?.focus();
    else if (failure && !busy) {
      submitButton.current?.focus({ preventScroll: true });
      submitButton.current?.scrollIntoView?.({ block: "nearest" });
    }
  }, [exit, failure, busy]);

  function continueEditing() {
    setExit(undefined);
    requestAnimationFrame(() => cancel.current?.focus());
  }

  function leave(action: () => void) {
    if (busy) return;
    if (exit) continueEditing();
    else if (dirty || pending) setExit(() => action);
    else action();
  }

  useSettingsExit(leave);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || exit || composing.current || (blocked && !pending)) return;
    let body = pending?.body as ProfileInput | BotCreation | undefined;
    if (!body) {
      const data = new FormData(event.currentTarget);
      const input = peopleInput(data);
      const { name, role, provider_id } = input;
      if (!name || !role || !provider_id) {
        setInvalid({ name: !name, role: !role, agent: !provider_id });
        event.currentTarget.querySelector<HTMLElement>(!name ? "[name=name]" : !role ? "[name=role]" : ".model-trigger")?.focus();
        return;
      }
      if (original) {
        const { shape, tint } = resolveAppearance(avatar ?? original);
        const { model, thinking_level, skills } = input;
        const summary = String(data.get("public_role") ?? "").trim();
        const details: BotInput = { name, role, public_role: summary !== (publicRole ?? "") ? summary : undefined,
          provider_id, model, thinking_level, skills, avatar: { shape: shape.id, tint: tint.id } };
        body = record ? details : { ...details, template_profile_id: template?.id, greeting_locale: getLocale(), tools: copy?.tools };
      } else body = { ...input, name, role, provider_id };
    }
    const content = body;
    setFailure("");
    setBusy(true);
    try {
      const savedProfile = await request<Bot | AgentProfile>(path, { method, body, key: pending?.key,
        confirmReceipt: bot ? copy && (value => {
          const result = value as Bot;
          return result.id !== copy.id && JSON.stringify(result.tools ?? []) === JSON.stringify(copy.tools ?? []);
        }) : value => matchesTemplate(value, content, record) });
      saved(bot && !record && "primary_chat_id" in savedProfile ? savedProfile.primary_chat_id : undefined);
    } catch (error) {
      setPending(pendingWrites().find(write => write.path === path && write.method === method &&
        JSON.stringify(write.body) === JSON.stringify(content)));
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return <form className="ws-form people-editor template-editor" ref={form} onSubmit={submit} aria-busy={busy}
    onCompositionStart={() => { composing.current = true; }} onCompositionEnd={() => { composing.current = false; }}
    onPaste={event => { if (event.defaultPrevented) changed(); }}
    onChange={event => { if (event.currentTarget.contains(event.target)) changed(); }} onKeyDown={event => {
      if (event.key !== "Escape" || composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
          !event.currentTarget.contains(event.target as Node)) return;
      event.preventDefault();
      event.stopPropagation();
      leave(close);
    }}>
    <div className="template-heading">
      <h2>{record ? bot ? t("编辑 Bot") : t("编辑模板") : bot ? t("新建 Bot") : t("新建模板")}</h2>
      {pending ? <span>{t("保存待确认")}</span> : dirty && !busy && <span>{t("未保存")}</span>}
    </div>
    <fieldset disabled={busy || !!pending || !!exit} aria-label={bot ? t("Bot 资料") : t("模板资料")}>
      {source && onSourceChange && <BotSourceControl source={source} onChange={next => leave(() => onSourceChange(next))} />}
      {original && <BotAppearance draft={avatar ?? original} onChange={setAvatar}
        onReset={() => setAvatar(record ? defaultAppearance(record.id) : original)} />}
      <Input name="name" autoFocus label={<>{t("名称")}<span className="ws-required" aria-hidden="true"> *</span></>}
        aria-label={t("名称")} aria-required="true" placeholder={bot ? undefined : t("例如：后端工程师")} defaultValue={copy ? t("{0}的副本", copy.name) : profile?.name}
        error={invalid.name && (bot ? t("请输入 Bot 名称。") : t("请输入模板名称。"))} />
      {bot && <Input name="public_role" label={t("公开职责")} aria-label={t("公开职责")} maxLength={80}
        placeholder={t("例如：核对发票并整理月报")} defaultValue={copy?.public_role ?? publicRole}
        hint={t("其他 Bot 可按公开职责分工。下方的角色和规则不会加入花名册。")} />}
      <Textarea name="role" label={<>{t("角色")}<span className="ws-required" aria-hidden="true"> *</span></>}
        aria-label={t("角色")} aria-required="true" placeholder={t("描述职责、偏好与协作边界")}
        defaultValue={profile?.role} error={invalid.role && (bot ? t("请输入 Bot 角色。") : t("请输入模板角色。"))} />
      <ModelFields providers={providers} newAgent={bot && !profile} initial={profile} owner={profile?.id} invalid={invalid.agent} onApply={changed} withAccount={!bot} />
      <SkillInput skills={profile?.skills} onChange={changed} workspace={bot} botId={record?.id} />
    </fieldset>
    {!pending && blocked}
    {failure && <div role="alert" className="template-failure">{failure}{pending && t(" 原请求见「写入待确认」。")}</div>}
    {exit ? <div className="template-exit">
      <p role="alert">{pending ? t("退出后，原请求仍保留在「写入待确认」。") : bot ? t("离开会放弃本次 Bot 修改。") : t("离开会放弃本次模板修改。")}</p>
      <div className="button-row">
        <Button type="button" ref={keep} variant="secondary" onClick={continueEditing}>{pending ? t("留在此处") : t("继续编辑")}</Button>
        <Button type="button" variant={pending ? "secondary" : "destructive"} onClick={exit}>{pending ? t("退出编辑") : t("放弃修改")}</Button>
      </div>
    </div> : <div className="button-row">
      <Button type="button" ref={cancel} variant="secondary" disabled={busy} onClick={() => leave(close)}>{bot ? t("返回 Bot 列表") : t("返回模板列表")}</Button>
      <Button type="submit" ref={submitButton} variant="primary" disabled={busy || !!blocked && !pending}>
        {busy ? t("正在保存…") : pending ? t("原样重试") : record ? t("保存更改") : bot ? t("创建 Bot") : t("创建模板")}
      </Button>
    </div>}
  </form>;
}
