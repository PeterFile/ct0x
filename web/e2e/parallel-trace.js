async (page, openMemberWork) => {
  const button = (root, name) => root.getByRole("button", { name, exact: typeof name === "string" });
  const prompt = "请分别核对工作日和周末样本";
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "项目").click();
  await button(page, "群").click();
  const requests = [];
  page.on("request", r => {
    const path = new URL(r.url()).pathname;
    if (path.includes("/me/agent-runs/")) requests.push([r.method(), path]);
  });
  const peer = await openMemberWork(page, "样本检查");
  const selected = peer.records.find(entry => entry.kind === "turn" && entry.title === prompt && entry.state === "failed");
  if (!selected || requests.length) throw Error("成员历史未找到失败工作或提前读取运行详情");
  await button(peer.panel, /^请分别核对工作日和周末样本 运行失败$/).click();
  const result = peer.result;
  await result.getByText("失败", { exact: true }).waitFor();
  if (requests.length !== 1 || !requests[0][1].endsWith("/" + selected.id) ||
      /内部样本|private-read|执行回执|查看追踪/.test(await result.innerText())) {
    throw Error("失败详情读取了别人的工作或暴露内部信息");
  }
  await page.screenshot({ path: "member.png" });
  await page.setViewportSize({ width: 390, height: 844 });
  if (await result.evaluate(el => el.scrollWidth > el.clientWidth || [...el.querySelectorAll("button")].some(control =>
    control.getBoundingClientRect().right > innerWidth || control.getBoundingClientRect().left < 0))) {
    throw Error("窄屏工作结果溢出");
  }
  const traced = page.waitForResponse(r => r.url().endsWith("/" + selected.id + "/trace") && r.ok());
  await button(result, "定位触发消息").press("Enter");
  const graph = await (await traced).json();
  const failed = graph.runs.find(run => run.id === selected.id);
  const question = graph.links.find(link => link.kind === "question");
  const resumed = graph.runs.find(run => run.id === question?.to_run_id);
  const owner = graph.runs.find(run => run.id === question?.from_run_id);
  if (!failed || failed.state !== "failed" || !owner || !resumed || !question.finished_at ||
      question.state !== "answered" || owner.member_id !== resumed.member_id || owner.member_id === failed.member_id ||
      graph.runs.length !== 3 || new Set(graph.runs.map(row => row.id)).size !== 3) {
    throw Error("并行成员、待答和恢复轮次关系错误");
  }
  const tokens = usage => usage.input + usage.output + usage.cache_read + usage.cache_write;
  const total = graph.stats.usage;
  if (total.aggregates !== 2 || total.calls !== 2 || tokens(total) !== 130 || total.cache_read !== 29 ||
      total.actual_costs !== 1 || total.actual_usd !== 0 || total.estimated_costs !== 1 || total.estimated_usd !== 0.002 ||
      total.unknown_costs !== 2 || graph.stats.failed_runs !== 1 || tokens(failed.stats.usage) !== 40 ||
      failed.stats.usage.cache_read !== 13 || failed.stats.usage.calls !== 2 || tokens(resumed.stats.usage) !== 45) {
    throw Error("并行工作与各轮真实用量、缺报或费用不符");
  }
  const start = Math.min(...graph.runs.map(run => Date.parse(run.created_at)));
  const end = Math.max(...graph.runs.map(run => Date.parse(run.finished_at)));
  if (Math.abs(graph.stats.elapsed_ms - (end - start)) > 1 || [...graph.runs, question].some(event =>
    !(start <= Date.parse(event.created_at) && Date.parse(event.created_at) <= Date.parse(event.finished_at) &&
    Date.parse(event.finished_at) <= end))) throw Error("并行工作和等待区间不符");
  await result.waitFor({ state: "detached" });
  const located = page.getByRole("region", { name: "消息时间线" }).locator('[data-located="true"]');
  await located.getByText(prompt, { exact: true }).waitFor();
  if (!failed.message_id || await located.getAttribute("data-message") !== failed.message_id ||
      requests.length !== 2 || requests.some(([method]) => method !== "GET")) {
    throw Error("未只读核实失败成员的原消息");
  }
  await page.screenshot({ path: "peer-trigger.png" });
  await page.setViewportSize({ width: 1440, height: 900 });
  const coordinator = await openMemberWork(page, "范围核对");
  const turns = coordinator.records.filter(row => row.kind === "turn");
  if (turns.length !== 2 || !turns.some(row => row.id === owner.id) || !turns.some(row => row.id === resumed.id)) {
    throw Error("原负责人未保留待答前和恢复后的两次工作");
  }
  await page.screenshot({ path: "overview.png" });
  return { result: "parallel-trace-e2e passed", runs: graph.runs.length, requests: requests.length };
}
