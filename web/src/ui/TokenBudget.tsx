import { t } from "../i18n/ui";
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { Bell, Coins } from "lucide-react";
import { formatProgressPercent } from "./Progress";
import { useReduce } from "./useReduce";
import "./token-budget.css";

export interface TokenBudgetEntry {
  id: string;
  name: string;
  detail?: string;
  used: number;
  limit: number;
  color?: string;
}

export interface TokenBudgetGroup {
  id: string;
  label: string;
  entries: readonly TokenBudgetEntry[];
}

export interface TokenBudgetProps {
  title: ReactNode;
  subtitle?: ReactNode;
  icon?: ReactNode;
  totalUsed?: number;
  totalLimit: number;
  groups: readonly TokenBudgetGroup[];
  activeGroup?: string;
  defaultGroup?: string;
  onGroupChange?: (groupId: string) => void;
  alertThreshold?: number;
  defaultAlertThreshold?: number;
  onAlertThresholdChange?: (threshold: number) => void;
  minThreshold?: number;
  maxThreshold?: number;
  step?: number;
  forecastText?: ReactNode;
  forecastTone?: "warning" | "danger" | "neutral";
  formatValue?: (value: number) => string;
  formatTotalSuffix?: (limitText: string) => ReactNode;
  formatUsedPercent?: (percent: number) => ReactNode;
  formatAlertLabel?: (threshold: number) => ReactNode;
  formatAlertSummary?: (pastCount: number, overCount: number) => ReactNode;
  overLabel?: ReactNode;
  sliderAriaLabel?: string;
  className?: string;
}

type EntryStatus = "normal" | "warning" | "over";

interface ResolvedEntry {
  entry: TokenBudgetEntry;
  color: string;
  ratio: number;
  fillPercent: number;
  displayPercent: number;
  status: EntryStatus;
  past: boolean;
  over: boolean;
}

const DEFAULT_PALETTE = [
  "#4c8dff",
  "#4578d4",
  "#3f65ad",
  "#3a558c",
  "#354870",
  "#303d5a",
] as const;

const TAB_SPRING = { type: "spring", stiffness: 480, damping: 38 } as const;
const BAR_SPRING = { type: "spring", stiffness: 360, damping: 36 } as const;
const LIST_HEIGHT_SPRING = { type: "spring", stiffness: 220, damping: 28, mass: 1 } as const;
const INSTANT = { duration: 0 } as const;
const ENTER_EASE = [0.22, 1, 0.36, 1] as const;
const EXIT_EASE = [0.4, 0, 1, 1] as const;

const useIsoLayoutEffect = typeof window === "undefined" ? useEffect : useLayoutEffect;

function safeNonNegative(value: number): number {
  return Number.isFinite(value) && value > 0 ? value : 0;
}

function defaultFormatValue(value: number): string {
  if (!Number.isFinite(value) || value === 0) return "0";
  const abs = Math.abs(value);
  const sign = value < 0 ? "-" : "";
  const compact = (scaled: number) => scaled.toFixed(1).replace(/\.0$/, "");
  if (abs >= 1e9) return `${sign}${compact(abs / 1e9)}B`;
  if (abs >= 1e6) return `${sign}${compact(abs / 1e6)}M`;
  if (abs >= 1e3) return `${sign}${compact(abs / 1e3)}K`;
  return String(value);
}

function defaultFormatTotalSuffix(limitText: string): ReactNode {
  return `/ ${limitText} tokens`;
}

function defaultFormatUsedPercent(percent: number): ReactNode {
  return t("已用 {0}%", percent);
}

function defaultFormatAlertLabel(threshold: number): ReactNode {
  return t("预警阈值 {0}%", threshold);
}

function defaultFormatAlertSummary(pastCount: number, overCount: number): ReactNode {
  return t("{0} 项达预警，{1} 项超额", pastCount, overCount);
}

function resolveColor(index: number): string {
  return DEFAULT_PALETTE[Math.min(index, DEFAULT_PALETTE.length - 1)];
}

interface BudgetGroupPanelProps {
  groupId: string;
  uid: string;
  hasTabs: boolean;
  rows: readonly ResolvedEntry[];
  tickPercent: number;
  reduce: boolean;
  formatValue: (value: number) => string;
  overLabel: ReactNode;
  onMeasureTarget: (node: HTMLDivElement) => void;
}

