import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { PaneDivider } from "./PaneDivider";

function pointerEvent(type: string, init: { button?: number; clientX?: number; pointerId?: number; isPrimary?: boolean } = {}) {
  const event = new MouseEvent(type, { bubbles: true, cancelable: true, button: init.button ?? 0, clientX: init.clientX ?? 0 });
  Object.defineProperty(event, "pointerId", { value: init.pointerId ?? 1 });
  Object.defineProperty(event, "isPrimary", { value: init.isPrimary ?? true });
  return event;
}

function mountShell(options: { containerWidth?: number; subareaWidth?: number; contextWidth?: number } = {}) {
  let containerWidth = options.containerWidth ?? 1000;
  let subareaFallback = options.subareaWidth ?? 400;
  let contextFallback = options.contextWidth ?? 360;

  const view = render(
    <main className="ws-main">
      <section id="channel-chat" />
      <PaneDivider pane="subarea" />
      <section id="subarea-split" />
      <PaneDivider pane="context" />
      <aside id="channel-context" />
    </main>,
  );

  const main = view.container.querySelector("main")!;
  const subarea = document.getElementById("subarea-split")!;
  const context = document.getElementById("channel-context")!;

  const parsedWidth = (property: string, fallback: number) => {
    const raw = main.style.getPropertyValue(property);
    const value = Number.parseFloat(raw);
    return Number.isFinite(value) ? value : fallback;
  };

  Object.defineProperty(main, "clientWidth", { configurable: true, get: () => containerWidth });
  Object.defineProperty(subarea, "offsetWidth", { configurable: true, get: () => parsedWidth("--preferred-subarea", subareaFallback) });
  Object.defineProperty(context, "offsetWidth", { configurable: true, get: () => parsedWidth("--preferred-context", contextFallback) });

  const subareaDivider = screen.getByRole("separator", { name: "调整子区宽度" });
  const contextDivider = screen.getByRole("separator", { name: "调整右栏宽度" });
  const subareaCapture = vi.fn();
  const contextCapture = vi.fn();
  subareaDivider.setPointerCapture = subareaCapture;
  contextDivider.setPointerCapture = contextCapture;

  return {
    ...view,
    main,
    subarea,
    context,
    subareaDivider,
    contextDivider,
    subareaCapture,
    contextCapture,
    setContainerWidth(value: number) { containerWidth = value; },
    setSubareaFallback(value: number) { subareaFallback = value; },
    setContextFallback(value: number) { contextFallback = value; },
  };
}

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("指针拖拽仅响应主按钮与主指针，实时约束范围并在释放捕获时持久化宽度", () => {
  const { main, contextDivider, contextCapture } = mountShell({ containerWidth: 900, contextWidth: 360 });

  fireEvent(contextDivider, pointerEvent("pointerdown", { button: 2, isPrimary: true, pointerId: 1, clientX: 500 }));
  fireEvent(contextDivider, pointerEvent("pointermove", { pointerId: 1, clientX: 420 }));
  expect(contextCapture).not.toHaveBeenCalled();
  expect(main.style.getPropertyValue("--preferred-context")).toBe("");

  fireEvent(contextDivider, pointerEvent("pointerdown", { button: 0, isPrimary: false, pointerId: 2, clientX: 500 }));
  fireEvent(contextDivider, pointerEvent("pointermove", { pointerId: 2, clientX: 420 }));
  expect(contextCapture).not.toHaveBeenCalled();
  expect(main.style.getPropertyValue("--preferred-context")).toBe("");

  const down = pointerEvent("pointerdown", { button: 0, isPrimary: true, pointerId: 7, clientX: 500 });
  fireEvent(contextDivider, down);
  expect(down.defaultPrevented).toBe(true);
  expect(contextCapture).toHaveBeenCalledExactlyOnceWith(7);

  fireEvent(contextDivider, pointerEvent("pointermove", { pointerId: 99, clientX: 300 }));
  expect(main.style.getPropertyValue("--preferred-context")).toBe("");

  fireEvent(contextDivider, pointerEvent("pointermove", { pointerId: 7, clientX: 440 }));
  expect(main.style.getPropertyValue("--preferred-context")).toBe("420px");
  expect(localStorage.getItem("aw:v1:pane-width:context")).toBeNull();

  fireEvent(contextDivider, pointerEvent("pointermove", { pointerId: 7, clientX: 900 }));
  expect(main.style.getPropertyValue("--preferred-context")).toBe("288px");

  fireEvent(contextDivider, pointerEvent("pointermove", { pointerId: 7, clientX: -300 }));
  expect(main.style.getPropertyValue("--preferred-context")).toBe("900px");

  fireEvent(contextDivider, pointerEvent("pointermove", { pointerId: 7, clientX: 380 }));
  expect(main.style.getPropertyValue("--preferred-context")).toBe("480px");

  fireEvent(contextDivider, pointerEvent("lostpointercapture", { pointerId: 99 }));
  expect(localStorage.getItem("aw:v1:pane-width:context")).toBeNull();

  fireEvent(contextDivider, pointerEvent("lostpointercapture", { pointerId: 7 }));
  expect(localStorage.getItem("aw:v1:pane-width:context")).toBe("480");

  fireEvent(contextDivider, pointerEvent("pointermove", { pointerId: 7, clientX: 200 }));
  expect(main.style.getPropertyValue("--preferred-context")).toBe("480px");
});

