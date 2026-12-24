export function openDialogStep(dialog: HTMLDialogElement, trigger?: HTMLElement | null) {
  const parent = trigger?.closest<HTMLDialogElement>("dialog[open]");
  if (parent) {
    parent.dataset.suspended = "true";
    parent.close();
  }
  if (!dialog.open) dialog.showModal();
  return () => {
    if (dialog.open && dialog.isConnected) dialog.close();
    if (parent?.isConnected) {
      delete parent.dataset.suspended;
      if (!parent.open) parent.showModal();
    }
    trigger?.focus({ preventScroll: true });
  };
}
