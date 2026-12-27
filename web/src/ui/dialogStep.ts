export function openDialogStep(dialog: HTMLDialogElement, trigger?: HTMLElement | null) {
  const parent = trigger?.closest<HTMLDialogElement>("dialog[open]");
  if (parent) {
    parent.dataset.suspended = "true";
    parent.close();
  }
  if (!dialog.open) dialog.showModal();
  return () => {
    delete dialog.dataset.suspended;
    if (dialog.open && dialog.isConnected) dialog.close();
    if (parent) {
      if (!parent.isConnected || !parent.dataset.suspended) return;
      if (!parent.open) parent.showModal();
      delete parent.dataset.suspended;
    }
    trigger?.focus({ preventScroll: true });
  };
}
