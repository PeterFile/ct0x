import { useEffect, useId, useRef, useState } from "react";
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
  read?: ApiRequest;
};

export function DirectoryField({ label, path, onSelect, read = request }: FieldProps) {
  const [open, setOpen] = useState(false);
  return <div className="directory-field">
    <label>{label}<input value={path} placeholder="尚未选择" readOnly onClick={() => setOpen(true)} /></label>
    <button type="button" onClick={() => setOpen(true)}><Icon name="folder" size={16} /> 浏览本机目录</button>
    {open && <DirectoryPicker initialPath={path || undefined} onSelect={onSelect} read={read}
      onClose={() => setOpen(false)} />}
  </div>;
}

type PickerProps = {
  initialPath?: string;
  onSelect: (path: string) => void;
  onClose: () => void;
  read: ApiRequest;
};

type DirectoryView = { state: "loading" } | { state: "error"; message: string } | { state: "ready"; page: DirectoryPage };

function browseError(error: unknown) {
  if (error instanceof ApiError) {
    if (error.status === 400) return "请输入完整且准确的本机目录路径。";
    if (error.status === 403) return "此目录不可浏览。";
    if (error.status === 404) return "目录不存在或无法按此路径打开。";
  }
  return errorText(error);
}

function DirectoryPicker({ initialPath, onSelect, onClose, read }: PickerProps) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const [target, setTarget] = useState({ path: initialPath });
  const [addressDraft, setAddressDraft] = useState<string>();
  const [view, setView] = useState<DirectoryView>({ state: "loading" });

  useEffect(() => {
    if (dialog.current && !dialog.current.open) dialog.current.showModal();
  }, []);

  useEffect(() => {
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
  }, [target, read]);

  function visit(path?: string) {
    setAddressDraft(undefined);
    setTarget({ path });
    setView({ state: "loading" });
  }

  const page = view.state === "ready" ? view.page : undefined;
  const address = addressDraft ?? page?.path ?? target.path ?? "";
  const canSelect = page?.selectable && address === page.path;

  return <dialog className="ui-dialog directory-picker" ref={dialog} aria-labelledby={titleId} onClose={onClose}
    onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}
    onKeyDown={event => { if (event.key === "Escape") event.stopPropagation(); }}>
    <header className="ui-dialog-header">
      <div className="directory-picker-heading">
        <h2 id={titleId}>选择本机目录</h2>
        <small className="ui-badge">本地节点</small>
      </div>
      <button type="button" className="icon-button" aria-label="关闭目录选择" onClick={() => dialog.current?.close()}>
        <Icon name="close" size={16} />
      </button>
    </header>
    <div className="ui-dialog-body directory-picker-body">
      <div className="directory-picker-location">
        <label>绝对路径<input value={address} maxLength={2048} autoComplete="off" spellCheck={false}
          onFocus={event => setAddressDraft(event.currentTarget.value)}
          onChange={event => setAddressDraft(event.target.value)} onKeyDown={event => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing) {
              event.preventDefault();
              if (address) visit(address);
            }
          }} /></label>
        <button type="button" disabled={!address} onClick={() => visit(address)}>前往</button>
      </div>
      <div className="directory-picker-nav">
        <button type="button" className="button-ghost directory-up" disabled={!page?.parent_path} onClick={() => visit(page?.parent_path)}>
          <Icon name="back" size={15} /> 上一级
        </button>
        <button type="button" className="button-ghost" onClick={() => visit()}>个人目录</button>
      </div>
      {view.state === "loading" && <p role="status">正在读取目录…</p>}
      {view.state === "error" && <p className="ui-callout" data-tone="danger" role="alert">{view.message}</p>}
      {page && <>
        <span className="sr-only">{page.path}</span>
        {page.items.length ? <ul aria-label="子目录" className="directory-picker-list">
          {page.items.map(item => <li key={item.path}>
            <button type="button" onClick={() => visit(item.path)}><Icon name="folder" size={18} />{item.name}</button>
          </li>)}
        </ul> : !page.truncated && <p className="muted directory-picker-empty">没有可浏览的子目录。</p>}
        {page.truncated && <small>只显示部分目录。可输入完整路径直接前往。</small>}
        {!page.selectable && <small>当前目录仅供浏览。</small>}
      </>}
    </div>
    <footer className="ui-dialog-footer">
      <button type="button" className="button-secondary" onClick={() => dialog.current?.close()}>取消</button>
      <button type="button" className="primary" disabled={!canSelect} onClick={() => {
        if (!canSelect) return;
        onSelect(page.path);
        dialog.current?.close();
      }}>选择当前目录</button>
    </footer>
  </dialog>;
}
