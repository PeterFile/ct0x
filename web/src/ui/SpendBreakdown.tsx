import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { AnimatePresence, animate, motion } from "motion/react";
import { Check, Coins } from "lucide-react";
import { useReduce } from "./useReduce";
import "./spend-breakdown.css";

export interface SpendCategory {
  id: string;
  label: string;
  color: string;
  icon?: ReactNode;
}

export interface SpendStep {
  id: string;
  label: string;
  breakdown: Record<string, number>;
  pending?: boolean;
}

export type SpendStatus = "running" | "done" | "idle";
export type SpendView = "step" | "model";

interface SpendOptions {
  title: ReactNode;
  subtitle?: ReactNode;
  icon?: ReactNode;
  status?: SpendStatus;
  statusLabel?: ReactNode;
  budget: number;
  budgetLabel?: ReactNode;
  categories: readonly SpendCategory[];
  view?: SpendView;
  defaultView?: SpendView;
  onViewChange?: (view: SpendView) => void;
  formatAmount?: (value: number) => string;
  formatRemaining?: (remaining: number, budget: number) => ReactNode;
  stepTabLabel?: string;
  modelTabLabel?: string;
  stepHeading?: ReactNode;
  modelHeading?: ReactNode;
  emptyAmountText?: string;
  className?: string;
}

export type SpendBreakdownProps = SpendOptions & (
  | { steps: readonly SpendStep[]; summary?: never }
  | { steps?: never; summary: { breakdown: SpendStep["breakdown"]; remaining: number } }
);

const EASE = [0.22, 1, 0.36, 1] as const;
const BAR_SPRING = { type: "spring", stiffness: 320, damping: 32 } as const;
const TAB_SPRING = { type: "spring", stiffness: 460, damping: 38 } as const;
const INSTANT = { duration: 0 } as const;

const MATRIX_RINGS = [2, 1, 2, 1, 0, 1, 2, 1, 2] as const;

const DEFAULT_STATUS_LABELS: Record<SpendStatus, string> = {
  running: "运行中",
  done: "已完成",
  idle: "未开始",
};

const defaultFormatAmount = (value: number) => `$${value.toFixed(2)}`;

const clipReveal = (share: number) => {
  const clamped = Math.min(1, Math.max(0, share));
  return `inset(0 ${(1 - clamped) * 100}% 0 0 round 9999px)`;
};

function sanitizeAmount(value: number | undefined) {
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? value : 0;
}

function useAnimatedAmount(target: number, reduce: boolean) {
  const [shown, setShown] = useState(target);
  const fromRef = useRef(target);

  useEffect(() => {
    if (reduce) {
      fromRef.current = target;
      setShown(target);
      return;
    }
    if (fromRef.current === target) return;
    const controls = animate(fromRef.current, target, {
      duration: 0.32,
      ease: EASE,
      onUpdate: (value) => {
        fromRef.current = value;
        setShown(value);
      },
      onComplete: () => {
        fromRef.current = target;
        setShown(target);
      },
    });
    return () => controls.stop();
  }, [target, reduce]);

  return reduce ? target : shown;
}

