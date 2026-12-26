import { useId, useRef, useState } from "react";
import { Icon } from "../../Icon";
import { defaultAppearance, Portrait, readAvatarDraft, resolveAppearance, saveAppearance, shapes, tints, type Appearance } from "../../Avatar";

export function IdentityFields({ name, draft, automatic, onChange, onReset, busy, invalid, workspace }: {
  name?: string; draft: Appearance; automatic?: boolean; onChange: (value: Appearance) => void; onReset: () => void;
  busy: boolean; invalid: boolean; workspace?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const description = useId();
  const { shape, tint } = resolveAppearance(draft);
  const label = tint.name + shape.name;

  function collapse() {
    setOpen(false);
    trigger.current?.focus();
  }

  return <div className="bot-identity" onKeyDown={event => {
    if (!open || event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.preventDefault();
    event.stopPropagation();
    collapse();
  }}>
    <button type="button" className="bot-avatar" ref={trigger} disabled={busy} aria-expanded={open}
      aria-label="选择头像" data-tip="换头像" aria-describedby={description} onClick={() => setOpen(!open)}>
      <span role="img" data-tint={tint.id} aria-label={automatic ? "自动头像示例" : "预览 " + label}><Portrait appearance={draft} size={56} /></span>
      <Icon name="edit" size={12} />
    </button>
    <div className="bot-name">
      <label className="ws-field"><span>名称<span className="ws-required" aria-hidden="true"> *</span></span>
        <input name="name" aria-label="名称" aria-required="true" readOnly={busy} defaultValue={name} autoFocus={workspace}
          aria-invalid={invalid || undefined} aria-describedby={invalid ? description + "-name" : undefined} />
        {invalid && <span id={description + "-name"} className="people-error" role="alert">请输入{workspace ? " Bot " : "成员"}名称。</span>}
      </label>
      <small id={description} aria-live="polite">{automatic ? "自动头像示例，保存成员后自动分配" :
        label + (shape.id === "pumpkin" ? " 固定橙色，" : " ") + (workspace ? "头像保存在工作区" : "头像仅存此浏览器")}</small>
    </div>
    {open && <div className="avatar-editor">
      <AvatarOptions draft={draft} automatic={automatic} disabled={busy} onChange={onChange} />
      <div className="button-row">
        <button type="button" disabled={busy} onClick={onReset}>恢复默认头像</button>
        <button type="button" disabled={busy} className="button-secondary" onClick={collapse}>收起头像选项</button>
      </div>
    </div>}
  </div>;
}

export function AvatarOptions({ draft, automatic, disabled, onChange }: {
  draft: Appearance; automatic?: boolean; disabled?: boolean; onChange: (value: Appearance) => void;
}) {
  const { shape, tint } = draft;
  return <>
    <fieldset disabled={disabled} data-tint={tint.id}>
      <legend>造型</legend>
      <div>{shapes.map(item => <label key={item.id}>
        <input type="radio" name="shape" autoFocus={automatic ? item === shapes[0] : shape === item} aria-label={item.name}
          checked={!automatic && shape === item} onChange={() => onChange({ shape: item, tint })} />
        <Portrait appearance={{ shape: item, tint }} size={32} />
      </label>)}</div>
    </fieldset>
    {shape.id !== "pumpkin" && <fieldset className="avatar-tints" disabled={disabled}>
      <legend>颜色</legend>
      <div>{tints.map(item => <label key={item.id}>
        <input type="radio" name="tint" aria-label={item.name}
          checked={!automatic && tint === item} onChange={() => onChange({ shape, tint: item })} />
        <span data-tint={item.id} style={{ backgroundColor: item.color }} />
      </label>)}</div>
    </fieldset>}
  </>;
}

export function AvatarEditor({ id, onClose }: { id: string; onClose: () => void }) {
  const [draft, setDraft] = useState(() => readAvatarDraft(id));
  const [error, setError] = useState("");
  const preview = resolveAppearance(draft);
  const { shape, tint } = preview;
  return <form className="avatar-editor" aria-label="更换头像" onKeyDown={event => {
    if (event.key === "Escape" && !event.nativeEvent.isComposing && event.nativeEvent.keyCode !== 229) {
      event.preventDefault();
      event.stopPropagation();
      onClose();
    }
  }} onSubmit={event => {
    event.preventDefault();
    try {
      saveAppearance(id, draft);
      onClose();
    } catch {
      setError("无法保存头像，请检查浏览器的本地存储权限。");
    }
  }}>
    <div className="avatar-preview">
      <span role="img" data-tint={tint.id} aria-label={`预览 ${tint.name}${shape.name}`}><Portrait appearance={preview} size={64} /></span>
      <div aria-live="polite"><strong>{tint.name}{shape.name}</strong>
        <p>{shape.id === "pumpkin" && "固定橙色，"}头像仅存此浏览器</p>
      </div>
    </div>
    <AvatarOptions draft={draft} onChange={setDraft} />
    {error && <p role="alert">{error}</p>}
    <div className="button-row">
      <button type="button" onClick={() => setDraft(defaultAppearance(id))}>恢复默认</button>
      <button type="button" className="button-secondary" onClick={onClose}>取消</button>
      <button type="submit" className="primary">保存头像</button>
    </div>
  </form>;
}
