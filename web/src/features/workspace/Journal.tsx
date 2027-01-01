import { t } from "../../i18n/workspace";
import { useRef, useState, type ReactNode } from "react";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { EmptyState } from "../../ui/EmptyState";
import { PageHeader } from "../../ui/PageHeader";
import { Toast } from "../../ui/Toast";
import { checkRemoteWrite, dismissWrite, errorText, isLocalDirectRead, isTerminalWrite, readJournal, request, type Write } from "../../api/client";
import { branchesPath } from "../../api/directChats";
import type { AnswerInput, Decision } from "../../api/types";
import { useCatalog } from "../../api/queries";
import { confirmedAnswer } from "../../api/answers";
import { writeDetails, type JournalContext } from "./writeDetails";
import "./journal.css";

function OriginalText({ value }: { value: string }) {
  const [open, setOpen] = useState(false);
  const lines = value.split("\n");
  const long = value.length > 140 || lines.length > 3;
  return <>
    <p>{long && !open ? lines.slice(0, 3).join("\n").slice(0, 140) + "…" : value}</p>
    {long && <Button type="button" variant="link" aria-expanded={open} onClick={() => setOpen(!open)}>
      {open ? t("收起原文") : t("展开原文")}
    </Button>}
  </>;
}

function CheckWrite({ write, context, revision, children }: {
  write: Write;
  context: JournalContext;
  revision: number;
  children: (detail: ReturnType<typeof writeDetails>, history?: Decision[]) => ReactNode;
}) {
  const detail = writeDetails(write, context);
  const history = useCatalog<Decision>(detail.historyPath, revision);
  if (!detail.historyPath || history.error || history.revision !== revision) return children(detail);
  return children(writeDetails(write, context, history.data), history.data);
}

