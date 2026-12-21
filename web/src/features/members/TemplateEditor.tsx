import { useId, useLayoutEffect, useReducer, useRef, useState, type FormEvent } from "react";
import { api, errorText, pendingWrites, request } from "../../api/client";
import type { AgentProfile, ProfileInput, ProviderStatus } from "../../api/types";
import { useSettingsExit } from "../../shell/settingsExit";
import { ModelFields } from "./ModelFields";
import { peopleInput } from "./peopleInput";
import "./template-editor.css";

function matchesTemplate(value: unknown, body: ProfileInput, initial?: AgentProfile) {
  const profile = value as AgentProfile | undefined;
  return !!profile?.id && !profile.archived_at &&
    (!initial || initial.id === profile.id && initial.workspace_id === profile.workspace_id) &&
    profile.name === body.name && profile.role === body.role && profile.provider_id === body.provider_id &&
    (profile.model ?? "") === body.model && (profile.thinking_level ?? "") === body.thinking_level &&
    JSON.stringify(profile.skills ?? []) === JSON.stringify(body.skills ?? []);
}

export function TemplateEditor({ profile, providers, close, saved }: {
  profile?: AgentProfile; providers: ProviderStatus[]; close: () => void; saved: () => void;
}) {
  const form = useRef<HTMLFormElement>(null);
  const keep = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const submitButton = useRef<HTMLButtonElement>(null);
  const initial = useRef<string>(undefined);
  const id = useId();
  const [modified, setModified] = useState(false);
  const [invalid, setInvalid] = useState({ name: false, role: false, agent: false });
  const [revision, changed] = useReducer(n => n + 1, 0);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [pending, setPending] = useState<ProfileInput>();
  const [exit, setExit] = useState<() => void>();
  const path = api + "/agent-profiles" + (profile ? "/" + encodeURIComponent(profile.id) : "");
  const method = profile ? "PUT" : "POST";

  useLayoutEffect(() => {
    const data = new FormData(form.current!);
    const values = JSON.stringify([...data].filter(([key]) => key !== "auth_revision"));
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
    else if (modified || pending) setExit(() => action);
    else action();
  }

  useSettingsExit(leave);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || exit) return;
    let body = pending;
    if (!body) {
      const input = peopleInput(new FormData(event.currentTarget));
      const { name, role, provider_id } = input;
      if (!name || !role || !provider_id) {
        setInvalid({ name: !name, role: !role, agent: !provider_id });
        event.currentTarget.querySelector<HTMLElement>(!name ? "[name=name]" : !role ? "[name=role]" : ".model-trigger")?.focus();
        return;
      }
      body = { ...input, name, role, provider_id };
    }
    const content = body;
    setFailure("");
    setBusy(true);
    try {
      await request<AgentProfile>(path, { method, body, confirmReceipt: value => matchesTemplate(value, content, profile) });
      saved();
    } catch (error) {
      const unknown = pendingWrites().some(write => write.path === path && write.method === method &&
        JSON.stringify(write.body) === JSON.stringify(content));
      setPending(unknown ? content : undefined);
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return <form className="ws-form people-editor template-editor" ref={form} onSubmit={submit} aria-busy={busy}
    onChange={event => { if (event.currentTarget.contains(event.target)) changed(); }} onKeyDown={event => {
      if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 ||
          !event.currentTarget.contains(event.target as Node)) return;
      event.preventDefault();
      event.stopPropagation();
      leave(close);
    }}>
    <div className="template-heading">
      <h2>{profile ? "编辑模板" : "新建模板"}</h2>
      {pending ? <span>保存待确认</span> : modified && !busy && <span>未保存</span>}
    </div>
    <fieldset disabled={busy || !!pending || !!exit} aria-label="模板资料">
      <label className="ws-field">
        <span>名称<span className="ws-required" aria-hidden="true"> *</span></span>
        <input name="name" autoFocus aria-label="名称" aria-required="true" placeholder="例如：后端工程师" defaultValue={profile?.name}
          aria-invalid={invalid.name || undefined} aria-describedby={invalid.name ? id + "-name" : undefined} />
        {invalid.name && <span className="people-error" id={id + "-name"} role="alert">请输入模板名称。</span>}
      </label>
      <label className="ws-field">
        <span>角色<span className="ws-required" aria-hidden="true"> *</span></span>
        <textarea name="role" rows={3} aria-label="角色" aria-required="true" placeholder="描述职责、偏好与协作边界"
          defaultValue={profile?.role} aria-invalid={invalid.role || undefined} aria-describedby={invalid.role ? id + "-role" : undefined} />
        {invalid.role && <span className="people-error" role="alert" id={id + "-role"}>请输入模板角色。</span>}
      </label>
      <ModelFields providers={providers} initial={profile} owner={profile?.id} invalid={invalid.agent} onApply={changed} />
      <label className="ws-field">
        <span>技能<span className="muted">（选填）</span></span>
        <textarea name="skills" aria-label="技能" placeholder="例如：go, sqlite, review" aria-describedby={id + "-skills"}
          defaultValue={profile?.skills?.join("\n")} rows={2} />
        <span className="people-hint" id={id + "-skills"}>用逗号或换行分隔</span>
      </label>
    </fieldset>
    {failure && <div role="alert" className="template-failure">{failure}{pending && " 原请求见「写入待确认」。"}</div>}
    {exit ? <div className="template-exit">
      <p role="alert">{pending ? "退出后，原请求仍保留在「写入待确认」。" : "离开会放弃本次模板修改。"}</p>
      <div className="button-row">
        <button type="button" ref={keep} className="button-secondary" onClick={continueEditing}>{pending ? "留在此处" : "继续编辑"}</button>
        <button type="button" className={pending ? "button-secondary" : "danger"} onClick={exit}>{pending ? "退出编辑" : "放弃修改"}</button>
      </div>
    </div> : <div className="button-row">
      <button type="button" ref={cancel} className="button-secondary" disabled={busy} onClick={() => leave(close)}>返回模板列表</button>
      <button type="submit" ref={submitButton} className="primary" disabled={busy}>{busy ? "正在保存…" : pending ? "原样重试" : "保存模板"}</button>
    </div>}
  </form>;
}