function BudgetGroupPanel({
  groupId,
  uid,
  hasTabs,
  rows,
  tickPercent,
  reduce,
  formatValue,
  overLabel,
  onMeasureTarget,
}: BudgetGroupPanelProps) {
  const present = useIsPresent();
  const panelRef = useRef<HTMLDivElement>(null);

  useIsoLayoutEffect(() => {
    if (present && panelRef.current) {
      onMeasureTarget(panelRef.current);
    }
  }, [present, onMeasureTarget, groupId, rows.length]);

  const panelId = hasTabs ? `${uid}-panel-${groupId}` : undefined;
  const tabId = hasTabs ? `${uid}-tab-${groupId}` : undefined;

  return (
    <motion.div
      ref={panelRef}
      id={present ? panelId : undefined}
      role={hasTabs ? "tabpanel" : undefined}
      aria-labelledby={hasTabs ? tabId : undefined}
      aria-hidden={!present || undefined}
      inert={!present || undefined}
      className="ui-token-budget-panel"
      initial={reduce ? false : { opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      exit={reduce ? undefined : { opacity: 0, y: -4, transition: { duration: 0.2, ease: EXIT_EASE } }}
      transition={reduce ? INSTANT : { duration: 0.28, ease: ENTER_EASE }}
    >
      <ul className="ui-token-budget-list">
        {rows.map(({ entry, color, fillPercent, displayPercent, status }) => (
          <li
            key={entry.id}
            className="ui-token-budget-row"
            data-entry-id={entry.id}
            data-status={status}
          >
            <span
              className="ui-token-budget-dot"
              style={{ backgroundColor: color }}
              aria-hidden="true"
            />
            <div className="ui-token-budget-row-main">
              <div className="ui-token-budget-row-top">
                <div className="ui-token-budget-entry-label">
                  <span className="ui-token-budget-entry-name">{entry.name}</span>
                  {entry.detail ? (
                    <span className="ui-token-budget-entry-detail">, {entry.detail}</span>
                  ) : null}
                </div>
                <span className="ui-token-budget-entry-ratio">
                  {formatValue(entry.used)} / {formatValue(entry.limit)}
                </span>
              </div>
              <div className="ui-token-budget-row-track">
                <motion.div
                  className="ui-token-budget-row-fill"
                  data-status={status}
                  initial={false}
                  animate={{ width: `${fillPercent}%` }}
                  transition={reduce ? INSTANT : BAR_SPRING}
                />
                <span
                  className="ui-token-budget-row-tick"
                  style={{ left: `${tickPercent}%` }}
                  aria-hidden="true"
                />
              </div>
            </div>
            <span className="ui-token-budget-badge" data-status={status}>
              {status === "over" ? overLabel : `${displayPercent}%`}
            </span>
          </li>
        ))}
      </ul>
    </motion.div>
  );
}

type Heading = Pick<TokenBudgetProps, "title" | "subtitle" | "icon">;
type Total = { value: string; suffix: ReactNode; percent?: ReactNode };
type UsageProps = Heading & {
  summary: Total | null;
  children?: ReactNode;
  className?: string;
};

function BudgetHeading({ title, subtitle, icon, titleId }: Heading & { titleId?: string }) {
  return (
    <div className="ui-token-budget-heading">
      <div className="ui-token-budget-icon" aria-hidden="true">
        {icon ?? <Coins size={18} strokeWidth={1.75} aria-hidden="true" />}
      </div>
      <div className="ui-token-budget-titles">
        <div id={titleId} className="ui-token-budget-title">
          {title}
        </div>
        {subtitle != null && subtitle !== false ? (
          <div className="ui-token-budget-subtitle">{subtitle}</div>
        ) : null}
      </div>
    </div>
  );
}

function BudgetTotal({ value, suffix, percent }: Total) {
  return <div className="ui-token-budget-hero">
    <div className="ui-token-budget-total">
      <span className="ui-token-budget-total-value">{value}</span>{" "}
      <span className="ui-token-budget-total-suffix">{suffix}</span>
    </div>
    {percent != null && <span className="ui-token-budget-used-percent">{percent}</span>}
  </div>;
}

function BudgetSegments({ segments, reduce }: {
  segments: readonly { id: string; color: string; widthPercent: number }[];
  reduce: boolean;
}) {
  return (
    <div className="ui-token-budget-stacked" aria-hidden="true">
      {segments.map((segment) => (
        <motion.div
          key={segment.id}
          className="ui-token-budget-segment"
          data-segment-id={segment.id}
          style={{ backgroundColor: segment.color }}
          initial={false}
          animate={{ width: `${segment.widthPercent}%` }}
          transition={reduce ? INSTANT : BAR_SPRING}
        />
      ))}
    </div>
  );
}

export function TokenDistribution({ parts, total, formatValue = defaultFormatValue, rows = false }: {
  parts: readonly { name: string; value?: number }[];
  total: number;
  formatValue?: (value: number) => string;
  rows?: boolean;
}) {
  const reduce = useReduce();
  if (!rows) {
    if (!total) return null;
    const segments = parts.flatMap(({ name, value }, index) => value ? [{
      id: name, color: resolveColor(index), widthPercent: value / total * 100,
    }] : []);
    return <BudgetSegments segments={segments} reduce={reduce} />;
  }
  return <dl className="ui-token-budget-list" aria-label={t("Token 构成")}>
    {parts.map(({ name, value }, index) => {
      const percent = value !== undefined && total > 0 ? value / total * 100 : undefined;
      const color = resolveColor(index);
      return <div key={name} className="ui-token-share">
        <dt className="ui-token-budget-entry-name">
          <span className="ui-token-budget-dot" style={{ backgroundColor: color }} aria-hidden="true" />
          {name}
        </dt>
        <dd>
          <span className="ui-token-budget-entry-ratio">{value === undefined ? t("未知") : formatValue(value)}</span>
          {percent !== undefined && <span className="ui-token-budget-badge">{formatProgressPercent(percent)}</span>}
          {percent !== undefined && <div className="ui-token-budget-row-track" aria-hidden="true">
            <motion.div className="ui-token-budget-row-fill" initial={false}
              style={{ backgroundColor: color }} animate={{ width: percent + "%" }} transition={reduce ? INSTANT : BAR_SPRING} />
          </div>}
        </dd>
      </div>;
    })}
  </dl>;
}

export function TokenBudget(props: TokenBudgetProps | UsageProps) {
  const reduce = useReduce();
  if (!("summary" in props)) return <GroupedBudget {...props} reduce={reduce} />;
  return <div className={`ui-kit ui-token-budget ui-token-usage ${props.className ?? ""}`.trim()} data-reduce={reduce || undefined}>
    <BudgetHeading title={props.title} subtitle={props.subtitle} icon={props.icon} />
    {props.summary && <BudgetTotal {...props.summary} />}
    {props.children}
  </div>;
}

function GroupedBudget({
  reduce,
  title,
  subtitle,
  icon,
  totalUsed,
  totalLimit,
  groups,
  activeGroup,
  defaultGroup,
  onGroupChange,
  alertThreshold,
  defaultAlertThreshold = 80,
  onAlertThresholdChange,
  minThreshold = 50,
  maxThreshold = 100,
  step = 1,
  forecastText,
  forecastTone = "warning",
  formatValue = defaultFormatValue,
  formatTotalSuffix = defaultFormatTotalSuffix,
  formatUsedPercent = defaultFormatUsedPercent,
  formatAlertLabel = defaultFormatAlertLabel,
  formatAlertSummary = defaultFormatAlertSummary,
  overLabel = t("超额"),
  sliderAriaLabel = t("预警阈值"),
  className = "",
}: TokenBudgetProps & { reduce: boolean }) {
  const uid = useId();
  const titleId = `${uid}-title`;

  const min = Number.isFinite(minThreshold) ? minThreshold : 50;
  const max = Number.isFinite(maxThreshold) ? Math.max(min, maxThreshold) : Math.max(min, 100);
  const safeStep = Number.isFinite(step) && step > 0 ? step : 1;

  const clampThreshold = useCallback(
    (value: number) => Math.min(max, Math.max(min, Number.isFinite(value) ? value : min)),
    [min, max],
  );

  const [internalGroup, setInternalGroup] = useState<string | undefined>(
    () => defaultGroup ?? groups[0]?.id,
  );
  const [internalThreshold, setInternalThreshold] = useState<number>(() =>
    clampThreshold(defaultAlertThreshold),
  );

  const resolvedGroup = useMemo(() => {
    const candidate = activeGroup ?? internalGroup;
    return groups.find((group) => group.id === candidate) ?? groups[0];
  }, [activeGroup, internalGroup, groups]);

  const currentGroupId = resolvedGroup?.id ?? "";
  const entries = resolvedGroup?.entries ?? [];
  const hasTabs = groups.length > 1;
  const threshold = clampThreshold(alertThreshold ?? internalThreshold);
  const tickPercent = Math.min(100, Math.max(0, threshold));

  const sliderRatio = max > min ? (threshold - min) / (max - min) : 0;
  const sliderFillWidth = `calc(${sliderRatio * 100}% + ${10 - sliderRatio * 20}px)`;

  const safeLimit = safeNonNegative(totalLimit);
  const activeEntriesUsedSum = useMemo(
    () => entries.reduce((sum, entry) => sum + safeNonNegative(entry.used), 0),
    [entries],
  );
  const resolvedTotalUsed = totalUsed !== undefined ? safeNonNegative(totalUsed) : activeEntriesUsedSum;
  const usedPercent = safeLimit > 0 ? Math.round((resolvedTotalUsed / safeLimit) * 100) : 0;

  const rows = useMemo<ResolvedEntry[]>(
    () =>
      entries.map((entry, index) => {
        const used = safeNonNegative(entry.used);
        const limit = safeNonNegative(entry.limit);
        const ratio = limit > 0 ? used / limit : 0;
        const percentValue = ratio * 100;
        const over = limit > 0 && ratio > 1;
        const past = limit > 0 && percentValue + 1e-9 >= threshold;
        const status: EntryStatus = over ? "over" : past ? "warning" : "normal";
        return {
          entry,
          color: entry.color || resolveColor(index),
          ratio,
          fillPercent: Math.min(100, percentValue),
          displayPercent: Math.round(percentValue),
          status,
          past,
          over,
        };
      }),
    [entries, threshold],
  );

  const { pastCount, overCount } = useMemo(
    () =>
      rows.reduce(
        (counts, row) => ({
          pastCount: counts.pastCount + (row.past ? 1 : 0),
          overCount: counts.overCount + (row.over ? 1 : 0),
        }),
        { pastCount: 0, overCount: 0 },
      ),
    [rows],
  );

  const segments = useMemo(() => {
    const scale = safeLimit > 0 ? Math.max(safeLimit, activeEntriesUsedSum) : 0;
    if (scale <= 0) return [];
    return rows
      .map((row) => ({
        id: row.entry.id,
        color: row.color,
        widthPercent: (safeNonNegative(row.entry.used) / scale) * 100,
      }))
      .filter((segment) => segment.widthPercent > 0);
  }, [rows, safeLimit, activeEntriesUsedSum]);

  const [measureTarget, setMeasureTarget] = useState<HTMLDivElement | null>(null);
  const [measuredHeight, setMeasuredHeight] = useState<number | null>(null);

  const handleMeasureTarget = useCallback((node: HTMLDivElement) => {
    setMeasureTarget(node);
  }, []);

  useIsoLayoutEffect(() => {
    if (!measureTarget || typeof ResizeObserver === "undefined") return;
    const sync = () => {
      const next = measureTarget.offsetHeight || measureTarget.scrollHeight;
      if (next > 0) setMeasuredHeight((prev) => (prev === next ? prev : next));
    };
    sync();
    const observer = new ResizeObserver(sync);
    observer.observe(measureTarget);
    return () => observer.disconnect();
  }, [measureTarget]);

  const selectGroup = useCallback(
    (nextGroupId: string) => {
      if (nextGroupId === currentGroupId) return;
      if (activeGroup === undefined) {
        setInternalGroup(nextGroupId);
      }
      onGroupChange?.(nextGroupId);
    },
    [activeGroup, currentGroupId, onGroupChange],
  );

  const handleTabKeyDown = useCallback(
    (event: KeyboardEvent<HTMLDivElement>) => {
      if (
        event.altKey ||
        event.ctrlKey ||
        event.metaKey ||
        event.shiftKey ||
        event.nativeEvent.isComposing ||
        event.nativeEvent.keyCode === 229
      ) {
        return;
      }
      if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key) || groups.length < 2) {
        return;
      }
      const buttons = Array.from(
        event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]'),
      );
      const currentIndex = buttons.findIndex((button) => button === event.target);
      if (currentIndex < 0 || buttons.length !== groups.length) return;
      event.preventDefault();
      const nextIndex =
        event.key === "Home"
          ? 0
          : event.key === "End"
            ? groups.length - 1
            : event.key === "ArrowRight"
              ? (currentIndex + 1) % groups.length
              : (currentIndex - 1 + groups.length) % groups.length;
      buttons[nextIndex]?.focus();
      selectGroup(groups[nextIndex].id);
    },
    [groups, selectGroup],
  );

  const handleThresholdChange = useCallback(
    (event: ChangeEvent<HTMLInputElement>) => {
      const next = clampThreshold(Number(event.currentTarget.value));
      if (alertThreshold === undefined) {
        setInternalThreshold(next);
      }
      onAlertThresholdChange?.(next);
    },
    [alertThreshold, clampThreshold, onAlertThresholdChange],
  );

  const panelNode = (
    <BudgetGroupPanel
      key={currentGroupId}
      groupId={currentGroupId}
      uid={uid}
      hasTabs={hasTabs}
      rows={rows}
      tickPercent={tickPercent}
      reduce={reduce}
      formatValue={formatValue}
      overLabel={overLabel}
      onMeasureTarget={handleMeasureTarget}
    />
  );

  return (
    <section
      className={`ui-kit ui-token-budget ${className}`.trim()}
      aria-labelledby={titleId}
      data-reduce={reduce || undefined}
    >
      <header className="ui-token-budget-header">
        <BudgetHeading title={title} subtitle={subtitle} icon={icon} titleId={titleId} />
        {hasTabs ? (
          <div
            className="ui-token-budget-tabs"
            role="tablist"
            aria-labelledby={titleId}
            onKeyDown={handleTabKeyDown}
          >
            {groups.map((group) => {
              const selected = group.id === currentGroupId;
              return (
                <button
                  key={group.id}
                  id={`${uid}-tab-${group.id}`}
                  type="button"
                  role="tab"
                  className="ui-token-budget-tab outline-none"
                  aria-selected={selected}
                  aria-controls={`${uid}-panel-${group.id}`}
                  tabIndex={selected ? 0 : -1}
                  onClick={() => selectGroup(group.id)}
                >
                  {selected ? (
                    <motion.span
                      className="ui-token-budget-tab-thumb"
                      aria-hidden="true"
                      layoutId={reduce ? undefined : `${uid}-tab-thumb`}
                      layoutDependency={currentGroupId}
                      transition={reduce ? INSTANT : TAB_SPRING}
                    />
                  ) : null}
                  <span className="ui-token-budget-tab-label">{group.label}</span>
                </button>
              );
            })}
          </div>
        ) : null}
      </header>

      <BudgetTotal value={formatValue(resolvedTotalUsed)} suffix={formatTotalSuffix(formatValue(safeLimit))}
        percent={formatUsedPercent(usedPercent)} />

      <div className="ui-token-budget-overview">
        <BudgetSegments segments={segments} reduce={reduce} />
        <span
          className="ui-token-budget-overview-tick"
          data-threshold={threshold}
          style={{ left: `${tickPercent}%` }}
          aria-hidden="true"
        />
      </div>

      {forecastText != null && forecastText !== false ? (
        <div className="ui-token-budget-forecast" data-tone={forecastTone}>
          {forecastText}
        </div>
      ) : null}

      <motion.div
        className="ui-token-budget-list-shell"
        initial={false}
        animate={
          !reduce && measuredHeight !== null && rows.length > 0
            ? { height: measuredHeight }
            : { height: "auto" }
        }
        transition={reduce ? INSTANT : LIST_HEIGHT_SPRING}
      >
        {reduce ? (
          panelNode
        ) : (
          <AnimatePresence initial={false} mode="popLayout">
            {panelNode}
          </AnimatePresence>
        )}
      </motion.div>

      <div className="ui-token-budget-alert">
        <div className="ui-token-budget-alert-top">
          <div className="ui-token-budget-alert-label">
            <Bell size={15} strokeWidth={1.75} className="ui-token-budget-alert-icon" aria-hidden="true" />
            <span>{formatAlertLabel(threshold)}</span>
          </div>
          <span className="ui-token-budget-alert-summary">
            {formatAlertSummary(pastCount, overCount)}
          </span>
        </div>
        <div className="ui-token-budget-slider-wrap">
          <div className="ui-token-budget-slider-track" aria-hidden="true">
            <div className="ui-token-budget-slider-fill" style={{ width: sliderFillWidth }} />
          </div>
          <input
            type="range"
            className="ui-token-budget-slider"
            min={min}
            max={max}
            step={safeStep}
            value={threshold}
            aria-label={sliderAriaLabel}
            aria-valuemin={min}
            aria-valuemax={max}
            aria-valuenow={threshold}
            aria-valuetext={`${threshold}%`}
            onChange={handleThresholdChange}
          />
        </div>
      </div>
    </section>
  );
}
