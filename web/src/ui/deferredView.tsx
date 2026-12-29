import { t } from "../i18n/ui";
import { useEffect, useLayoutEffect, useRef, useState, type ComponentType } from "react";
import { Button } from "./Button";
import "./deferred-view.css";

type View<Props> = { default: ComponentType<Props> };

export function deferredView<Props>(load: () => Promise<View<Props>>) {
  let loaded: View<Props> | undefined;
  let pending: Promise<View<Props>> | undefined;
  return function useView() {
    const [view, setView] = useState<View<Props> | undefined | null>(() => loaded);
    useEffect(() => {
      if (view !== undefined) return;
      let active = true;
      pending ??= load();
      pending.then(result => {
        loaded = result;
        if (active) setView(result);
      }, () => {
        pending = undefined;
        if (active) setView(null);
      });
      return () => { active = false; };
    }, [view]);
    return { view, retry: () => setView(undefined) };
  };
}

export function deferredDialog<Props extends { onClose: () => void }>(
  title: string | (() => string),
  load: () => Promise<View<Props>>,
  options?: { showPending?: boolean },
) {
  const useDialog = deferredView(load);
  return function DeferredDialog(props: Props) {
    const { view, retry } = useDialog();
    const trigger = useRef<HTMLElement | null>(null);
    const failure = useRef<HTMLSpanElement>(null);
    useLayoutEffect(() => {
      if (document.activeElement instanceof HTMLElement) trigger.current = document.activeElement;
    }, []);
    useLayoutEffect(() => {
      const origin = trigger.current;
      if (!origin || origin === document.body || view) return;
      function cancel(event: KeyboardEvent) {
        if (event.key !== "Escape" || event.isComposing || event.keyCode === 229 || event.defaultPrevented) return;
        event.preventDefault();
        event.stopPropagation();
        props.onClose();
      }
      origin.addEventListener("keydown", cancel);
      return () => origin.removeEventListener("keydown", cancel);
    }, [view, props.onClose]);
    useLayoutEffect(() => {
      if (view === null && document.activeElement === trigger.current) failure.current?.focus();
    }, [view]);
    if (view) {
      const Dialog = view.default;
      return <Dialog {...props} />;
    }
    if (view === undefined && options?.showPending === false) return null;
    function finish(action: () => void) {
      trigger.current?.focus({ preventScroll: true });
      action();
    }
    const name = typeof title === "string" ? title : title();
    return <span className="deferred-dialog" role={view === null ? "alert" : "status"}
      tabIndex={-1} ref={failure} onKeyDown={event => {
        if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        event.stopPropagation();
        event.preventDefault();
        finish(props.onClose);
      }}>
      {view === null ? <>
        <span>{t("{0}载入失败。", name)}</span>
        <Button type="button" variant="link" onClick={() => finish(retry)}>{t("重新载入")}</Button>
      </> : <span>{t("正在打开{0}…", name)}</span>}
      <Button type="button" variant="link" onClick={() => finish(props.onClose)}>{t("取消")}</Button>
    </span>;
  };
}
