export function stubDialogMethods() {
  if (typeof HTMLDialogElement.prototype.showModal === "function") return;
  Object.defineProperties(HTMLDialogElement.prototype, {
    showModal: {
      configurable: true,
      value(this: HTMLDialogElement) { this.open = true; },
    },
    close: {
      configurable: true,
      value(this: HTMLDialogElement) {
        this.open = false;
        this.dispatchEvent(new Event("close"));
      },
    },
  });
}

export function holdDialogExit(dialog: HTMLElement) {
  let finish!: () => void;
  const finished = new Promise<void>(resolve => { finish = resolve; });
  Object.defineProperty(dialog, "getAnimations", { value: () => [{ finished }] });
  return finish;
}
