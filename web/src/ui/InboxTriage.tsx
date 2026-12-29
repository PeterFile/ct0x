import { useLocale } from "../i18n";
import { t } from "../i18n/ui";
import {
  useCallback,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown, Sparkles } from "lucide-react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { moveButtonFocus } from "./Tabs";
import { useOnePress } from "./useOnePress";
import { fastSpring, spring, useReduce } from "./useReduce";
import "./inbox-triage.css";

export type InboxTriageCategory = {
  id: string;
  label: string;
  icon?: ReactNode;
};

export type InboxTriageItem = {
  id: string;
  title: ReactNode;
  summary?: ReactNode;
  reason?: ReactNode;
  timestamp?: ReactNode;
  avatar?: ReactNode;
  categoryId: string;
  accepted?: boolean;
};

export type InboxTriageStatus = {
  label: ReactNode;
  tone?: "success" | "info" | "warning" | "neutral";
};

export type InboxTriageProps = {
  title: ReactNode;
  subtitle?: ReactNode;
  icon?: ReactNode;
  status?: InboxTriageStatus;
  categories: readonly InboxTriageCategory[];
  items: readonly InboxTriageItem[];
  activeCategory?: string;
  defaultCategory?: string;
  onCategoryChange?: (categoryId: string) => void;
  onMoveItem?: (itemId: string, categoryId: string) => void;
  onToggleAccept?: (itemId: string, accepted: boolean) => void;
  onAcceptRemaining?: (itemIds: readonly string[]) => void;
  allLabel?: string;
  moveMenuLabel?: string;
  emptyText?: ReactNode;
  formatProgress?: (classified: number, total: number) => ReactNode;
  formatAcceptAction?: (remaining: number) => ReactNode;
  acceptDoneLabel?: ReactNode;
  className?: string;
};

type InboxGroupsProps = Pick<InboxTriageProps, "title" | "className" | "allLabel"> & {
  groups: readonly (InboxTriageCategory & { count: number })[];
  activeCategory: string;
  onCategoryChange: (categoryId: string) => void;
  children: ReactNode;
};

const tabSpring = { type: "spring", stiffness: 480, damping: 38 } as const;
const heightSpring = { type: "spring", stiffness: 360, damping: 34 } as const;
const viewportMargin = 8;
const menuGap = 6;
const defaultFormatProgress = (classified: number, total: number) => `${classified} / ${total}`;
const defaultFormatAcceptAction = (remaining: number) => t("确认 {0} 项", remaining);

type MoveCategoryMenuProps = {
  id: string;
  anchor: HTMLButtonElement;
  heading: string;
  categories: readonly InboxTriageCategory[];
  currentCategoryId: string;
  onSelect: (categoryId: string) => void;
  onClose: (restoreFocus: boolean) => void;
};

