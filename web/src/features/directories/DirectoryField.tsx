import { t } from "../../i18n/remote";
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Breadcrumbs } from "../../ui/Breadcrumb";
import { Button } from "../../ui/Button";
import { Dialog, useDialogEntry, useDialogExit } from "../../ui/Dialog";
import { Input } from "../../ui/Input";
import { Textarea } from "../../ui/Textarea";
import { Icon } from "../../Icon";
import { ApiError, errorText, request } from "../../api/client";
import type { ApiRequest } from "../../api/client";
import { directoriesPath } from "../../api/directories";
import type { DirectoryPage } from "../../api/directories";
import "./directories.css";

type FieldProps = {
  label: string;
  path: string;
  onSelect: (path: string) => void;
  disabled?: boolean;
  read?: ApiRequest;
  hintText?: string;
};

export function DirectoryField({ label, path, onSelect, disabled, hintText, read = request }: FieldProps) {
  const [trigger, setTrigger, key] = useDialogEntry<HTMLElement>();
  const hint = useId();
  return <div className="directory-field" data-selected-path={!!path || undefined}>
    <Textarea label={t("{0}（必选）", label)} rows={1} autoGrow={false} readOnly aria-required="true"
      disabled={disabled} value={path} placeholder={t("尚未选择")}
      aria-haspopup="dialog" aria-describedby={hint} onClick={event => setTrigger(event.currentTarget)}
      onKeyDown={event => {
        if (event.nativeEvent.isComposing || event.key !== "Enter" && event.key !== " ") return;
        event.preventDefault();
        setTrigger(event.currentTarget);
      }} />
    <Button type="button" variant="secondary" disabled={disabled} aria-haspopup="dialog" onClick={event => setTrigger(event.currentTarget)}>
      <Icon name="folder" size={16} /> {t("浏览本机目录")}
    </Button>
    <p id={hint} className="directory-hint">
      {hintText ?? <>{!path && t("请选择本机目录。")}{t("主频道的小改动会直接写入此文件夹。文件和命令权限由所选 CLI 管理。")}</>}
    </p>
    <span aria-live="polite" className="sr-only">{path && t("已选择目录 {0}", path)}</span>
    {trigger && createPortal(<DirectoryPicker key={key} trigger={trigger} initialPath={path || undefined} onSelect={onSelect} read={read}
      onClose={() => setTrigger(undefined)} />, document.body)}
  </div>;
}

type PickerProps = {
  trigger?: HTMLElement;
  initialPath?: string;
  onSelect: (path: string) => void;
  onClose: () => void;
  read: ApiRequest;
};

type DirectoryView = { state: "loading" } | { state: "error"; message: string } | { state: "ready"; page: DirectoryPage };

function browseError(error: unknown) {
  if (error instanceof ApiError) {
    if (error.status === 400) return t("请输入完整且准确的本机目录路径。");
    if (error.status === 403) return t("此目录不可浏览。");
    if (error.status === 404) return t("目录不存在或无法按此路径打开。");
  }
  return errorText(error);
}

function directoryTrail(page: DirectoryPage, previous: string[]) {
  if (!page.parent_path || page.parent_path === page.path) return [page.path];
  const parent = previous.indexOf(page.parent_path);
  const ancestors = parent < 0 ? [page.parent_path] : previous.slice(0, parent + 1);
  return [...ancestors, page.path];
}

