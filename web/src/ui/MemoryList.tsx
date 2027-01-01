import { t } from "../i18n/ui";
import { useLayoutEffect, useRef, useState, type ReactNode, type Ref } from "react";
import { Pencil, Search, Trash } from "kubai-icons-react/line";
import { Badge } from "./Badge";
import { Button } from "./Button";
import { Input } from "./Input";
import { Switch } from "./Switch";
import { Textarea } from "./Textarea";
import { useReduce } from "./useReduce";
import "./memory-list.css";

export type MemoryListItem = {
  id: string;
  text: string;
  label?: string;
  group?: string;
  context?: ReactNode;
  source?: ReactNode;
  badge?: string;
  actions?: ReactNode;
};

export type MemoryListProps = {
  title: string;
  count?: string;
  actions?: ReactNode;
  items: readonly MemoryListItem[];
  search: { value: string; onChange: (value: string) => void; label?: string };
  pause?: { checked: boolean; onChange: (value: boolean) => void; message: string; label?: string };
  edit?: { onSave: (id: string, text: string) => void; cancelLabel?: string; saveLabel?: string };
  onRemove?: (id: string) => void;
  undo?: { message: ReactNode; onClick: () => void; label?: string };
  pagination?: ReactNode;
  first?: Ref<HTMLElement>;
};

export function MemoryList({ title, count, actions, items, search, pause, edit, onRemove, undo, pagination, first }: MemoryListProps) {
  const reduce = useReduce();
  const [draft, setDraft] = useState<{ id: string; text: string }>();
  const input = useRef<HTMLInputElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const active = draft && edit && items.some(item => item.id === draft.id);

  useLayoutEffect(() => {
    if (active) {
      const field = editor.current;
      field?.focus();
      field?.setSelectionRange(field.value.length, field.value.length);
    } else if (trigger.current) {
      (trigger.current.isConnected ? trigger.current : input.current)?.focus();
      trigger.current = null;
      setDraft(undefined);
    }
  }, [active]);

  return <section className="ui-kit ui-memory-list" aria-label={title}
    data-reduce={reduce || undefined} data-paused={pause?.checked || undefined}>
    {(count || pause) && <header>
      <div><h3>{title}</h3><span>{count}</span></div>
      {pause && <Switch label={pause.label ?? t("暂停记忆")} side="left" checked={pause.checked} onCheckedChange={pause.onChange} />}
    </header>}
    {pause && <div className="ui-memory-list-notice" aria-hidden={!pause.checked}>
      <div><p role="status">{pause.message}</p></div>
    </div>}
    <div className="flex flex-wrap items-center gap-2">
      <Input className="ui-memory-list-search flex-[1_1_12rem]" role="searchbox" ref={input} variant="filled" clearable
        autoComplete="off" spellCheck={false} aria-label={search.label ?? t("搜索记忆")} placeholder={search.label ?? t("搜索记忆")}
        leadingIcon={<Search size={16} strokeWidth={1.5} trigger="none" />} value={search.value} onValueChange={search.onChange}
        disabled={active} onKeyDown={event => {
          if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || !search.value) return;
          event.preventDefault();
          event.stopPropagation();
          search.onChange("");
        }} />
      {actions}
    </div>
    {pagination}
    <div className="ui-memory-list-items">
      {!items.length && <p role="status">{search.value ? t("未找到匹配的记忆") : t("暂无记忆")}</p>}
      {items.map((item, index) => {
        const editing = draft?.id === item.id && edit;
        return <div key={item.id}>
          {item.group && item.group !== items[index - 1]?.group && <h4>{item.group}</h4>}
          <article aria-label={item.label ?? t("记忆 {0}", index + 1)} ref={index === 0 ? first : undefined}
            data-new={!!item.badge || undefined}>
            {item.context}
            {editing ? <div className="ui-memory-list-editor" onKeyDown={event => {
              if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
              event.preventDefault();
              event.stopPropagation();
              setDraft(undefined);
            }}>
              <Textarea ref={editor} aria-label={t("记忆内容")} variant="filled" minRows={2}
                value={draft.text} onValueChange={text => setDraft({ id: item.id, text })} spellCheck={false} autoComplete="off" />
              <Button variant="secondary" size="sm" onClick={() => setDraft(undefined)}>{editing.cancelLabel ?? t("取消")}</Button>
              <Button size="sm" disabled={!draft.text.trim()} onClick={() => {
                editing.onSave(item.id, draft.text);
                setDraft(undefined);
              }}>{editing.saveLabel ?? t("保存")}</Button>
            </div> : <p className="ui-memory-list-text">{item.text}</p>}
            <div className="ui-memory-list-source">
              {item.source}
              {item.badge && <Badge>{item.badge}</Badge>}
              {(edit || onRemove) && <div className="ui-memory-list-tools" hidden={!!editing}>
                {edit && <Button variant="icon" aria-label={t("编辑记忆")} disabled={active} onClick={event => {
                  trigger.current = event.currentTarget;
                  setDraft({ id: item.id, text: item.text });
                }}><Pencil size={15} strokeWidth={1.5} trigger="none" /></Button>}
                {onRemove && <Button variant="icon" aria-label={t("删除记忆")} disabled={active} onClick={() => {
                  input.current?.focus();
                  onRemove(item.id);
                }}><Trash size={15} strokeWidth={1.5} trigger="none" /></Button>}
              </div>}
            </div>
            {item.actions}
          </article>
        </div>;
      })}
    </div>
    {undo && <div className="ui-memory-list-undo">
      <Trash size={16} trigger="none" aria-hidden /><p role="status">{undo.message}</p>
      <Button variant="secondary" size="sm" disabled={active} onClick={() => {
        input.current?.focus();
        undo.onClick();
      }}>{undo.label ?? t("撤销")}</Button>
    </div>}
  </section>;
}
