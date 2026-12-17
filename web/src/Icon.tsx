import {
  Activity,
  Archive,
  ArrowLeftRight,
  ArrowUp,
  AtSign,
  BarChart3,
  BookOpen,
  Check,
  ChevronDown,
  ChevronLeft,
  CircleHelp,
  Clock,
  Contact,
  Copy,
  Ellipsis,
  FileDiff,
  FilePenLine,
  FileText,
  Folder,
  Hash,
  Inbox,
  Keyboard,
  Library,
  ListChecks,
  Maximize2,
  Menu,
  MessageSquareText,
  MessagesSquare,
  Pencil,
  Plus,
  Reply,
  Search,
  SendHorizontal,
  Server,
  Settings,
  Square,
  Terminal,
  Trash2,
  UserPlus,
  Users,
  X,
  type LucideIcon,
} from "lucide-react";

const icons = {
  tasks: ListChecks,
  decisions: CircleHelp,
  members: Users,
  invite: UserPlus,
  reply: Reply,
  send: SendHorizontal,
  stop: Square,
  inbox: Inbox,
  thread: MessageSquareText,
  hash: Hash,
  settings: Settings,
  down: ChevronDown,
  back: ChevronLeft,
  up: ArrowUp,
  more: Ellipsis,
  menu: Menu,
  check: Check,
  plus: Plus,
  close: X,
  folder: Folder,
  archive: Archive,
  search: Search,
  journal: Clock,
  skills: Library,
  write: FilePenLine,
  sessions: MessagesSquare,
  terminal: Terminal,
  changes: FileDiff,
  experiences: BookOpen,
  usage: BarChart3,
  runs: Activity,
  reconcile: ArrowLeftRight,
  providers: Server,
  profiles: Contact,
  copy: Copy,
  at: AtSign,
  edit: Pencil,
  trash: Trash2,
  expand: Maximize2,
  file: FileText,
  keyboard: Keyboard,
} satisfies Record<string, LucideIcon>;

export type IconName = keyof typeof icons;
export const iconNames = Object.keys(icons) as IconName[];

export function Icon({ name, size = 20, className }: { name: IconName; size?: number; className?: string }) {
  const Glyph = icons[name];
  return (
    <Glyph
      size={size}
      strokeWidth={name === "hash" ? 2 : 1.75}
      fill={name === "stop" ? "currentColor" : "none"}
      aria-hidden="true"
      className={className}
    />
  );
}