it("左右方向键每次调整 16 像素并约束上下限，按 Enter 与双击均可复位并清除持久化", () => {
  const { main, subareaDivider } = mountShell({ containerWidth: 500, subareaWidth: 488 });

  expect(subareaDivider).toHaveAttribute("aria-orientation", "vertical");
  expect(subareaDivider).toHaveAttribute("aria-valuemin", "320");
  expect(subareaDivider).toHaveAttribute("aria-controls", "subarea-split");
  expect(subareaDivider).toHaveAttribute("tabindex", "0");

  fireEvent.keyDown(subareaDivider, { key: "ArrowLeft" });
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("500px");
  expect(localStorage.getItem("aw:v1:pane-width:subarea")).toBe("500");

  fireEvent.keyDown(subareaDivider, { key: "ArrowRight" });
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("484px");
  expect(localStorage.getItem("aw:v1:pane-width:subarea")).toBe("484");

  fireEvent.keyDown(subareaDivider, { key: "ArrowRight" });
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("468px");
  expect(localStorage.getItem("aw:v1:pane-width:subarea")).toBe("468");

  fireEvent.keyDown(subareaDivider, { key: "Enter" });
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("");
  expect(localStorage.getItem("aw:v1:pane-width:subarea")).toBeNull();

  main.style.setProperty("--preferred-subarea", "328px");
  fireEvent.keyDown(subareaDivider, { key: "ArrowRight" });
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("320px");
  expect(localStorage.getItem("aw:v1:pane-width:subarea")).toBe("320");

  fireEvent.doubleClick(subareaDivider);
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("");
  expect(localStorage.getItem("aw:v1:pane-width:subarea")).toBeNull();
});

it("子区与右栏使用独立的本地存储键，各自恢复、修改与复位互不干扰", () => {
  localStorage.setItem("aw:v1:pane-width:subarea", "432");
  localStorage.setItem("aw:v1:pane-width:context", "368");

  const { main, subareaDivider, contextDivider, unmount } = mountShell({ containerWidth: 1200 });
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("432px");
  expect(main.style.getPropertyValue("--preferred-context")).toBe("368px");

  fireEvent.keyDown(subareaDivider, { key: "ArrowLeft" });
  expect(localStorage.getItem("aw:v1:pane-width:subarea")).toBe("448");
  expect(localStorage.getItem("aw:v1:pane-width:context")).toBe("368");

  fireEvent.keyDown(contextDivider, { key: "Enter" });
  expect(main.style.getPropertyValue("--preferred-context")).toBe("");
  expect(localStorage.getItem("aw:v1:pane-width:context")).toBeNull();
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("448px");
  expect(localStorage.getItem("aw:v1:pane-width:subarea")).toBe("448");

  unmount();
  const remounted = mountShell({ containerWidth: 1200 });
  expect(remounted.main.style.getPropertyValue("--preferred-subarea")).toBe("448px");
  expect(remounted.main.style.getPropertyValue("--preferred-context")).toBe("");
});

it.each([
  "{broken",
  "\"420\"",
  "null",
  "true",
  "{}",
  "0",
  "-320",
  "319",
])("本地存储为损坏或无效值 %s 时静默回退默认宽度，边界值 320 与 288 分别正常恢复", invalidValue => {
  localStorage.setItem("aw:v1:pane-width:subarea", invalidValue);
  localStorage.setItem("aw:v1:pane-width:context", "288");

  const { main, unmount } = mountShell();
  expect(main.style.getPropertyValue("--preferred-subarea")).toBe("");
  expect(main.style.getPropertyValue("--preferred-context")).toBe("288px");
  unmount();

  localStorage.setItem("aw:v1:pane-width:subarea", "320");
  const valid = mountShell();
  expect(valid.main.style.getPropertyValue("--preferred-subarea")).toBe("320px");
});

it("通过 ResizeObserver 同步更新分隔条 ARIA 数值并在卸载时断开监听", () => {
  const instances: Array<{ callback: () => void; observed: Element[]; disconnected: boolean }> = [];
  vi.stubGlobal("ResizeObserver", class {
    readonly record: { callback: () => void; observed: Element[]; disconnected: boolean };
    constructor(callback: () => void) {
      this.record = { callback, observed: [], disconnected: false };
      instances.push(this.record);
    }
    observe(element: Element) {
      this.record.observed.push(element);
    }
    disconnect() {
      this.record.disconnected = true;
    }
  });

  const { main, subarea, context, subareaDivider, contextDivider, setContainerWidth, setSubareaFallback, unmount } = mountShell({
    containerWidth: 1000,
    subareaWidth: 420,
    contextWidth: 340,
  });

  expect(instances).toHaveLength(2);
  expect(instances[0].observed).toEqual([subarea, main]);
  expect(instances[1].observed).toEqual([context, main]);

  act(() => { instances.forEach(item => item.callback()); });
  expect(subareaDivider).toHaveAttribute("aria-valuenow", "420");
  expect(subareaDivider).toHaveAttribute("aria-valuetext", "420 像素");
  expect(subareaDivider).toHaveAttribute("aria-valuemax", "1000");
  expect(contextDivider).toHaveAttribute("aria-valuenow", "340");
  expect(contextDivider).toHaveAttribute("aria-valuetext", "340 像素");
  expect(contextDivider).toHaveAttribute("aria-valuemax", "1000");

  setSubareaFallback(512);
  setContainerWidth(1280);
  act(() => { instances[0].callback(); });
  expect(subareaDivider).toHaveAttribute("aria-valuenow", "512");
  expect(subareaDivider).toHaveAttribute("aria-valuetext", "512 像素");
  expect(subareaDivider).toHaveAttribute("aria-valuemax", "1280");

  unmount();
  expect(instances.every(item => item.disconnected)).toBe(true);
});
