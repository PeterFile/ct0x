async page => {
  page.setDefaultTimeout(8000);
  const button = (root, name) => root.getByRole("button", { name, exact: typeof name === "string" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "测试").click();
  await button(page, "另一个频道").click();
  await button(page, "工作区设置").click();
  await button(page, "Agent 运行日志").click();
  const list = page.getByRole("region", { name: "运行列表" });
  const requests = [];
  page.on("request", request => {
    if (new URL(request.url()).pathname.endsWith("/trace")) requests.push(request.method());
  });
  const detail = page.waitForResponse(r => /\/me\/agent-runs\/[^/]+$/.test(new URL(r.url()).pathname) && r.ok());
  const traced = page.waitForResponse(r => r.url().endsWith("/trace") && r.ok());
  await button(list, /^已完成/).first().click();
  const run = await (await detail).json();
  await button(page, "查看追踪").click();
  const dialog = page.getByRole("dialog", { name: "追踪" });
  await dialog.waitFor();
  const graph = await (await traced).json();
  const record = graph.runs.find(entry => entry.id === run.id);
  if (record?.member_id !== run.member_id || graph.project_id !== run.project_id || graph.channel_id !== run.channel_id) {
    throw Error("展示轮次与所选成员不符");
  }
  const calls = record.usage_calls;
  const rows = dialog.getByRole("list", { name: "实际步骤" });
  const points = rows.locator('li[data-kind="model"]');
  const parts = dialog.getByRole("button", { name: "用量构成" });
  await parts.click();
  await dialog.locator(".trace-parts").waitFor();
  const metrics = await dialog.locator(".trace-usage dl > div").evaluateAll(items =>
    Object.fromEntries(items.map(item => [item.querySelector("dt").textContent, item.querySelector("dd").textContent])));
  const tokens = calls.reduce((sum, c) => sum + c.input + c.output + c.cache_read + c.cache_write, 0);
  if (tokens !== 2956 || metrics["Token"] !== tokens.toLocaleString("zh-CN") ||
      metrics["模型调用"] !== "4" || metrics["工具调用"] !== "≥ 3" || metrics["工具失败"] !== "≥ 1" || metrics["运行失败"] !== "0" ||
      metrics["缓存读取"] !== "1,258" || metrics["缓存写入"] !== "95" ||
      !["实报 $0.011", "估算 $0.0015", "订阅等价 $0.0063", "未知 1 条"].every(label => metrics["费用"].includes(label))) {
    throw Error("统计与真实调用分量不符 " + JSON.stringify(metrics));
  }
  if (/内部样本|内部编号|invalid\.test/.test(await dialog.innerText())) throw Error("公开步骤出现私有字段");
  await parts.click();
  const marks = await points.locator(".trace-track i").evaluateAll(nodes => nodes.map(node => ({
    left: parseFloat(node.style.left), width: parseFloat(node.style.width),
  })));
  if (marks.length !== calls.length || await points.count() !== 1 || await button(rows, /执行工作/).count() ||
      !await button(rows, /读取文件.*失败/).isVisible() || !await button(rows, /运行命令.*待核对/).isVisible()) {
    throw Error("主要步骤未合并重复记录，或隐藏了异常");
  }
  const start = Date.parse(run.created_at), end = Date.parse(run.receipt.finished_at);
  const work = run.receipt.phases.find(phase => phase.phase === "working");
  const interval = button(rows, /阶段概览/).locator(".trace-track i").first();
  const width = await interval.evaluate(node => parseFloat(node.style.width));
  if (Math.abs(width - 100 * (Date.parse(work.finished_at) - Date.parse(work.started_at)) / (end - start)) > 0.01) {
    throw Error("阶段概览与原始工作区间不一致");
  }
  for (const [i, call] of calls.entries()) {
    if (marks[i].width !== 0 || Math.abs(marks[i].left - 100 * (Date.parse(call.time) - start) / (end - start)) > 0.01) {
      throw Error("模型用量不是对应时刻的观测点");
    }
  }
  const commands = button(rows, /运行命令.*bash.*2 次/);
  const segments = await commands.locator(".trace-track i").evaluateAll(nodes => nodes.map(node => ({
    left: parseFloat(node.style.left), width: parseFloat(node.style.width),
  })));
  if (segments.length !== 2 || segments.some((segment, index) => {
    const tool = run.receipt.tools[index];
    const from = Date.parse(tool.started_at), to = Date.parse(tool.finished_at);
    return Math.abs(segment.left - 100 * (from - start) / (end - start)) > 0.01 ||
      Math.abs(segment.width - 100 * (to - from) / (end - start)) > 0.01;
  })) throw Error("合并命令没有逐条保留真实时间");
  await page.screenshot({ path: "desktop.png" });
  await commands.click();
  if (await button(rows, /运行命令.*bash/).count() !== 3) throw Error("展开后缺少原始命令");
  await commands.click();
  await button(dialog, "全部记录").press("Enter");
  await button(rows, /执行工作/).waitFor();
  if (await points.count() !== calls.length || await button(rows, /运行命令.*bash/).count() !== 2) {
    throw Error("全部记录缺少逐次模型观测或命令");
  }
  await page.screenshot({ path: "records.png" });
  await button(dialog, "主要步骤").click();
  await commands.waitFor();
  await page.keyboard.press("Control+f");
  const search = dialog.getByRole("searchbox", { name: "搜索步骤" });
  await search.fill("demo/swift");
  await button(rows, /demo\/swift/).click();
  const details = dialog.getByLabel("步骤详情");
  if (await points.count() !== 1 || !await details.getByText("记录时间").isVisible() ||
      !await details.getByText("订阅等价 $0.0063").isVisible() || !await details.getByText("55", { exact: true }).isVisible()) {
    throw Error("搜索模型或逐次用量核对失败");
  }
  const legend = dialog.getByRole("group", { name: "原时间线图例" });
  await details.getByText("demo/swift", { exact: true }).waitFor({ state: "detached" });
  const linked = await details.evaluate(element => {
    const title = document.getElementById(element.getAttribute("aria-describedby"));
    return element.previousElementSibling.contains(title) && title?.innerText.includes("demo/swift");
  });
  if (!linked || !await legend.getByText("模型记录点").isVisible() || !await legend.getByText("失败", { exact: true }).isVisible()) {
    throw Error("单次详情与模型名关联不明，或检索后丢失原时间线图例");
  }
  await page.setViewportSize({ width: 390, height: 844 });
  const slider = dialog.getByRole("slider", { name: "回放位置" });
  await slider.press("Home");
  await slider.press("PageUp");
  if (Number(await slider.inputValue()) <= 0 || await dialog.evaluate(el =>
    [el, el.querySelector(".trace-scroll")].some(item => item.scrollWidth > item.clientWidth) ||
    [...el.querySelectorAll("button, select, input")].some(item => item.getBoundingClientRect().right > window.innerWidth))) {
    throw Error("窄屏无法回放或内容越界");
  }
  await page.screenshot({ path: "mobile.png" });
  await button(dialog, "定位错误").click();
  if (!(await page.locator(":focus").innerText()).includes("失败")) throw Error("错误未定位到原始工具");
  await button(dialog, "全部记录").waitFor();
  await page.screenshot({ path: "actions-mobile.png" });
  if (!run.reply || run.reply_message_id !== record.reply_message_id || record.message_id !== run.trigger?.id) {
    throw Error("回复或触发消息无实际来源");
  }
  await button(dialog, "定位成员回复").press("Enter");
  await dialog.waitFor({ state: "detached" });
  if (requests.length !== 1 || requests[0] !== "GET") throw Error("本轮追踪重复读取或写入");
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const located = timeline.locator('[data-located="true"]');
  await located.getByText(run.reply.content, { exact: true }).waitFor();
  if (await located.getAttribute("data-message") !== run.reply.id) throw Error("未回到发出答复的频道");
  await page.screenshot({ path: "reply-mobile.png" });
  const steps = located.getByLabel("回复步骤");
  await button(steps, /查看追踪.*1 个失败/).press("Enter");
  await dialog.getByRole("button", { name: /失败/ }).first().waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "工作区设置").click();
  await button(page, "Agent 运行日志").click();
  await button(list, /^已完成/).first().click();
  await button(page, "定位触发消息").press("Enter");
  await located.getByText(run.trigger.content, { exact: true }).waitFor();
  if (await located.getAttribute("data-message") !== run.trigger.id || requests.some(method => method !== "GET")) {
    throw Error("运行日志未只读定位触发消息");
  }
  await page.screenshot({ path: "trigger-desktop.png" });
  return { result: "model-trace-e2e passed", metrics, marks, requests };
}