function MoveCategoryMenu({
  id,
  anchor,
  heading,
  categories,
  currentCategoryId,
  onSelect,
  onClose,
}: MoveCategoryMenuProps) {
  const menuRef = useRef<HTMLDivElement>(null);
  const closeRef = useRef(onClose);
  const present = useIsPresent();
  const reduce = useReduce();
  const [placement, setPlacement] = useState<"bottom" | "top">("bottom");

  useLayoutEffect(() => {
    closeRef.current = onClose;
  });

  useLayoutEffect(() => {
    const menu = menuRef.current;
    if (!menu || !present) return;

    const position = () => {
      const rect = anchor.getBoundingClientRect();
      const box = menu.getBoundingClientRect();
      const width = box.width || menu.offsetWidth;
      const height = box.height || menu.offsetHeight;
      const rawLeft = rect.right - width;
      const maxLeft = Math.max(viewportMargin, window.innerWidth - width - viewportMargin);
      const left = Math.min(Math.max(viewportMargin, rawLeft), maxLeft);
      const below = rect.bottom + menuGap;
      const above = rect.top - height - menuGap;
      const openAbove = below + height + viewportMargin > window.innerHeight && above >= viewportMargin;
      const rawTop = openAbove ? above : below;
      const maxTop = Math.max(viewportMargin, window.innerHeight - height - viewportMargin);
      const top = Math.min(Math.max(viewportMargin, rawTop), maxTop);
      menu.style.left = `${left}px`;
      menu.style.top = `${top}px`;
      setPlacement(openAbove ? "top" : "bottom");
    };

    position();

    const initialTarget =
      menu.querySelector<HTMLButtonElement>('button[role="menuitem"][data-selected="true"]:enabled') ??
      menu.querySelector<HTMLButtonElement>('button[role="menuitem"]:enabled') ??
      menu;
    initialTarget.focus({ preventScroll: true });

    const onOutside = (event: Event) => {
      if (event.target instanceof Node && !menu.contains(event.target) && !anchor.contains(event.target)) {
        closeRef.current(false);
      }
    };

    const onScroll = (event: Event) => {
      if (event.target instanceof Node && menu.contains(event.target)) return;
      if (anchor.isConnected && event.target instanceof Element && !event.target.contains(anchor)) return;
      position();
    };

    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(position);
    observer?.observe(menu);
    observer?.observe(anchor);
    window.addEventListener("pointerdown", onOutside, true);
    window.addEventListener("mousedown", onOutside, true);
    window.addEventListener("click", onOutside, true);
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", position);

    return () => {
      observer?.disconnect();
      window.removeEventListener("pointerdown", onOutside, true);
      window.removeEventListener("mousedown", onOutside, true);
      window.removeEventListener("click", onOutside, true);
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", position);
    };
  }, [anchor, present]);

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    const { key } = event;
    if (key === "Escape" || key === "Tab") {
      if (key === "Escape") event.preventDefault();
      event.stopPropagation();
      onClose(key === "Escape");
      return;
    }

    const buttons = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]:enabled')];
    if (!buttons.length) return;

    if (key === "Enter" || key === " ") {
      const active = buttons.find(btn => btn === document.activeElement) ?? buttons.find(btn => btn === event.target);
      const categoryId = active?.dataset.categoryId;
      if (categoryId !== undefined) {
        event.preventDefault();
        event.stopPropagation();
        onSelect(categoryId);
        onClose(true);
      }
      return;
    }

    if (key !== "ArrowDown" && key !== "ArrowUp" && key !== "Home" && key !== "End") return;
    event.preventDefault();
    event.stopPropagation();
    const current = buttons.findIndex(btn => btn === document.activeElement);
    const next =
      key === "Home"
        ? 0
        : key === "End"
          ? buttons.length - 1
          : key === "ArrowDown"
            ? (current + 1) % buttons.length
            : current <= 0
              ? buttons.length - 1
              : current - 1;
    buttons[next].focus();
  };

  return createPortal(
    <div
      ref={menuRef}
      id={id}
      role="menu"
      aria-label={heading}
      aria-hidden={!present}
      inert={!present}
      tabIndex={-1}
      data-reduce={reduce ? "true" : undefined}
      className="ui-kit ui-inbox-triage-menu"
      onKeyDown={handleKeyDown}
    >
      <motion.div
        className="ui-inbox-triage-menu-sheet"
        style={{ transformOrigin: placement === "top" ? "bottom right" : "top right" }}
        initial={reduce ? false : { opacity: 0, scale: 0.96, y: placement === "top" ? 4 : -4 }}
        animate={{ opacity: 1, scale: 1, y: 0 }}
        exit={
          reduce
            ? { opacity: 0, transition: { duration: 0 } }
            : { opacity: 0, scale: 0.97, y: placement === "top" ? 3 : -3, transition: { duration: 0.12, ease: "easeOut" } }
        }
        transition={reduce ? { duration: 0 } : { ...fastSpring, opacity: { duration: 0.14 } }}
      >
        <div className="ui-inbox-triage-menu-heading" aria-hidden="true">
          {heading}
        </div>
        {categories.map(category => {
          const selected = category.id === currentCategoryId;
          return (
            <button
              key={category.id}
              type="button"
              role="menuitem"
              tabIndex={-1}
              data-category-id={category.id}
              data-selected={selected ? "true" : "false"}
              aria-current={selected ? "true" : undefined}
              className="ui-inbox-triage-menu-item outline-none"
              onClick={() => {
                onSelect(category.id);
                onClose(true);
              }}
            >
              {category.icon && (
                <span className="ui-inbox-triage-menu-item-icon" aria-hidden="true">
                  {category.icon}
                </span>
              )}
              <span className="ui-inbox-triage-menu-item-label">{category.label}</span>
              {selected && <Check size={15} strokeWidth={2.2} className="ui-inbox-triage-menu-check" aria-hidden="true" />}
            </button>
          );
        })}
      </motion.div>
    </div>,
    anchor.closest("dialog[open]") ?? document.body,
  );
}