export function Journal({ onRetry, onRefresh, onRefreshQuestions, questionRevision = 0, ...context }: JournalContext & {
  onRetry: (write: Write, result: unknown) => void;
  onRefresh?: () => void;
  onRefreshQuestions?: () => void;
  questionRevision?: number;
}) {
  const inFlight = useRef(false);
  const records = useRef<HTMLDivElement>(null);
  const [busy, setBusy] = useState("");
  const [failure, setFailure] = useState("");
  const [receipt, setReceipt] = useState("");
  const [target, setTarget] = useState("");
  const [revision, setRevision] = useState(0);
  const writes = readJournal();

  function refresh() {
    setRevision(n => n + 1);
    onRefresh?.();
  }

  async function retry(write: Write, history?: Decision[]) {
    if (inFlight.current) return;
    const detail = writeDetails(write, context, history);
    setTarget(detail.target);
    setReceipt("");
    const saved = readJournal()?.find(item => item.key === write.key);
    if (detail.blocked || detail.unavailable || !saved || saved.method !== write.method || saved.path !== write.path || saved.skillChecksum !== write.skillChecksum ||
        saved.skillCommit !== write.skillCommit || saved.experienceChannel !== write.experienceChannel ||
        saved.worktreeBranch !== write.worktreeBranch || saved.branchProject !== write.branchProject ||
        JSON.stringify(saved.inspectionTarget) !== JSON.stringify(write.inspectionTarget) ||
        JSON.stringify(saved.worktreeOwner) !== JSON.stringify(write.worktreeOwner) ||
        JSON.stringify(saved.answerOrigin) !== JSON.stringify(write.answerOrigin) ||
        JSON.stringify(saved.body) !== JSON.stringify(write.body)) {
      setFailure(detail.blocked || detail.unavailable || t("原请求已变化，请重新核对本浏览器的暂存记录。"));
      refresh();
      return;
    }
    inFlight.current = true;
    setBusy(write.key);
    setFailure("");
    const read = isLocalDirectRead(write);
    const verifyOnly = read || isTerminalWrite(write);
    const unconfirmed = () => {
      if (!read) return t("尚未确认终端操作，请核对运行记录。");
      return readJournal()?.some(item => JSON.stringify(item) === JSON.stringify(write)) ?
        t("已读回执尚未确认，原记录已保留。") : t("原请求已变化，请重新核对本浏览器的暂存记录。");
    };
    try {
      if (verifyOnly) {
        const result = await checkRemoteWrite(write, new AbortController().signal);
        if (!result) {
          setFailure(unconfirmed());
          return;
        }
        setReceipt(read ? t("已核对私聊已读回执。") : t("已核对终端操作回执。"));
        onRetry(write, result);
        return;
      }
      const confirmReceipt = detail.decision?.relay === "direct_chat" ?
        (result: unknown) => confirmedAnswer(write.path, write.body as AnswerInput, result, detail.decision) : undefined;
      const result = detail.verified ?? await request(write.path, { ...write, confirmReceipt });
      if (detail.verified) dismissWrite(write.key);
      setReceipt(t("已收到{0}请求的回执。", detail.resource));
      onRetry(write, result);
    } catch (error) {
      setFailure(verifyOnly ? unconfirmed() : `${detail.resource} ${detail.action}　${errorText(error)}`);
      if (detail.decision?.relay === "direct_chat" || write.path === branchesPath) onRefreshQuestions?.();
    }
    finally { inFlight.current = false; setBusy(""); }
  }

  return <div ref={records} tabIndex={-1} role="group" aria-label={t("本浏览器的暂存记录")} className="workspace-page ws-stack write-journal">
    <PageHeader className="page-heading" title={<h1><Icon name="journal" size={22} />{t("写入待确认")}</h1>} />
    {(failure || receipt) && <Toast items={[{
      id: "write", variant: failure ? "error" : "success", dismissible: false,
      title: <>{target} {failure || <span>{receipt}</span>}</>,
    }]} onDismiss={() => { setFailure(""); setReceipt(""); }} />}
    {!writes ? <EmptyState size="sm" headingAs="p" className="write-empty" variant="error" title={t("无法读取本浏览器的暂存记录")}
      secondaryAction={{ label: t("重新读取"), onClick: () => {
        records.current?.focus({ preventScroll: true });
        refresh();
      } }} /> : !writes.length ? <EmptyState size="sm" headingAs="p" className="write-empty" announce={false}
        title={t("本浏览器暂无待确认的写入")} description={<small>{t("断线后可在这里核对本浏览器已暂存的请求。")}</small>} /> : <>
      <p className="muted">{t("本浏览器尚未收到系统回执。私聊已读和终端操作只查询结果。其他请求重试时会沿用原内容和请求标识。")}</p>
      <div className="write-list">
        {writes.map(write => <CheckWrite key={write.key} write={write} context={context} revision={revision + questionRevision}>
          {(detail, history) => <article className="write-row" aria-label={`${detail.target} ${detail.resource} ${detail.action}`}>
            <div className="write-body">
              <h2>{detail.target}</h2>
              <p className="write-action">{detail.resource} {detail.action}{detail.version && t(" 版本 {0}", detail.version)}</p>
              {detail.decision && <p>{detail.decision.question.text}</p>}
              {detail.decision?.status === "open" && detail.decision.question.permission && <code>{detail.decision.question.facts}</code>}
              {detail.scope && <p>{detail.scope}</p>}
              {detail.summary && <OriginalText value={detail.summary} />}
              {detail.warning && <p className="write-warning">{detail.warning}</p>}
              {detail.blocked && <p role="status">{detail.blocked}</p>}
              {detail.unavailable && <p role="status">{detail.unavailable}{" "}
                {write.path === branchesPath && <Button type="button" variant="link" onClick={onRefreshQuestions}>{t("重新核对来源")}</Button>}
                {write.path.endsWith("/answer") && <Button type="button" variant="link" onClick={() => {
                  refresh();
                  onRefreshQuestions?.();
                }}>{t("重新读取问题")}</Button>}
              </p>}
              <Disclosure label={t("请求详情")}>
                <code>{write.method} {write.path}</code>
                <code>{t("请求标识　")}{write.key}</code>
                {detail.evidence && <code>{detail.evidence}</code>}
              </Disclosure>
            </div>
            {detail.blocked && !isLocalDirectRead(write) ? <Button type="button" variant="secondary" disabled={!!busy} onClick={() => {
              dismissWrite(write.key);
              setFailure("");
              setReceipt("");
              refresh();
            }}>{t("清除失效记录")}</Button> : <Button type="button" variant={detail.danger ? "destructive" : "secondary"}
              disabled={!!busy || !!detail.unavailable || !!detail.blocked} onClick={() => void retry(write, history)}>
              {busy === write.key ? t("确认中…") : isLocalDirectRead(write) ? t("核对已读回执") :
                isTerminalWrite(write) ? t("核对终端回执") : detail.verified ? t("核对已答回执") : t("重试原请求")}
            </Button>}
          </article>}
        </CheckWrite>)}
      </div>
    </>}
  </div>;
}