function useMeasuredHeight() {
  const [node, setNode] = useState<HTMLDivElement | null>(null);
  const [height, setHeight] = useState<number | null>(null);

  useEffect(() => {
    if (!node || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      setHeight(Math.round(entry.contentRect.height));
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [node]);

  return [setNode, height] as const;
}

interface StackedSegmentsProps {
  categories: readonly SpendCategory[];
  amounts: readonly number[];
  scale: number;
  reduce: boolean;
}

function StackedSegments({ categories, amounts, scale, reduce }: StackedSegmentsProps) {
  let firstActive = -1;
  let lastActive = -1;
  for (let i = 0; i < categories.length; i += 1) {
    if (amounts[i] > 0) {
      if (firstActive === -1) firstActive = i;
      lastActive = i;
    }
  }

  return (
    <div className="ui-spend-segments">
      {categories.map((category, index) => {
        const amount = amounts[index] ?? 0;
        const active = amount > 0;
        const widthPct = active && scale > 0 ? Math.min(100, (amount / scale) * 100) : 0;
        return (
          <motion.div
            key={category.id}
            className="ui-spend-segment"
            data-category-id={category.id}
            data-active={active || undefined}
            data-first={index === firstActive ? "" : undefined}
            data-last={index === lastActive ? "" : undefined}
            initial={reduce ? false : { width: "0%" }}
            animate={{ width: `${widthPct}%` }}
            transition={reduce ? INSTANT : BAR_SPRING}
          >
            <span className="ui-spend-segment-fill" style={{ backgroundColor: category.color }} />
          </motion.div>
        );
      })}
    </div>
  );
}

export function SpendBreakdown({
  title,
  subtitle,
  icon,
  status = "done",
  statusLabel,
  budget,
  budgetLabel = "预算",
  categories,
  steps,
  summary,
  view,
  defaultView = "step",
  onViewChange,
  formatAmount = defaultFormatAmount,
  formatRemaining,
  stepTabLabel = "步骤",
  modelTabLabel = "模型",
  stepHeading = "按步骤",
  modelHeading = "按模型",
  emptyAmountText = "–",
  className = "",
}: SpendBreakdownProps) {
  const uid = useId();
  const reduce = useReduce();
  const [internalView, setInternalView] = useState<SpendView>(defaultView);
  const activeView = view ?? internalView;
  const stepTabRef = useRef<HTMLButtonElement>(null);
  const modelTabRef = useRef<HTMLButtonElement>(null);

  const safeBudget = Number.isFinite(budget) && budget > 0 ? budget : 0;

  const { categoryTotals, stepRows, total, maxStepTotal, maxCategoryTotal } = useMemo(() => {
    const totals = categories.map(category => sanitizeAmount(summary?.breakdown[category.id]));
    let maxStep = 0;

    const computedSteps = (steps ?? []).map((step) => {
      const amounts = categories.map((category, index) => {
        const value = step.pending ? 0 : sanitizeAmount(step.breakdown[category.id]);
        totals[index] += value;
        return value;
      });
      const stepTotal = amounts.reduce((sum, value) => sum + value, 0);
      if (stepTotal > maxStep) maxStep = stepTotal;
      const order = categories.map((_, index) => index).sort((a, b) => amounts[b] - amounts[a]);
      return {
        step,
        stepCategories: order.map(index => categories[index]),
        amounts: order.map(index => amounts[index]),
        total: stepTotal,
        isEmpty: Boolean(step.pending) || stepTotal === 0,
      };
    });

    let grandTotal = 0;
    let maxCategory = 0;
    for (let i = 0; i < totals.length; i += 1) {
      grandTotal += totals[i];
      if (totals[i] > maxCategory) maxCategory = totals[i];
    }

    return {
      categoryTotals: totals,
      stepRows: computedSteps,
      total: grandTotal,
      maxStepTotal: maxStep,
      maxCategoryTotal: maxCategory,
    };
  }, [categories, steps, summary]);

  const rawRemaining = safeBudget - total;
  const remaining = summary?.remaining ?? (Math.abs(rawRemaining) < 1e-9 ? 0 : rawRemaining);
  const isOverBudget = remaining < 0;

  const displayedTotal = useAnimatedAmount(total, reduce || !!summary);

  const trackMax = safeBudget > 0 ? Math.max(safeBudget * 1.08, total) : total > 0 ? total : 1;
  const budgetPct = safeBudget > 0 ? Math.min(100, (safeBudget / trackMax) * 100) : total > 0 ? 0 : 88;
  const budgetAlign = budgetPct > 92 ? "end" : budgetPct < 8 ? "start" : "center";

  const stepScale = Math.max(maxStepTotal, status === "running" ? safeBudget * 0.4 : 0, 0.0001);
  const modelScale = maxCategoryTotal > 0 ? maxCategoryTotal : 1;

  const [rowsRef, measuredHeight] = useMeasuredHeight();

  const selectView = (next: SpendView) => {
    if (next === activeView) return;
    if (view === undefined) setInternalView(next);
    onViewChange?.(next);
  };

  const onTabKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) {
      return;
    }
    let next: SpendView | null = null;
    if (event.key === "ArrowRight" || event.key === "ArrowLeft") {
      next = activeView === "step" ? "model" : "step";
    } else if (event.key === "Home") {
      next = "step";
    } else if (event.key === "End") {
      next = "model";
    }
    if (!next) return;
    event.preventDefault();
    (next === "step" ? stepTabRef : modelTabRef).current?.focus();
    selectView(next);
  };

  const resolvedStatusLabel = statusLabel ?? DEFAULT_STATUS_LABELS[status];
  const headerIcon = icon === undefined ? <Coins size={18} strokeWidth={1.75} aria-hidden /> : icon;

  const remainingContent = formatRemaining
    ? formatRemaining(remaining, safeBudget)
    : remaining >= 0
      ? `剩余 ${formatAmount(remaining)} / ${formatAmount(safeBudget)}`
      : `超出 ${formatAmount(-remaining)} / ${formatAmount(safeBudget)}`;

  const titleId = `${uid}-title`;
  const panelId = `${uid}-panel`;
  const stepTabId = `${uid}-tab-step`;
  const modelTabId = `${uid}-tab-model`;

  return (
    <section
      className={`ui-kit ui-spend ${className}`}
      aria-labelledby={titleId}
      data-status={summary ? undefined : status}
      data-view={summary ? "summary" : activeView}
      data-reduce={reduce || undefined}
    >
      <header className="ui-spend-header">
        <div className="ui-spend-identity">
          {headerIcon !== null && headerIcon !== false && (
            <div className="ui-spend-icon-well" aria-hidden>
              {headerIcon}
            </div>
          )}
          <div className="ui-spend-titles">
            <h3 id={titleId} className="ui-spend-title">
              {title}
            </h3>
            {subtitle !== undefined && subtitle !== null && subtitle !== false && (
              <p className="ui-spend-subtitle">{subtitle}</p>
            )}
          </div>
        </div>

        {!summary && <div className="ui-spend-status" data-status={status}>
          <AnimatePresence initial={false} mode="popLayout">
            <motion.span
              key={status}
              className="ui-spend-status-content"
              initial={reduce ? false : { opacity: 0, y: -3 }}
              animate={{ opacity: 1, y: 0 }}
              exit={reduce ? { opacity: 0, transition: INSTANT } : { opacity: 0, y: 3 }}
              transition={reduce ? INSTANT : { duration: 0.18, ease: EASE }}
            >
              {status === "running" && (
                <span className="ui-spend-matrix" aria-hidden>
                  {MATRIX_RINGS.map((ring, index) => (
                    <span key={index} className="ui-spend-matrix-dot" data-ring={ring} />
                  ))}
                </span>
              )}
              {status === "done" && <Check size={14} strokeWidth={2.2} aria-hidden />}
              {status === "idle" && <span className="ui-spend-idle-dot" aria-hidden />}
              <span>{resolvedStatusLabel}</span>
            </motion.span>
          </AnimatePresence>
        </div>}
      </header>

      <div className="ui-spend-hero">
        <p className="ui-spend-total" data-testid="spend-total">
          {formatAmount(displayedTotal)}
        </p>
        <p
          className="ui-spend-remaining"
          data-over-budget={isOverBudget || undefined}
          data-testid="spend-remaining"
        >
          {remainingContent}
        </p>
      </div>

      <div className="ui-spend-budget-section">
        <div className="ui-spend-budget-caption">
          <motion.span
            className="ui-spend-budget-label"
            data-align={budgetAlign}
            initial={false}
            animate={{ left: `${budgetPct}%` }}
            transition={reduce ? INSTANT : BAR_SPRING}
          >
            {budgetLabel}
          </motion.span>
        </div>

        <div className="ui-spend-bar-wrap">
          <div
            className="ui-spend-bar-track"
            role="meter"
            aria-label={typeof budgetLabel === "string" ? budgetLabel : "预算"}
            aria-valuemin={0}
            aria-valuemax={safeBudget}
            aria-valuenow={Math.min(Number(total.toPrecision(15)), safeBudget)}
            aria-valuetext={`${formatAmount(total)} / ${formatAmount(safeBudget)}`}
          >
            <motion.div
              className="ui-spend-bar-overflow"
              aria-hidden
              initial={false}
              animate={{ left: `${budgetPct}%` }}
              transition={reduce ? INSTANT : BAR_SPRING}
            >
              <svg className="ui-spend-bar-hatch" aria-hidden="true" width="100%" height="100%">
                <defs>
                  <pattern
                    id={`${uid}-hatch`}
                    width="6"
                    height="6"
                    patternUnits="userSpaceOnUse"
                    patternTransform="rotate(45)"
                  >
                    <line x1="0" y1="0" x2="0" y2="6" stroke="currentColor" strokeWidth="2" />
                  </pattern>
                </defs>
                <rect width="100%" height="100%" fill={`url(#${uid}-hatch)`} />
              </svg>
            </motion.div>
            <StackedSegments
              categories={categories}
              amounts={categoryTotals}
              scale={trackMax}
              reduce={reduce}
            />
          </div>
          <motion.span
            className="ui-spend-budget-tick"
            aria-hidden
            initial={false}
            animate={{ left: `${budgetPct}%` }}
            transition={reduce ? INSTANT : BAR_SPRING}
          />
        </div>
      </div>

      <AnimatePresence initial={false}>
        {(summary || activeView === "step") && categories.length > 0 && (
          <motion.div
            key="legend"
            className="ui-spend-legend-wrap"
            data-testid="spend-legend"
            initial={reduce ? false : { height: 0, opacity: 0, marginTop: 0 }}
            animate={{ height: "auto", opacity: 1, marginTop: 14 }}
            exit={reduce ? { height: 0, opacity: 0, marginTop: 0, transition: INSTANT } : { height: 0, opacity: 0, marginTop: 0 }}
            transition={reduce ? INSTANT : { duration: 0.2, ease: EASE }}
          >
            <ul className="ui-spend-legend">
              {categories.map((category, index) => (
                <li key={category.id} className="ui-spend-legend-item">
                  <span className="ui-spend-dot" style={{ backgroundColor: category.color }} aria-hidden />
                  {summary ? <span>{category.label} {formatAmount(categoryTotals[index])}</span> : <>
                    <span className="ui-spend-legend-label">{category.label}</span>
                    <span className="ui-spend-legend-amount">{formatAmount(categoryTotals[index])}</span>
                  </>}
                </li>
              ))}
            </ul>
          </motion.div>
        )}
      </AnimatePresence>

      {!summary && <>
      <div className="ui-spend-divider" aria-hidden />

      <div className="ui-spend-section-header">
        <div className="ui-spend-heading-wrap">
          <AnimatePresence initial={false} mode="popLayout">
            <motion.h4
              key={activeView}
              className="ui-spend-heading"
              initial={reduce ? false : { opacity: 0, y: 2 }}
              animate={{ opacity: 1, y: 0 }}
              exit={reduce ? { opacity: 0, transition: INSTANT } : { opacity: 0, y: -2 }}
              transition={reduce ? INSTANT : { duration: 0.16, ease: EASE }}
            >
              {activeView === "step" ? stepHeading : modelHeading}
            </motion.h4>
          </AnimatePresence>
        </div>

        <div
          className="ui-spend-tabs"
          role="tablist"
          aria-label="切换视图"
          onKeyDown={onTabKeyDown}
        >
          {(
            [
              { id: "step" as const, label: stepTabLabel, tabId: stepTabId, ref: stepTabRef },
              { id: "model" as const, label: modelTabLabel, tabId: modelTabId, ref: modelTabRef },
            ]
          ).map((tab) => {
            const selected = activeView === tab.id;
            return (
              <button
                key={tab.id}
                ref={tab.ref}
                id={tab.tabId}
                type="button"
                role="tab"
                aria-selected={selected}
                aria-controls={panelId}
                tabIndex={selected ? 0 : -1}
                className="ui-spend-tab outline-none"
                onClick={() => selectView(tab.id)}
              >
                {selected && (
                  <motion.span
                    className="ui-spend-tab-thumb"
                    aria-hidden
                    layoutId={reduce ? undefined : `${uid}-tab-thumb`}
                    transition={reduce ? INSTANT : TAB_SPRING}
                  />
                )}
                <span className="ui-spend-tab-label">{tab.label}</span>
              </button>
            );
          })}
        </div>
      </div>

      <motion.div
        id={panelId}
        role="tabpanel"
        aria-labelledby={activeView === "step" ? stepTabId : modelTabId}
        className="ui-spend-rows-shell"
        initial={false}
        animate={reduce || measuredHeight === null ? { height: "auto" } : { height: measuredHeight }}
        transition={reduce ? INSTANT : { duration: 0.24, ease: EASE }}
      >
        <div ref={rowsRef}>
          <AnimatePresence initial={false} mode="popLayout">
            {activeView === "step" ? (
              <motion.ul
                key="step"
                className="ui-spend-rows"
                data-testid="spend-step-list"
                initial={reduce ? false : { opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={reduce ? { opacity: 0, transition: INSTANT } : { opacity: 0, transition: { duration: 0.12, ease: EASE } }}
                transition={reduce ? INSTANT : { duration: 0.2, ease: EASE }}
              >
                {stepRows.map(({ step, stepCategories, amounts, total: stepTotal, isEmpty }) => (
                  <li
                    key={step.id}
                    className="ui-spend-row"
                    data-kind="step"
                    data-muted={isEmpty || undefined}
                  >
                    <span className="ui-spend-row-label">
                      <span className="ui-spend-row-text">{step.label}</span>
                    </span>
                    <div className="ui-spend-row-track" aria-hidden>
                      <StackedSegments
                        categories={stepCategories}
                        amounts={amounts}
                        scale={stepScale}
                        reduce={reduce}
                      />
                    </div>
                    <span className="ui-spend-row-amount">
                      {isEmpty ? emptyAmountText : formatAmount(stepTotal)}
                    </span>
                  </li>
                ))}
              </motion.ul>
            ) : (
              <motion.ul
                key="model"
                className="ui-spend-rows"
                data-testid="spend-model-list"
                initial={reduce ? false : { opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={reduce ? { opacity: 0, transition: INSTANT } : { opacity: 0, transition: { duration: 0.12, ease: EASE } }}
                transition={reduce ? INSTANT : { duration: 0.18, ease: EASE }}
              >
                {categories.map((category, index) => {
                  const categoryTotal = categoryTotals[index];
                  const share = categoryTotal > 0 ? categoryTotal / modelScale : 0;
                  const delay = reduce ? 0 : index * 0.035;
                  return (
                    <motion.li
                      key={category.id}
                      className="ui-spend-row"
                      data-kind="model"
                      data-muted={categoryTotal === 0 || undefined}
                      initial={reduce ? false : { opacity: 0, y: 4 }}
                      animate={{ opacity: 1, y: 0 }}
                      transition={reduce ? INSTANT : { duration: 0.22, delay, ease: EASE }}
                    >
                      <span className="ui-spend-row-label">
                        {category.icon !== undefined && category.icon !== null && category.icon !== false ? (
                          <span className="ui-spend-model-icon" aria-hidden>
                            {category.icon}
                          </span>
                        ) : (
                          <span
                            className="ui-spend-model-dot"
                            style={{ backgroundColor: category.color }}
                            aria-hidden
                          />
                        )}
                        <span className="ui-spend-row-text">{category.label}</span>
                      </span>
                      <div className="ui-spend-row-track" aria-hidden>
                        <motion.span
                          className="ui-spend-model-fill"
                          style={{ backgroundColor: category.color }}
                          initial={reduce ? false : { clipPath: clipReveal(0) }}
                          animate={{ clipPath: clipReveal(share) }}
                          transition={reduce ? INSTANT : { duration: 0.28, delay, ease: EASE }}
                        />
                      </div>
                      <span className="ui-spend-row-amount">{formatAmount(categoryTotal)}</span>
                    </motion.li>
                  );
                })}
              </motion.ul>
            )}
          </AnimatePresence>
        </div>
      </motion.div>
      </>}
    </section>
  );
}