type TriageRowProps = {
  item: InboxTriageItem;
  category?: InboxTriageCategory;
  menuId: string;
  isMenuOpen: boolean;
  reduce: boolean;
  onToggleMenu: (itemId: string, anchor: HTMLButtonElement) => void;
  onOpenMenu: (itemId: string, anchor: HTMLButtonElement) => void;
  onToggleAccept?: (itemId: string, accepted: boolean) => void;
};

function TriageRow({
  item,
  category,
  menuId,
  isMenuOpen,
  reduce,
  onToggleMenu,
  onOpenMenu,
  onToggleAccept,
}: TriageRowProps) {
  const accepted = Boolean(item.accepted);

  return (
    <motion.li
      className="ui-inbox-triage-row"
      layout={reduce ? false : "position"}
      transition={reduce ? { duration: 0 } : spring}
    >
      {item.avatar != null && (
        <div className="ui-inbox-triage-avatar" aria-hidden="true">
          {item.avatar}
        </div>
      )}
      <div className="ui-inbox-triage-body">
        <div className="ui-inbox-triage-row-title">{item.title}</div>
        {item.summary != null && <div className="ui-inbox-triage-row-summary">{item.summary}</div>}
        {item.reason != null && (
          <div className="ui-inbox-triage-row-reason">
            <Sparkles size={13} strokeWidth={1.9} className="ui-inbox-triage-reason-icon" aria-hidden="true" />
            <span className="ui-inbox-triage-reason-text">{item.reason}</span>
          </div>
        )}
      </div>
      <div className="ui-inbox-triage-controls">
        {item.timestamp != null && <time className="ui-inbox-triage-time">{item.timestamp}</time>}
        <button
          type="button"
          className="ui-inbox-triage-picker outline-none"
          aria-haspopup="menu"
          aria-expanded={isMenuOpen}
          aria-controls={isMenuOpen ? menuId : undefined}
          onClick={event => onToggleMenu(item.id, event.currentTarget)}
          onKeyDown={event => {
            if (event.key === "ArrowDown" || event.key === "ArrowUp") {
              event.preventDefault();
              onOpenMenu(item.id, event.currentTarget);
            }
          }}
        >
          {category?.icon && (
            <span className="ui-inbox-triage-picker-icon" aria-hidden="true">
              {category.icon}
            </span>
          )}
          <span>{category ? category.label : t("未分类")}</span>
          <ChevronDown size={14} strokeWidth={1.8} className="ui-inbox-triage-chevron" aria-hidden="true" />
        </button>
        <motion.button
          type="button"
          className="ui-inbox-triage-accept outline-none"
          aria-pressed={accepted}
          aria-label={accepted ? t("取消确认") : t("确认此项")}
          data-accepted={accepted ? "true" : "false"}
          onClick={() => onToggleAccept?.(item.id, !accepted)}
          whileTap={reduce ? undefined : { scale: 0.9 }}
          transition={fastSpring}
        >
          <motion.span
            className="ui-inbox-triage-accept-icon"
            initial={false}
            animate={reduce ? undefined : { scale: accepted ? 1.06 : 1 }}
            transition={fastSpring}
          >
            <Check size={14} strokeWidth={2.2} aria-hidden="true" />
          </motion.span>
        </motion.button>
      </div>
    </motion.li>
  );
}

