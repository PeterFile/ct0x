async (page, openMemberWork) => {
  page.setDefaultTimeout(8000);
  const button = (root, name) => root.getByRole("button", { name, exact: typeof name === "string" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "项目").click();
  await button(page, "另一个频道").click();
  await page.getByRole("heading", { name: "另一个频道", exact: true }).waitFor();
  await button(page, "群").click();
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const answer = timeline.getByRole("article").filter({ hasText: "样本已核对。" });
  const requests = [];
  page.on("request", request => {
    if (new URL(request.url()).pathname.endsWith("/trace")) requests.push(request.method());
  });
  const detail = page.waitForResponse(r => /\/me\/agent-runs\/[^/]+$/.test(new URL(r.url()).pathname) && r.ok());
  const traced = page.waitForResponse(r => r.url().endsWith("/trace") && r.ok());
  await button(answer, /查看追踪.*1 个失败/).press("Enter");
  const run = await (await detail).json();
  const dialog = page.getByRole("dialog", { name: "追踪" });
  await dialog.waitFor();
  if (await page.locator("dialog:modal").count() !== 1) throw Error("追踪叠加了模态窗口");
  const graph = await (await traced).json();
  const record = graph.runs.find(entry => entry.id === run.id);
  if (record?.member_id !== run.member_id || graph.project_id !== run.project_id || graph.channel_id !== run.channel_id) {
    throw Error("展示轮次与所选成员不符");
  }
  const calls = record.usage_calls;
  const rows = dialog.getByRole("list", { name: "实际步骤" });
  const entries = rows.getByRole("listitem");
  for (const removed of ["用量构成", "阶段概览", "主要步骤", "全部记录", "最慢步骤", "定位错误", "下一处错误", "首条记录前", "执行工作"]) {
    if (await dialog.getByText(removed, { exact: true }).count()) throw Error("不应显示已移除的界面元素：" + removed);
  }
  const metrics = await dialog.locator(".trace-metrics > div").evaluateAll(items =>
    Object.fromEntries(items.map(item => [item.querySelector("dt").textContent, item.querySelector("dd").textContent])));
  const tokens = calls.reduce((sum, c) => sum + c.input + c.output + c.cache_read + c.cache_write, 0);
  if (tokens !== 2956 || metrics["Token"] !== "2.96K" ||
      metrics["模型调用"] !== "4" || metrics["工具调用"] !== "≥ 3" || metrics["失败"] !== "≥ 1" ||
      metrics["缓存读取"] !== "1.26K" ||
      !["实报 $0.011", "估算 $0.0015", "订阅等价 $0.0063", "未知 1 条"].every(label => metrics["费用"].includes(label))) {
    throw Error("统计与真实调用分量不符 " + JSON.stringify(metrics));
  }
  const total = dialog.getByText("2.96K", { exact: true });
  const full = page.getByRole("tooltip").filter({ hasText: tokens.toLocaleString("zh-CN") + " Token" });
  await total.hover();
  await full.waitFor();
  await page.keyboard.press("Escape");
  await full.waitFor({ state: "detached" });
  await total.focus();
  await full.waitFor();
  await page.keyboard.press("Escape");
  if (await total.getAttribute("aria-description") !== "2,956 Token" ||
      await dialog.getByText("1.26K", { exact: true }).getAttribute("aria-description") !== "1,258 Token") {
    throw Error("读屏用量和缓存量与原始回执不一致");
  }
  if (/内部样本|内部编号|invalid\.test|模型调用 1/.test(await dialog.innerText())) throw Error("公开步骤出现私有字段或模型点行");
  if (await rows.locator('li[data-kind="model"]').count() !== 0 || await entries.count() !== 4) {
    throw Error("应平铺展示 4 条实际工具步骤且不生成模型点行");
  }
  const failedRow = rows.locator('li[data-failed="true"]');
  if (!await failedRow.filter({ hasText: /读取文件.*失败/ }).isVisible() ||
      !await failedRow.locator(".trace-track i svg").count() ||
      !await entries.filter({ hasText: /运行命令.*待核对/ }).isVisible()) {
    throw Error("缺少失败或待核对步骤标记");
  }
  const start = Date.parse(run.created_at), end = Date.parse(run.receipt.finished_at);
  const commandBars = await rows.locator('li[data-kind="tool"]:not([data-failed="true"]) .trace-track i').evaluateAll(nodes => nodes.map(node => ({
    left: parseFloat(node.style.left), width: parseFloat(node.style.width),
  })));
  if (commandBars.length !== 2 || commandBars.some((segment, index) => {
    const tool = run.receipt.tools[index];
    const from = Date.parse(tool.started_at), to = Date.parse(tool.finished_at);
    return Math.abs(segment.left - 100 * (from - start) / (end - start)) > 0.01 ||
      Math.abs(segment.width - 100 * (to - from) / (end - start)) > 0.01;
  })) throw Error("工具时间条与真实起止时间不符");
  await page.screenshot({ path: "desktop.png" });
  const parent = button(rows, /表格分析/);
  await parent.click();
  if (await entries.count() !== 0) throw Error("成员汇总行未能折叠子步骤");
  await parent.click();
  if (await entries.count() !== 4) throw Error("成员汇总行未能展开子步骤");
  await entries.first().locator(".trace-row").click();
  if (await dialog.getByLabel("步骤详情").count()) throw Error("普通步骤不应展开详情表");
  await page.keyboard.press("Control+f");
  const search = dialog.getByRole("searchbox", { name: "搜索步骤" });
  await search.fill("读取文件");
  if (await entries.count() !== 1) throw Error("搜索步骤筛选结果有误");
  const legend = dialog.getByRole("group", { name: "原时间线图例" });
  if (!await legend.getByText("调用工具").isVisible() || !await legend.getByText("失败", { exact: true }).isVisible() ||
      await legend.getByText("模型记录点").count()) {
    throw Error("检索后原时间线图例不正确");
  }
  await button(dialog, "清空步骤搜索").click();
  await page.setViewportSize({ width: 390, height: 844 });
  const slider = dialog.getByRole("slider", { name: "回放位置" });
  const speed = dialog.getByRole("combobox", { name: "回放速度" });
  await speed.selectOption("1");
  await button(dialog, "从头重放").click();
  await page.waitForFunction(() => Number(document.querySelector('input[aria-label="回放位置"]').value) > 0);
  await button(dialog, "暂停").click();
  await button(dialog, "继续").waitFor();
  await button(dialog, "结束重放").click();
  if (await button(dialog, "结束重放").count()) throw Error("结束后仍在重放");
  if (await page.evaluate(() => CSS.supports("appearance", "base-select"))) {
    await speed.click();
    await page.keyboard.press("End");
    await page.keyboard.press("Enter");
    if (await speed.inputValue() !== "10" || !await speed.evaluate(el => el === document.activeElement)) {
      throw Error("窄屏回放调速丢失选择或焦点");
    }
  }
  await slider.press("Home");
  if (await entries.count() !== 0) throw Error("回放起点应从空步骤列表开始");
  await slider.press("PageUp");
  if (Number(await slider.inputValue()) <= 0 || await dialog.evaluate(el =>
    [el, el.querySelector(".trace-scroll")].some(item => item.scrollWidth > item.clientWidth) ||
    [...el.querySelectorAll("button, select, input")].some(item => item.getBoundingClientRect().right > window.innerWidth))) {
    throw Error("窄屏无法回放或内容越界");
  }
  if (!await dialog.getByText("回放中", { exact: true }).isVisible() ||
      !await rows.locator(".trace-track").first().evaluate(track => {
        const cursor = getComputedStyle(track, "::before");
        const grid = getComputedStyle(track, "::after");
        return parseFloat(cursor.width) > 0 && parseFloat(cursor.left) > 0 &&
          parseFloat(cursor.left) < track.clientWidth && grid.boxShadow !== "none";
      })) throw Error("回放位置或时间刻度不可见");
  await page.screenshot({ path: "mobile.png" });
  await button(dialog, "结束重放").click();
  if (await entries.count() !== 4) throw Error("结束重放后未恢复全部步骤");
  if (!run.reply || run.reply_message_id !== record.reply_message_id || record.message_id !== run.trigger?.id) {
    throw Error("回复或触发消息无实际来源");
  }
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  if (requests.length !== 1 || requests[0] !== "GET") throw Error("本轮追踪重复读取或写入");
  async function locate(label) {
    const { panel, records, result } = await openMemberWork(page, "表格分析");
    if (!records.some(row => row.kind === "turn" && row.id === run.id && row.title === run.trigger.content)) {
      throw Error("成员工作记录不包含原始轮次");
    }
    await button(panel, /^核对这份样本 已完成$/).press("Enter");
    await result.getByText(run.reply.content, { exact: true }).waitFor();
    await button(result, label).press("Enter");
    await result.waitFor({ state: "detached" });
  }
  await locate("定位成员回复");
  const located = timeline.locator('[data-located="true"]');
  await located.getByText(run.reply.content, { exact: true }).waitFor();
  if (await located.getAttribute("data-message") !== run.reply.id) throw Error("未回到发出答复的频道");
  await page.screenshot({ path: "reply-mobile.png" });
  const steps = located.getByLabel("回复步骤");
  await button(steps, /查看追踪.*1 个失败/).press("Enter");
  await dialog.locator('li[data-failed="true"]').first().waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await locate("定位触发消息");
  await located.getByText(run.trigger.content, { exact: true }).waitFor();
  if (await located.getAttribute("data-message") !== run.trigger.id || requests.some(method => method !== "GET")) {
    throw Error("工作结果未只读定位触发消息");
  }
  await page.screenshot({ path: "trigger-desktop.png" });
  return { result: "model-trace-e2e passed", metrics, commandBars, requests };
}
