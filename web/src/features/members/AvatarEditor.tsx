import { t } from "../../i18n/members";
import { useRef, useState, type RefObject } from "react";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Popover } from "../../ui/Popover";
import { Input } from "../../ui/Input";
import { defaultAppearance, Portrait, readAvatarDraft, resolveAppearance, saveAppearance, shapes, tints, type Appearance } from "../../Avatar";
import "./avatar.css";

export function IdentityFields({ name, draft, automatic, onChange, onReset, busy, invalid }: {
  name?: string; draft: Appearance; automatic?: boolean; onChange: (value: Appearance) => void; onReset: () => void;
  busy: boolean; invalid: boolean;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const initial = useRef<HTMLInputElement>(null);
  const { shape, tint } = resolveAppearance(draft);
  const label = t("{0}{1}", tint.name, shape.name);

  return <div className="bot-identity">
    <Popover aria-label={t("选择头像")} width={340} align="start" arrow={false} initialFocus={initial}
      className="avatar-picker" trigger={<button type="button" className="bot-avatar" ref={trigger} disabled={busy}
        aria-label={t("选择头像")} data-tip={t("换头像")} aria-description={automatic ? t("自动头像示例，保存成员后自动分配") :
          shape.id === "pumpkin" ? t("{0} 固定橙色，头像仅存此浏览器", label) : t("{0} 头像仅存此浏览器", label)}>
        <span role="img" data-tint={tint.id} aria-label={automatic ? t("自动头像示例") : t("预览 {0}", label)}><Portrait appearance={draft} size={56} /></span>
        <Icon name="edit" size={12} />
      </button>}>
      {({ close }) => <div className="avatar-editor" onKeyDown={event => {
        if (event.key === "Escape" && !event.nativeEvent.isComposing && event.nativeEvent.keyCode !== 229) {
          trigger.current?.focus({ preventScroll: true });
        }
      }}>
        <AvatarOptions draft={draft} initial={initial} automatic={automatic} disabled={busy} onChange={onChange} />
        <div className="button-row">
          <Button type="button" variant="ghost" disabled={busy} onClick={onReset}>{t("恢复默认头像")}</Button>
          <Button type="button" disabled={busy} variant="secondary" onClick={() => {
            close();
            trigger.current?.focus();
          }}>{t("收起头像选项")}</Button>
        </div>
      </div>}
    </Popover>
    <div className="bot-name">
      <Input name="name" label={<>{t("名称")}<span className="ws-required" aria-hidden="true"> *</span></>}
        aria-label={t("名称")} aria-required="true" readOnly={busy} defaultValue={name}
        error={invalid && t("请输入成员名称。")} />
    </div>
  </div>;
}

export function BotAppearance({ draft, onChange, onReset }: {
  draft: Appearance; onChange: (value: Appearance) => void; onReset: () => void;
}) {
  const { shape, tint } = resolveAppearance(draft);
  return <div className="avatar-editor bot-appearance">
    <div className="bot-preview">
      <span role="img" data-tint={tint.id} aria-label={t("预览 {0}{1}", tint.name, shape.name)}><Portrait appearance={draft} size={80} /></span>
      <Button variant="icon" aria-label={t("恢复默认头像")} data-tip={t("恢复")} onClick={onReset}>
        <Icon name="refresh" size={14} />
      </Button>
    </div>
    <AvatarOptions draft={draft} inline onChange={onChange} />
  </div>;
}

function AvatarOptions({ draft, automatic, disabled, onChange, inline, initial }: {
  inline?: boolean; initial?: RefObject<HTMLInputElement | null>;
  draft: Appearance; automatic?: boolean; disabled?: boolean; onChange: (value: Appearance) => void;
}) {
  const { shape, tint } = draft;
  const fixed = shape.id === "pumpkin";
  const selected = resolveAppearance(draft).tint;
  const colors = (inline || !fixed) && <fieldset className="avatar-tints" disabled={disabled || fixed}>
    <legend className={inline ? "sr-only" : undefined}>{t("颜色")}</legend>
    <div>{tints.map(item => <label key={item.id}>
      <input type="radio" name="tint" aria-label={item.name}
        checked={!automatic && selected === item} onChange={() => onChange({ shape, tint: item })} />
      <span data-tint={item.id} style={{ backgroundColor: item.color }} />
    </label>)}</div>
  </fieldset>;
  return <>
    {inline && colors}
    <fieldset disabled={disabled} data-tint={tint.id}>
      <legend className={inline ? "sr-only" : undefined}>{t("造型")}</legend>
      <div>{shapes.map(item => <label key={item.id}>
        <input type="radio" name="shape" autoFocus={!inline && !initial && shape === item} aria-label={item.name}
          ref={(automatic ? item === shapes[0] : shape === item) ? initial : undefined}
          checked={!automatic && shape === item} onChange={() => onChange({ shape: item, tint })} />
        <Portrait appearance={{ shape: item, tint }} size={32} />
      </label>)}</div>
    </fieldset>
    {!inline && colors}
  </>;
}

export function AvatarEditor({ id, onClose }: { id: string; onClose: () => void }) {
  const [draft, setDraft] = useState(() => readAvatarDraft(id));
  const [error, setError] = useState("");
  const preview = resolveAppearance(draft);
  const { shape, tint } = preview;
  return <form className="avatar-editor" aria-label={t("更换头像")} onKeyDown={event => {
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
      setError(t("无法保存头像，请检查浏览器的本地存储权限。"));
    }
  }}>
    <div className="avatar-preview">
      <span role="img" data-tint={tint.id} aria-label={t("预览 {0}{1}", tint.name, shape.name)}><Portrait appearance={preview} size={64} /></span>
      <div aria-live="polite"><strong>{tint.name}{shape.name}</strong>
        <p>{shape.id === "pumpkin" ? t("固定橙色，头像仅存此浏览器") : t("头像仅存此浏览器")}</p>
      </div>
    </div>
    <AvatarOptions draft={draft} onChange={setDraft} />
    {error && <p role="alert">{error}</p>}
    <div className="button-row">
      <Button type="button" variant="ghost" onClick={() => setDraft(defaultAppearance(id))}>{t("恢复默认")}</Button>
      <Button type="button" variant="secondary" onClick={onClose}>{t("取消")}</Button>
      <Button type="submit" variant="primary">{t("保存头像")}</Button>
    </div>
  </form>;
}