export function InboxTriage(props: InboxTriageProps | InboxGroupsProps) {
  const grouped = "groups" in props;
  const showFilters = !grouped || props.groups.length > 1;
  const {
    title,
    subtitle,
    icon,
    status,
    categories,
    items,
    activeCategory,
    defaultCategory = "all",
    onCategoryChange,
    onMoveItem,
    onToggleAccept,
    onAcceptRemaining,
    allLabel = t("全部"),
    moveMenuLabel = t("移至"),
    emptyText = t("暂无条目"),
    formatProgress = defaultFormatProgress,
    formatAcceptAction = defaultFormatAcceptAction,
    acceptDoneLabel = t("已全部确认"),
    className = "",
  }: InboxTriageProps = grouped ? { ...props, categories: [], items: [] } : props;
  const id = useId();
  const reduce = useReduce();
  const rootRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  useOnePress(rootRef);

  const [innerCategory, setInnerCategory] = useState(defaultCategory);
  const currentCategory = activeCategory === undefined ? innerCategory : activeCategory;
  const [seenCategory, setSeenCategory] = useState(currentCategory);
  const [switched, setSwitched] = useState(false);
  if (seenCategory !== currentCategory) {
    setSeenCategory(currentCategory);
    setSwitched(true);
  }

  const [openMenu, setOpenMenu] = useState<{ itemId: string; anchor: HTMLButtonElement; key: number } | null>(null);
  const menuSeq = useRef(0);
  const [viewportHeight, setViewportHeight] = useState<number | "auto">("auto");

  useLayoutEffect(() => {
    const node = contentRef.current;
    if (grouped || !node || typeof ResizeObserver === "undefined") return;
    const sync = () => {
      const next = node.getBoundingClientRect().height;
      if (next > 0) setViewportHeight(prev => (prev === next ? prev : next));
    };
    sync();
    const observer = new ResizeObserver(entries => {
      const entry = entries[0];
      const next = entry?.borderBoxSize?.[0]?.blockSize ?? entry?.contentRect.height ?? node.getBoundingClientRect().height;
      if (next > 0) setViewportHeight(prev => (prev === next ? prev : next));
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [grouped]);

  const categoryById = useMemo(() => new Map(categories.map(category => [category.id, category])), [categories]);

  const categoryCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of items) {
      counts.set(item.categoryId, (counts.get(item.categoryId) ?? 0) + 1);
    }
    return counts;
  }, [items]);

  const classifiedCount = useMemo(
    () => items.reduce((count, item) => (categoryById.has(item.categoryId) ? count + 1 : count), 0),
    [items, categoryById],
  );

  const remainingIds = useMemo(() => items.filter(item => !item.accepted).map(item => item.id), [items]);
  const totalCount = items.length;
  const progressRatio = totalCount > 0 ? classifiedCount / totalCount : 0;

  const filters = grouped ? props.groups : categories.map(category => ({
    ...category, count: categoryCounts.get(category.id) ?? 0,
  }));
  const tabs = [
    { id: "all", label: allLabel, count: grouped ? props.groups.reduce((sum, group) => sum + group.count, 0) : totalCount, icon: undefined },
    ...filters,
  ];

  const tabStopId = tabs.some(tab => tab.id === currentCategory) ? currentCategory : tabs[0]?.id;
  const isAllView = currentCategory === "all";

  const locale = useLocale();
  const groupedSections = useMemo(() => {
    if (!isAllView) return [];
    const sections = categories
      .map(category => ({
        id: category.id,
        label: category.label,
        items: items.filter(item => item.categoryId === category.id),
      }))
      .filter(group => group.items.length > 0);
    const unclassified = items.filter(item => !categoryById.has(item.categoryId));
    if (unclassified.length > 0) {
      sections.push({ id: "__unclassified__", label: t("未分类"), items: unclassified });
    }
    return sections;
  }, [isAllView, categories, items, categoryById, locale]);

  const filteredItems = useMemo(() => {
    if (isAllView) return items;
    return items.filter(item => item.categoryId === currentCategory);
  }, [isAllView, items, currentCategory]);

  const activeMenuItem = useMemo(() => {
    if (!openMenu) return null;
    if (isAllView) {
      return groupedSections.flatMap(section => section.items).find(item => item.id === openMenu.itemId) ?? null;
    }
    return filteredItems.find(item => item.id === openMenu.itemId) ?? null;
  }, [openMenu, isAllView, groupedSections, filteredItems]);

  const selectCategory = useCallback(
    (nextCategory: string) => {
      setOpenMenu(null);
      if (nextCategory === currentCategory) return;
      if (activeCategory === undefined) setInnerCategory(nextCategory);
      onCategoryChange?.(nextCategory);
    },
    [activeCategory, currentCategory, onCategoryChange],
  );

  const handleToggleMenu = useCallback((itemId: string, anchor: HTMLButtonElement) => {
    setOpenMenu(current => (current?.itemId === itemId ? null : { itemId, anchor, key: ++menuSeq.current }));
  }, []);

  const handleOpenMenu = useCallback((itemId: string, anchor: HTMLButtonElement) => {
    setOpenMenu({ itemId, anchor, key: ++menuSeq.current });
  }, []);

  const handleCloseMenu = useCallback((restoreFocus: boolean, anchor?: HTMLButtonElement | null) => {
    setOpenMenu(null);
    if (restoreFocus && anchor?.isConnected) {
      anchor.focus({ preventScroll: true });
    }
  }, []);

  const handleTabKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const next = moveButtonFocus(event, false);
    const nextCategory = next?.dataset.category;
    if (nextCategory) selectCategory(nextCategory);
  };

  const menuId = `${id}-move-menu`;
  const hasVisibleRows = isAllView ? groupedSections.length > 0 : filteredItems.length > 0;
  const activeTabId = tabs.some(tab => tab.id === currentCategory) ? `${id}-tab-${currentCategory}` : undefined;

  return (
    <div
      ref={rootRef}
      data-reduce={reduce ? "true" : undefined}
      className={`ui-kit ui-inbox-triage ${className}`}
    >
      {showFilters && <header className="ui-inbox-triage-header">
        <div className="ui-inbox-triage-identity">
          {icon != null && (
            <div className="ui-inbox-triage-icon-well" aria-hidden="true">
              {icon}
            </div>
          )}
          <div className="ui-inbox-triage-heading-group">
            {subtitle != null && <p className="ui-inbox-triage-subtitle">{subtitle}</p>}
            <h2 className="ui-inbox-triage-title">{title}</h2>
          </div>
        </div>
        {status != null && (
          <span className="ui-inbox-triage-status" data-tone={status.tone ?? "neutral"}>
            <span className="ui-inbox-triage-status-dot" aria-hidden="true" />
            <span>{status.label}</span>
          </span>
        )}
      </header>}

      {showFilters && <div
        role="tablist"
        aria-label={grouped && typeof title === "string" ? title : t("分类筛选")}
        className="ui-inbox-triage-tabs"
        onKeyDown={handleTabKeyDown}
      >
        {tabs.map(tab => {
          const selected = tab.id === currentCategory;
          return (
            <button
              key={tab.id}
              id={`${id}-tab-${tab.id}`}
              type="button"
              role="tab"
              aria-selected={selected}
              aria-controls={`${id}-panel`}
              tabIndex={tab.id === tabStopId ? 0 : -1}
              data-category={tab.id}
              className="ui-inbox-triage-tab outline-none"
              onClick={() => selectCategory(tab.id)}
            >
              {selected && (
                <motion.span
                  aria-hidden="true"
                  className="ui-inbox-triage-tab-pill"
                  layoutId={reduce ? undefined : `${id}-tab-pill`}
                  transition={reduce ? { duration: 0 } : tabSpring}
                />
              )}
              <span className="ui-inbox-triage-tab-inner">
                {tab.icon != null && (
                  <span className="ui-inbox-triage-tab-icon" aria-hidden="true">
                    {tab.icon}
                  </span>
                )}
                <span className="ui-inbox-triage-tab-label">{tab.label}</span>
                <span className="ui-inbox-triage-tab-count">{tab.count}</span>
              </span>
            </button>
          );
        })}
      </div>}

      <motion.div
        className="ui-inbox-triage-viewport"
        initial={false}
        animate={{ height: grouped ? "auto" : viewportHeight }}
        transition={reduce ? { duration: 0 } : heightSpring}
      >
        <div ref={contentRef} className="ui-inbox-triage-content">
          <motion.div
            key={grouped ? "groups" : currentCategory}
            id={`${id}-panel`}
            role={showFilters ? "tabpanel" : undefined}
            aria-labelledby={showFilters ? activeTabId : undefined}
            className="ui-inbox-triage-panel"
            initial={switched && !reduce ? { opacity: 0, y: 6 } : false}
            animate={{ opacity: 1, y: 0 }}
            transition={reduce ? { duration: 0 } : { duration: 0.2, ease: [0.22, 1, 0.36, 1] }}
          >
            {grouped ? props.children : !hasVisibleRows ? (
              <div className="ui-inbox-triage-empty">{emptyText}</div>
            ) : isAllView ? (
              groupedSections.map(section => {
                const groupHeadingId = `${id}-group-${section.id}`;
                return (
                  <section key={section.id} className="ui-inbox-triage-group" aria-labelledby={groupHeadingId}>
                    <h3 id={groupHeadingId} className="ui-inbox-triage-group-heading">
                      <span>{section.label}</span>
                      <span className="ui-inbox-triage-group-count">{section.items.length}</span>
                    </h3>
                    <ul className="ui-inbox-triage-list">
                      {section.items.map(item => (
                        <TriageRow
                          key={item.id}
                          item={item}
                          category={categoryById.get(item.categoryId)}
                          menuId={menuId}
                          isMenuOpen={activeMenuItem?.id === item.id}
                          reduce={reduce}
                          onToggleMenu={handleToggleMenu}
                          onOpenMenu={handleOpenMenu}
                          onToggleAccept={onToggleAccept}
                        />
                      ))}
                    </ul>
                  </section>
                );
              })
            ) : (
              <ul className="ui-inbox-triage-list">
                {filteredItems.map(item => (
                  <TriageRow
                    key={item.id}
                    item={item}
                    category={categoryById.get(item.categoryId)}
                    menuId={menuId}
                    isMenuOpen={activeMenuItem?.id === item.id}
                    reduce={reduce}
                    onToggleMenu={handleToggleMenu}
                    onOpenMenu={handleOpenMenu}
                    onToggleAccept={onToggleAccept}
                  />
                ))}
              </ul>
            )}
          </motion.div>
        </div>
      </motion.div>

      {!grouped && <footer className="ui-inbox-triage-footer">
        <div
          className="ui-inbox-triage-progress-track"
          role="progressbar"
          aria-label={t("分类进度")}
          aria-valuemin={0}
          aria-valuemax={totalCount}
          aria-valuenow={classifiedCount}
        >
          <motion.span
            className="ui-inbox-triage-progress-fill"
            initial={false}
            animate={{ scaleX: progressRatio }}
            transition={reduce ? { duration: 0 } : spring}
          />
        </div>
        <span className="ui-inbox-triage-progress-text">{formatProgress(classifiedCount, totalCount)}</span>
        <motion.button
          type="button"
          className="ui-inbox-triage-submit outline-none"
          disabled={remainingIds.length === 0}
          onClick={() => {
            if (remainingIds.length > 0) onAcceptRemaining?.(remainingIds);
          }}
          whileTap={reduce || remainingIds.length === 0 ? undefined : { scale: 0.97 }}
          transition={fastSpring}
        >
          <Check size={15} strokeWidth={2.1} aria-hidden="true" />
          <span>{remainingIds.length > 0 ? formatAcceptAction(remainingIds.length) : acceptDoneLabel}</span>
        </motion.button>
      </footer>}

      <AnimatePresence>
        {openMenu && activeMenuItem && (
          <MoveCategoryMenu
            key={openMenu.key}
            id={menuId}
            anchor={openMenu.anchor}
            heading={moveMenuLabel}
            categories={categories}
            currentCategoryId={activeMenuItem.categoryId}
            onSelect={nextCategoryId => {
              if (nextCategoryId !== activeMenuItem.categoryId) {
                onMoveItem?.(activeMenuItem.id, nextCategoryId);
              }
            }}
            onClose={restoreFocus => handleCloseMenu(restoreFocus, openMenu.anchor)}
          />
        )}
      </AnimatePresence>
    </div>
  );
}