export function DirectoryPicker({ trigger, initialPath, onSelect, onClose, read }: PickerProps) {
  const dialog = useDialogExit(onClose);
  const addressInput = useRef<HTMLInputElement>(null);
  const locationId = useId();
  const reasonId = useId();
  const opening = useRef(true);
  const [target, setTarget] = useState<{ path?: string; previous: string[] }>({ path: initialPath, previous: [] });
  const [addressDraft, setAddressDraft] = useState<string>();
  const [view, setView] = useState<DirectoryView>({ state: "loading" });

  useLayoutEffect(() => {
    if (!trigger) addressInput.current?.focus();
  }, [trigger]);

  useEffect(() => {
    opening.current = false;
    return () => { opening.current = true; };
  }, []);

  useEffect(() => {
    if (!dialog.open) return;
    const controller = new AbortController();
    read<DirectoryPage>(directoriesPath(target.path), { signal: controller.signal }).then(
      page => {
        if (controller.signal.aborted) return;
        setView({ state: "ready", page });
      },
      error => {
        if (!controller.signal.aborted) setView({ state: "error", message: browseError(error) });
      },
    );
    return () => controller.abort();
  }, [target, read, dialog.open]);

  function visit(path?: string) {
    setAddressDraft(undefined);
    setTarget({ path, previous: trail });
    setView({ state: "loading" });
  }

  const page = view.state === "ready" ? view.page : undefined;
  const trail = page ? directoryTrail(page, target.previous) : [];
  const address = addressDraft ?? page?.path ?? target.path ?? "";
  const canSelect = page?.selectable && address === page.path;
  const edited = page && address !== page.path;
  const reason = view.state === "loading" ? t("正在读取目录…") : view.state === "error" ? view.message :
    !view.page.selectable ? t("当前目录仅供浏览，不能选择。") : undefined;

  const footer = <>
    {page && reason && <span className="directory-reason" id={reasonId}>{reason}</span>}
    <Button variant="secondary" onClick={trigger ? dialog.onDismiss : onClose}>{t("取消")}</Button>
    <Button disabled={!canSelect} aria-describedby={reason ? reasonId : edited ? locationId : undefined} onClick={() => {
      if (!canSelect) return;
      onSelect(page.path);
      if (trigger) dialog.onDismiss();
    }}>{t("选择当前目录")}</Button>
  </>;
  const content = <>
    <div className="directory-picker-location">
      <Input label={t("绝对路径")} ref={addressInput} value={address} maxLength={2048} autoComplete="off" spellCheck={false}
        aria-describedby={edited ? locationId : undefined}
        onFocus={event => { if (!opening.current) setAddressDraft(event.currentTarget.value); }}
        onPointerDown={event => { if (view.state === "loading") setAddressDraft(event.currentTarget.value); }}
        onValueChange={setAddressDraft} onKeyDown={event => {
          if (view.state === "loading" && !["Meta", "Control", "Alt", "Shift", "Tab", "Escape"].includes(event.key)) {
            setAddressDraft(event.currentTarget.value);
          }
          if (event.key === "Enter" && !event.nativeEvent.isComposing && event.nativeEvent.keyCode !== 229) {
            event.preventDefault();
            if (address) visit(address);
          }
        }} />
      <Button type="button" variant="secondary" disabled={!address} onClick={() => visit(address)}>{t("前往")}</Button>
    </div>
    <div className="directory-picker-nav">
      <Button type="button" variant="ghost" size="sm" disabled={!page?.parent_path} onClick={() => visit(page?.parent_path)}>
        <Icon name="up" size={15} /> {t("上一级")}
      </Button>
      <Button type="button" variant="ghost" size="sm" onClick={() => visit()}>{t("个人目录")}</Button>
    </div>
    {page && <Breadcrumbs aria-label={t("目录层级")} items={trail.map(path => ({
      id: path, label: path.slice(path.lastIndexOf("/") + 1) || "/",
    }))} onNavigate={(_, index) => visit(trail[index])} />}
    {view.state === "loading" && <p id={reasonId} role="status">{reason}</p>}
    {view.state === "error" && <AlertBanner id={reasonId} variant="danger" size="sm" title={reason} />}
    {page && <>
      <span id={locationId} className={edited ? "directory-picker-path" : "sr-only"}>
        {edited && t("当前显示 ")}<bdi>{page.path}</bdi>{edited && t("，点「前往」读取新路径。")}
      </span>
      {page.items.length ? <ul aria-label={t("子目录")} className="directory-picker-list">
        {page.items.map(item => <li key={item.path}>
          <button type="button" onClick={() => visit(item.path)}><Icon name="folder" size={18} />{item.name}</button>
        </li>)}
      </ul> : !page.truncated && <EmptyState compact announce={false} variant="no-results" title={t("没有可浏览的子目录。")} />}
      {page.truncated && <small>{t("只显示部分目录。可输入完整路径直接前往。")}</small>}
    </>}
  </>;

  return trigger ? <Dialog {...dialog} trigger={trigger} initialFocus={addressInput} title={t("选择本机目录")} closeLabel={false}
    className="directory-picker" bodyClassName="directory-picker-body" footer={footer}>{content}</Dialog> :
    <section className="directory-picker-body" aria-label={t("选择本机目录")}>
      <h3>{t("选择本机目录")}</h3>
      {content}
      <div className="button-row">{footer}</div>
    </section>;
}
