import { Toast } from "../../ui/Toast";

export function ComposerFailure({ message, onDismiss }: { message: string; onDismiss: () => void }) {
  return <Toast className="composer-failure" onDismiss={onDismiss}
    items={[{ id: "send", variant: "error", title: message, duration: 6000 }]} />;
}
