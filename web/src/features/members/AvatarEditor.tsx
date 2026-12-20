import { useState } from "react";
import { defaultAppearance, Portrait, readAvatarDraft, resolveAppearance, saveAppearance, shapes, tints } from "../../Avatar";

export function AvatarEditor({ id, onClose }: { id: string; onClose: () => void }) {
  const [draft, setDraft] = useState(() => readAvatarDraft(id));
  const [error, setError] = useState("");
  const preview = resolveAppearance(draft);
  const { shape, tint } = preview;
  return <form className="avatar-editor" aria-label="更换头像" onKeyDown={event => {
    if (event.key === "Escape") {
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
      <span role="img" aria-label={`预览 ${tint.name}${shape.name}`}><Portrait appearance={preview} size={64} /></span>
      <div><strong>{tint.name}{shape.name}</strong><p>仅保存在此浏览器</p></div>
    </div>
    <fieldset>
      <legend>造型</legend>
      <div>{shapes.map(item => <label key={item.id} data-tip={item.name}>
        <input type="radio" name="shape" autoFocus={shape === item} aria-label={item.name}
          checked={shape === item} onChange={() => setDraft({ ...draft, shape: item })} />
        <Portrait appearance={{ shape: item, tint: draft.tint }} size={32} />
      </label>)}</div>
    </fieldset>
    {shape.id !== "pumpkin" && <fieldset className="avatar-tints">
      <legend>颜色</legend>
      <div>{tints.map(item => <label key={item.id} data-tip={item.name}>
        <input type="radio" name="tint" aria-label={item.name}
          checked={tint === item} onChange={() => setDraft({ shape, tint: item })} />
        <span style={{ backgroundColor: item.color }} />
      </label>)}</div>
    </fieldset>}
    {error && <p role="alert">{error}</p>}
    <div className="button-row">
      <button type="button" onClick={() => setDraft(defaultAppearance(id))}>恢复默认</button>
      <button type="button" className="button-secondary" onClick={onClose}>取消</button>
      <button type="submit" className="primary">保存头像</button>
    </div>
  </form>;
}
