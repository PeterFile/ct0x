async page => {
  const button = (root, name) => root.getByRole("button", { name, exact: typeof name === "string" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "测试").click();
  await button(page, "群").click();
  await button(page, "工作区设置").click();
  await button(page, "Agent 运行日志").click();
  const list = page.getByRole("region", { name: "运行列表" });
  const requests = [];
  page.on("request", r => {
    const path = new URL(r.url()).pathname;
    if (path.includes("/me/agent-runs/")) requests.push([r.method(), path]);
  });
  const traced = page.waitForResponse(r => r.url().endsWith("/trace") && r.ok());
  await button(list, /^已完成/).first().click();
  await button(page, "查看追踪").click();
  const dialog = page.getByRole("dialog", { name: "追踪" });
  const select = dialog.getByRole("combobox", { name: "切换追踪轮次" });
  await select.waitFor();
  await select.selectOption("");
  const graph = await (await traced).json();
  const failed = graph.runs.find(run => run.state === "failed");
  const question = graph.links.find(link => link.kind === "question");
  const resumed = graph.runs.find(run => run.id === question?.to_run_id);
  if (!failed || !resumed || !question.finished_at || graph.runs.length !== 3 ||
      requests.some(([, path]) => path.endsWith("/" + failed.id))) throw Error("未核对实际轮次或提前读取成员详情");
  const rows = dialog.getByRole("list", { name: "实际步骤" });
  const entries = rows.getByRole("listitem");
  const metrics = async () => {
    const reveal = button(dialog, "用量构成");
    if (await reveal.getAttribute("aria-expanded") !== "false") throw Error("切换后仍展开上一范围的分量");
    await reveal.press("Enter");
    await dialog.locator(".trace-parts").waitFor();
    const result = await dialog.locator(".trace-usage dl > div").evaluateAll(items =>
      Object.fromEntries(items.map(el => [el.querySelector("dt").textContent, el.querySelector("dd").textContent])));
    await reveal.click();
    return result;
  };
  const values = await metrics();
  if (await button(dialog, "定位触发消息").count() || await button(dialog, "定位成员回复").count()) {
    throw Error("协作全程显示了单轮消息入口");
  }
  const elapsed = graph.stats.elapsed_ms;
  const amount = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 2 });
  const duration = elapsed > 0 && elapsed < 1000 ? amount.format(elapsed) + " 毫秒" : amount.format(elapsed / 1000) + " 秒";
  if (graph.stats.usage.aggregates !== 2 || graph.stats.usage.calls !== 2 || values["全程耗时"] !== duration ||
      values["Token"] !== "130" || values["输入"] !== "82" || values["输出"] !== "16" ||
      values["缓存读取"] !== "29" || values["缓存写入"] !== "≥ 3" || values["模型调用"] !== "≥ 2" ||
      graph.stats.usage.actual_costs !== 1 || graph.stats.usage.actual_usd !== 0 ||
      !["实报 $0.00", "估算 $0.002", "未知 2 条"].every(label => values["费用"].includes(label)) ||
      (await select.locator("option:checked").innerText()) !== "协作全程 · 已认领 3 轮" || values["成员"] !== "2" || values["失败轮次"] !== String(graph.stats.failed_runs) ||
      await entries.count() !== 4 || /内部样本|private-read/.test(await dialog.innerText())) throw Error("全程统计或公开记录有误 " + JSON.stringify(values));
  const marks = await rows.locator(".trace-track i").evaluateAll(bars => bars.map(bar => ({
    label: bar.closest("button").innerText, from: parseFloat(bar.style.left), width: parseFloat(bar.style.width),
  })));
  const start = Math.min(...graph.runs.map(run => Date.parse(run.created_at)));
  const end = Math.max(...graph.runs.map(run => Date.parse(run.finished_at)));
  for (const event of [...graph.runs, question]) {
    const item = event === question ? marks.find(mark => mark.label.includes("等待回答")) :
      marks.find(mark => mark.label.startsWith(event.member_name) && mark.label.includes("第 " + (graph.runs.indexOf(event) + 1) + " 轮"));
    const from = Date.parse(event.created_at), until = Date.parse(event.finished_at);
    if (!item || Math.abs(item.from - 100 * (from - start) / (end - start)) > 0.01 ||
        Math.abs(item.width - 100 * (until - from) / (end - start)) > 0.01) throw Error("并行区间和等待时长与运行回执不符");
  }
  await page.screenshot({ path: "overview.png" });
  await page.keyboard.press("Control+f");
  const search = dialog.getByRole("searchbox", { name: "搜索步骤" });
  await search.fill("已回答");
  const waiting = button(rows, /等待回答/);
  await waiting.click();
  const actions = dialog.getByLabel("步骤详情").getByRole("button");
  if (await entries.count() !== 1 || await actions.count() !== 2 || !(await actions.last().innerText()).includes("第 3 轮")) {
    throw Error("未定位问答区间和续办轮次");
  }
  await button(dialog, "定位错误").click();
  if (!(await page.locator(":focus").innerText()).includes("样本检查")) throw Error("未定位并行成员的错误");
  await page.setViewportSize({ width: 390, height: 844 });
  const slider = dialog.getByRole("slider", { name: "回放位置" });
  if (Number(await slider.getAttribute("max")) !== elapsed) throw Error("回放范围与真实全程耗时不符");
  await slider.press("Home");
  await slider.press("PageUp");
  if (Number(await slider.inputValue()) <= 0 || await dialog.evaluate(el =>
    el.scrollWidth > el.clientWidth || [...el.querySelectorAll("button, input, select")].some(control =>
      control.getBoundingClientRect().right > window.innerWidth || control.getBoundingClientRect().left < 0))) {
    throw Error("窄屏操作溢出或键盘不能回放");
  }
  await page.screenshot({ path: "mobile.png" });
  await button(dialog.getByLabel("步骤详情"), /样本检查/).press("Enter");
  await button(rows, /样本.csv/).waitFor();
  const member = await metrics();
  if (await select.inputValue() !== failed.id || (await dialog.innerText()).includes("private-read") ||
      member["Token"] !== "40" || member["缓存读取"] !== "13" || member["缓存写入"] !== "3" ||
      member["模型调用"] !== "2" || !member["费用"].includes("实报 $0.00") || member["费用"].includes("未知") || member["运行失败"] !== "1") {
    throw Error("未按对应轮次读取公开回执 " + JSON.stringify(member));
  }
  await search.fill("swift");
  await button(rows, /swift/).click();
  if (await entries.count() !== 1 || !await dialog.getByLabel("步骤详情").getByText("估算 $0.002").isVisible()) {
    throw Error("未核对目标轮次的模型观测点");
  }
  await page.screenshot({ path: "member.png" });
  await button(dialog, "协作全程").click();
  await button(rows, /等待回答/).click();
  await button(dialog.getByLabel("步骤详情"), /第 3 轮/).click();
  await dialog.getByText(/仅有整轮用量/).waitFor();
  const next = await metrics();
  const traces = requests.filter(([, path]) => path.endsWith("/trace"));
  if (next["Token"] !== "45" || next["模型调用"] !== "未知" || await rows.locator('li[data-kind="model"]').count() ||
      traces.length !== 1 || await select.inputValue() !== resumed.id || requests.some(([method]) => method !== "GET")) {
    throw Error("追踪重复读取或接续轮次错误 " + JSON.stringify(next));
  }
  await select.selectOption(failed.id);
  await button(rows, /样本.csv/).waitFor();
  await button(dialog, "定位触发消息").press("Enter");
  await dialog.waitFor({ state: "detached" });
  const located = page.getByRole("region", { name: "消息时间线" }).locator('[data-located="true"]');
  await located.getByText("请分别核对工作日和周末样本", { exact: true }).waitFor();
  if (!failed.message_id || await located.getAttribute("data-message") !== failed.message_id) {
    throw Error("切换成员后未定位该轮实际触发消息");
  }
  await page.screenshot({ path: "peer-trigger.png" });
  return { result: "parallel-trace-e2e passed", values, marks, member, next, traceReads: traces.length, requests: requests.length };
}
