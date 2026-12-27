import { Dialog, type DialogProps } from "./Dialog";

export type { DialogProps as DrawerProps };

export function Drawer({ className = "", icon = false, ...props }: DialogProps) {
  return <Dialog {...props} className={`ui-drawer ${className}`} icon={icon} />;
}
