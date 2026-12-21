import { useState } from "react";
import { defaultAppearance, Portrait, readAvatarDraft, resolveAppearance, saveAppearance, shapes, tints, type Appearance } from "../../Avatar";

export function AvatarOptions({ draft, automatic, disabled, onChange }: {
  draft: Appearance; automatic?: boolean; disabled?: boolean; onChange: (value: Appearance) => void;
}) {
  const { shape, tint } = draft;
  return <>
    <fieldset disabled={disabled} data-tint={tint.id}>
      <legend>造型</legend>
      <div>{shapes.map(item => <label key={item.id} data-tip={item.name}>
        <input type="radio" name="shape" autoFocus={automatic ? item === shapes[0] : shape === item} aria-label={item.name}
          checked={!automatic && shape === item} onChange={() => onChange({ shape: item, tint })} />
        <Portrait appearance={{ shape: item, tint }} size={32} />
      </label>)}</div>
    </fieldset>
    {shape.id !== "pumpkin" && <fieldset className="avatar-tints" disabled={disabled}>
      <legend>颜色</legend>
      <div>{tints.map(item => <label key={item.id} data-tip={item.name}>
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
        <p>{shape.id === "pumpkin" && "固定橙色 · "}头像仅存此浏览器</p>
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
