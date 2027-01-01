import { useEffect } from "react";
import "./icon-tips.css";

const selector = "[data-tip], [data-avatar-name]";
const groupSelector = '[data-tip-group], [role="toolbar"], .message-actions, .composer-toolbar, .channel-tabs';

export function useIconTips() {
  useEffect(() => {
    const tip = document.createElement("div");
    tip.className = "icon-tip";
    tip.setAttribute("role", "tooltip");
    if (typeof tip.showPopover === "function") tip.setAttribute("popover", "manual");
    let anchor: HTMLElement | null = null;
    let warmGroup: Element | null = null;
    let activatedAt: DOMRect | undefined;
    let timer: number | undefined;
    const updates = new MutationObserver(() => {
      if (anchor?.dataset.tip) tip.textContent = anchor.dataset.tip;
      else hide();
    });
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(() => {
      if (anchor && !anchor.getClientRects().length) hide();
    });

    function hide() {
      warmGroup = null;
      clearTip();
    }

    function clearTip() {
      window.clearTimeout(timer);
      observer?.disconnect();
      updates.disconnect();
      tip.remove();
      anchor = null;
      activatedAt = undefined;
    }

    function show(button: HTMLElement, keyboard = false) {
      if (!button.isConnected || button.closest("dialog:not([open])")) return;
      if (!button.hasAttribute("data-tip-on-click") && button.getAttribute("aria-expanded") === "true") return;
      const text = button.dataset.tip ?? button.dataset.avatarName;
      if (!text) return;
      if (button.innerText?.trim() === text && button.scrollWidth <= button.clientWidth &&
          !Array.from(button.querySelectorAll("span")).some(label => label.scrollWidth > label.clientWidth)) return;
      observer?.observe(button);
      if (button.dataset.tipOnClick === "also") updates.observe(button, { attributeFilter: ["data-tip"] });
      tip.toggleAttribute("data-instant", !!warmGroup?.contains(button));
      tip.textContent = text;
      (button.closest("dialog") ?? document.body).append(tip);
      tip.showPopover?.();
      const box = button.getBoundingClientRect();
      activatedAt = keyboard ? box : undefined;
      const width = tip.offsetWidth;
      const height = tip.offsetHeight;
      const center = box.left + box.width / 2;
      const left = Math.max(6, Math.min(center - width / 2, window.innerWidth - width - 6));
      const preferAbove = button.hasAttribute("data-tip-on-click") || button.dataset.tipSide === "above";
      const above = (preferAbove || box.bottom + height + 18 > window.innerHeight) && box.top > height + 12;
      tip.dataset.side = above ? "above" : "below";
      tip.style.left = Math.round(left) + "px";
      tip.style.top = Math.round(above ? box.top - height - 12 : box.bottom + 12) + "px";
      tip.style.setProperty("--tip-point", Math.max(12, Math.min(center - Math.round(left) - 1, width - 12)) + "px");
    }

    function enter(event: PointerEvent | FocusEvent) {
      if (activatedAt && event.type === "pointerover") return;
      if (!(event.target instanceof Element)) return;
      if ("pointerType" in event && (event.pointerType === "touch" || event.buttons)) return;
      const button = event.target.closest<HTMLElement>(selector);
      if (!button || button === anchor || button.getAttribute("aria-expanded") === "true") return;
      if (button.dataset.tipOnClick !== "also" &&
          (button.hasAttribute("data-tip-on-click") || event.type === "focusin" && !event.target.matches(":focus-visible"))) return;
      const group = event.type === "pointerover" ? button.closest(groupSelector) : null;
      clearTip();
      anchor = button;
      if (group && group === warmGroup) {
        show(button);
        return;
      }
      warmGroup = null;
      timer = window.setTimeout(() => {
        show(button);
        if (tip.isConnected) warmGroup = group;
      }, 300);
    }

    function leave(event: PointerEvent | FocusEvent) {
      if (activatedAt && event.type === "pointerout") return;
      if (warmGroup && !(event.relatedTarget instanceof Node && warmGroup.contains(event.relatedTarget))) warmGroup = null;
      if (!anchor || !(event.target instanceof Node) || !anchor.contains(event.target)) return;
      if (event.relatedTarget instanceof Node && anchor.contains(event.relatedTarget)) return;
      clearTip();
    }

    const controller = new AbortController();
    const options = { capture: true, signal: controller.signal };
    document.addEventListener("click", event => {
      const button = event.target instanceof Element && event.target.closest<HTMLElement>("[data-tip-on-click]");
      if (!button) return;
      hide();
      anchor = button;
      show(button, event.detail === 0 && document.activeElement === button);
    }, options);
    document.addEventListener("pointerover", enter, options);
    document.addEventListener("pointerout", leave, options);
    document.addEventListener("focusin", enter, options);
    document.addEventListener("focusout", leave, options);
    document.addEventListener("keydown", event => {
      if (event.key === "Escape" && !event.isComposing && event.keyCode !== 229 && tip.isConnected &&
          anchor?.hasAttribute("data-tip-on-click") &&
          (anchor.dataset.tipOnClick === "also" || event.target instanceof Node && anchor.contains(event.target))) {
        event.preventDefault();
      }
      hide();
    }, options);
    document.addEventListener("scroll", event => {
      if (activatedAt && anchor && document.activeElement === anchor &&
        event.target instanceof Element && event.target.contains(anchor)) {
        const current = anchor.getBoundingClientRect();
        if (current.left === activatedAt.left && current.top === activatedAt.top &&
          current.width === activatedAt.width && current.height === activatedAt.height) return;
      }
      hide();
    }, options);
    for (const event of ["pointerdown", "close"]) document.addEventListener(event, hide, options);
    window.addEventListener("resize", hide, options);
    window.addEventListener("blur", hide, { signal: controller.signal });
    return () => {
      controller.abort();
      hide();
    };
  }, []);
}
