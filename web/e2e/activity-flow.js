async page => {
  page.setDefaultTimeout(8000);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole("button", { name: "测试", exact: true }).click();
  await page.getByRole("button", { name: "群", exact: true }).click();
  const input = page.getByRole("textbox", { name: "消息", exact: true });
  const timeline = page.getByRole("region", { name: "消息时间线" });
  const running = page.getByRole("region", { name: "当前运行" });
  const progress = page.getByRole("region", { name: "回复进度" });
  const developer = progress.getByRole("group", { name: "导出开发", exact: true });
  const stop = developer.getByRole("button", { name: "停止运行", exact: true });
  const prompt = "请检查新版 CSV 的列名。";
  const original = timeline.getByText(prompt, { exact: true });
  const draft = "空文件也要保留表头。";
  const messageY = {};

  async function checkTrace() {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.getByRole("button", { name: "Agent 运行日志" }).click();
    const runs = page.getByRole("region", { name: "运行列表" });
    const response = page.waitForResponse(r => /\/me\/agent-runs\/[^/]+$/.test(new URL(r.url()).pathname) && r.ok());
    await runs.getByRole("button", { name: /^已终止/ }).click();
    const run = await (await response).json();
    const show = page.getByRole("button", { name: "查看追踪" });
    await show.click();
    const dialog = page.getByRole("dialog", { name: "追踪" });
    await dialog.waitFor();
    const button = name => dialog.getByRole("button", { name });
    const text = await dialog.innerText();
    const receipt = run.receipt;
    if (text.includes("private-") || text.includes("表头一致") || text.includes("排查失败原因")) {
      throw new Error("追踪显示了内部标识或废弃回复");
    }
    const values = await dialog.locator("dl > div").evaluateAll(items =>
      Object.fromEntries(items.map(el => [el.querySelector("dt").textContent, el.querySelector("dd").textContent])));
    if (values["Token"] !== (receipt.usage.input_tokens + receipt.usage.output_tokens).toLocaleString("zh-CN") ||
        values["缓存读取"] !== String(receipt.usage.cache_read_tokens) || values["缓存写入"] !== String(receipt.accounting.cache_write_tokens) ||
        values["工具调用"] !== String(receipt.tools.length) || values["失败步骤"] !== "1" || values["费用"] !== "估算 $" + receipt.accounting.cost.amount) {
      throw new Error("追踪统计与原始回执不一致");
    }
    const sample = receipt.tools[0];
    const seconds = (Date.parse(sample.finished_at) - Date.parse(sample.started_at)) / 1000;
    const duration = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 2 }).format(seconds < 1 ? seconds * 1000 : seconds);
    if (!(await button(/^读取样例/).innerText()).includes(duration + (seconds < 1 ? " 毫秒" : " 秒"))) {
      throw new Error("实际耗时包含了等待时间");
    }
    async function checkWidth() {
      if (await dialog.evaluate(el => {
        const slider = el.querySelector('input[type="range"]');
        const width = slider.getBoundingClientRect().width;
        return width < 48 || el.scrollWidth > el.clientWidth || [slider, ...el.querySelectorAll("button, select")].some(node => {
          const rect = node.getBoundingClientRect();
          return rect.left < 0 || rect.right > window.innerWidth;
        });
      })) throw new Error("追踪控件横向溢出或时间轴无法操作");
    }
    await checkWidth();
    await page.screenshot({ path: "desktop/trace.png" });
    await page.keyboard.press("Control+f");
    const search = dialog.getByRole("searchbox", { name: "搜索步骤" });
    if (!await search.evaluate(el => el === document.activeElement)) throw new Error("未聚焦步骤搜索");
    await search.fill("旧版表头");
    const rows = dialog.getByRole("list", { name: "实际步骤" });
    if (await rows.getByRole("listitem").count() !== 1) throw new Error("没有按文件名过滤步骤");
    await button("最慢步骤").click();
    if (!(await page.locator(":focus").innerText()).includes("最慢")) throw new Error("没有定位到最慢步骤");
    await button("定位错误").click();
    const failed = button(/运行测试/);
    if (!await failed.evaluate(el => el === document.activeElement) ||
        !(await failed.innerText()).includes("耗时未知") || !await dialog.getByText("结束时间").isVisible()) {
      throw new Error("未按真实失败记录定位，或错误推测了工具耗时");
    }
    await page.setViewportSize({ width: 390, height: 844 });
    await dialog.getByRole("combobox", { name: "回放速度" }).selectOption("2");
    const slider = dialog.getByRole("slider", { name: "回放位置" });
    await button("回到起点").click();
    await button("回放").click();
    await page.waitForFunction(() => Number(document.querySelector('input[aria-label="回放位置"]').value) > 0);
    await button("暂停").click();
    await slider.press("Home");
    await slider.press("PageUp");
    if (Number(await slider.inputValue()) <= 0) throw new Error("键盘无法定位回放位置");
    await checkWidth();
    await page.screenshot({ path: "mobile/trace.png" });
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "detached" });
    await show.waitFor();
    await page.getByRole("button", { name: "聊天", exact: true }).click();
    await input.waitFor();
    if (await input.inputValue() !== draft) throw new Error("从追踪返回后草稿丢失");
    return { metrics: values, phases: receipt.phases.length, toolDurationMs: seconds * 1000 };
  }

  async function fixture(action) {
    const status = await page.evaluate(async action => (await fetch("/__fixture/" + action, { method: "POST" })).status, action);
    if (status !== 204) throw new Error(`夹具操作 ${action} 返回 ${status}`);
  }

  async function capture(stage, ordered, status) {
    messageY[stage] = {};
    for (const [view, width, height] of [["desktop", 1440, 900], ["mobile", 390, 844]]) {
      await page.setViewportSize({ width, height });
      await input.waitFor();
      if (status) await developer.getByText(status, { exact: true }).waitFor();
      const controls = await progress.allInnerTexts();
      if (status) {
        if ((await timeline.innerText()).includes(status)) throw new Error(`${stage} 回复进度重复占据了消息行`);
        if (controls.length !== 1 || controls[0].split(status).length !== 2) throw new Error(`${stage} 回复进度缺失或重复`);
      }
      const text = status === "正在思考" ? controls[0] : await running.innerText();
      let previous = -1;
      for (const item of ordered) {
        const index = text.indexOf(item);
        if (index <= previous || text.lastIndexOf(item) !== index) throw new Error(`${stage} 缺失、重复或乱序：${item}\n${text}`);
        previous = index;
      }
      if (text.includes("private-") || controls.some(line => line.includes("private-"))) throw new Error("运行中显示了内部工具标识");
      if (await original.count() !== 1) throw new Error(`${stage} 原消息缺失或重复`);
      if (!(await input.isEditable()) || await input.inputValue() !== draft) throw new Error(`${stage} 输入框不可用或草稿丢失`);
      if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error(`${stage} 页面横向溢出`);
      messageY[stage][view] = (await original.boundingBox()).y;
      await page.screenshot({ path: `${view}/${stage}.png` });
    }
  }

  async function advance(stage, expected, ordered, status) {
    await fixture("advance");
    await running.getByText(expected, { exact: true }).waitFor();
    await capture(stage, ordered, status);
  }

  await input.fill(prompt);
  await input.press("Enter");
  await original.waitFor();
  await developer.getByText("导出开发", { exact: true }).waitFor();
  await developer.getByText("正在思考", { exact: true }).waitFor();
  if (await running.count() || !await stop.isEnabled()) throw new Error("思考期间出现独立消息或无法停止");
  const avatar = developer.getByRole("img", { name: "导出开发 · 正在思考" });
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await avatar.waitFor();
  const isMoving = () => avatar.evaluate(node => node.getAnimations({ subtree: true }).length > 0);
  if (!await isMoving()) throw new Error("思考头像未播放");
  await page.emulateMedia({ reducedMotion: "reduce" });
  if (await isMoving()) throw new Error("减少动效时仍播放头像动画");
  await page.emulateMedia({ reducedMotion: null });
  await page.getByRole("button", { name: "成员", exact: true }).click();
  const panel = page.getByRole("complementary", { name: "频道详情" });
  const face = panel.getByRole("button", { name: /^成员头像 导出开发/ });
  await face.hover();
  if (!await face.evaluate(node => getComputedStyle(node, "::after").content.includes("正在思考"))) throw new Error("悬停未显示当前动作");
  await page.screenshot({ path: "desktop/avatar-thinking.png" });
  await face.press("Enter");
  const menu = page.getByRole("menu", { name: /^导出开发/ });
  await menu.getByText("正在思考", { exact: true }).waitFor();
  await menu.getByRole("group", { name: "当前运行" }).getByText(prompt, { exact: true }).waitFor();
  await menu.getByRole("menuitem", { name: "用量 · " + prompt }).waitFor();
  await page.screenshot({ path: "desktop/member-work.png" });
  await page.keyboard.press("Escape");
  await input.hover();
  if (!await face.evaluate(node => node === document.activeElement && getComputedStyle(node, "::after").content.includes("正在思考"))) {
    throw new Error("键盘聚焦头像时未显示当前动作");
  }
  await panel.getByRole("button", { name: "关闭详情" }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  await avatar.click();
  await menu.getByText(prompt, { exact: true }).waitFor();
  const bounds = await menu.boundingBox();
  if (!bounds || bounds.x < 0 || bounds.x + bounds.width > 390 || bounds.y < 0 || bounds.y + bounds.height > 844) {
    throw new Error("窄屏成员面板超出可视范围");
  }
  await page.screenshot({ path: "mobile/member-work.png" });
  await menu.getByRole("menuitem", { name: "关闭成员资料" }).click();
  await input.fill(draft);
  await capture("01-thinking", ["导出开发", "正在思考"], "正在思考");
  await advance("02-first-character", "我", ["导出开发", "我"], "正在回复");
  await running.getByRole("img", { name: "导出开发 · 正在回复" }).waitFor();
  const introduction = "我先核对表头。";
  await advance("03-first-sentence", introduction, [introduction]);

  const sample = [introduction, "读取样例", "导出样例.csv"];
  await advance("04-tool-pending", "等待执行", [...sample, "等待执行"]);
  await advance("05-tool-running", "进行中", [...sample, "进行中"]);
  await developer.getByRole("img", { name: /正在执行 · 读取样例/ }).waitFor();
  await advance("06-tool-succeeded", "已完成", [...sample, "已完成"]);
  const group = "已完成 2 项";
  const summary = running.locator("summary").filter({ hasText: group });
  await advance("07-tools-grouped", group, [introduction, group]);
  const headers = running.getByText("旧版表头.csv", { exact: true });
  if (await headers.isVisible()) throw new Error("连续成功的工具未折叠");
  await summary.press("Enter");
  await headers.waitFor();
  await capture("08-tools-expanded", [...sample, "核对列名", "旧版表头.csv"]);
  await summary.press("Enter");
  await headers.waitFor({ state: "hidden" });

  const tools = [introduction, group, "1 项失败", "运行测试", "go test ./..."];
  await advance("09-tool-failed", "失败", tools);
  const lint = "npm run check.projects.experimental.column.integration.samples.export.layout";
  await advance("09a-tool-running", "进行中", [...tools, "运行命令", lint, "进行中"]);
  const steps = running.getByRole("group", { name: "工具进度" });
  if (await steps.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("窄屏工具进度横向溢出");
  await steps.getByText("失败", { exact: true }).waitFor();
  const finished = ["已完成 3 项", "1 项失败", "运行测试", "go test ./..."];
  await advance("09b-tool-completed", "已完成 3 项", finished);
  const continued = [...finished, "表头一致，测试未通过。"];
  await advance("10-continued", "表头一致，测试未通过。", continued);
  await fixture("disconnect-events");
  const offline = page.getByText("连接中断，正在重连", { exact: true });
  await offline.waitFor();
  await developer.getByRole("img", { name: /连接中断，当前动作未知/ }).waitFor();
  if (await stop.isEnabled()) throw new Error("断线时仍可停止运行");
  await capture("11-disconnected", continued);
  await fixture("advance");
  const reconnected = page.waitForResponse(response => {
    const url = new URL(response.url());
    return url.pathname === "/api/v1/events" && url.searchParams.get("after") && response.status() === 200;
  });
  await fixture("reconnect-events");
  await reconnected;
  await offline.waitFor({ state: "hidden" });
  const extra = "我会排查失败原因。";
  await running.getByText(extra).waitFor();
  await running.getByText("失败", { exact: true }).waitFor();
  await capture("12-reconnected", [...continued, extra]);

  const cancellation = page.waitForResponse("**/attempts/*/cancel");
  await stop.click();
  const answer = await cancellation;
  if (answer.status() !== 202 || (await answer.json()).state !== "cancel_requested") throw new Error("停止请求未确认");
  const pending = developer.getByText("等待停止回执", { exact: true });
  await pending.waitFor();
  await developer.getByRole("img", { name: /等待停止回执/ }).waitFor();
  if (await page.getByText(/已停止/).count()) throw new Error("终态回执前已显示停止");
  await capture("13-waiting-receipt", [...continued, extra], "等待停止回执");
  const stopped = "已停止，未完成的回复未发送";
  await advance("14-stopped", stopped, ["1 项失败", "运行测试", "go test ./...", stopped]);
  for (const text of [introduction, "表头一致，测试未通过。", extra]) {
    if (await timeline.getByText(text).count()) throw new Error("停止后仍显示临时文字");
  }
  if (await pending.isVisible() || await stop.isVisible()) throw new Error("停止后仍显示等待回执或停止操作");
  const trace = await checkTrace();
  async function ask(question, answer) {
    await input.fill(question);
    await input.press("Enter");
    const published = timeline.locator("[data-message]").filter({ hasText: answer });
    await published.waitFor();
    return published;
  }
  const success = await ask("请读取列名", "已读取列名。");
  const completed = success.getByText("已完成 1 个步骤", { exact: true });
  const read = success.getByText("读取列名", { exact: true });
  await completed.waitFor();
  if (await read.isVisible()) throw new Error("单步成功后仍展开");
  await completed.press("Enter");
  await read.waitFor();
  await page.screenshot({ path: "mobile/15-published-steps.png" });
  await completed.press("Enter");
  await read.waitFor({ state: "hidden" });
  const failed = await ask("请检查列名", "检查未通过。");
  const plain = await ask("先讨论", "可以继续讨论。");
  async function checkPublishedSteps() {
    await failed.getByText("检查列名", { exact: true }).waitFor();
    await failed.getByText("结果待核对", { exact: true }).waitFor();
    await plain.waitFor();
    await completed.waitFor();
    if (await plain.getByLabel("回复步骤").count() || await read.isVisible()) throw new Error("空步骤占位或成功步骤未收起");
    if (await timeline.getByText("检查列名", { exact: true }).count() !== 1) throw new Error("失败步骤重复");
    if ((await timeline.innerText()).includes("private-")) throw new Error("公开步骤泄漏了内部调用标识");
    if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error("回复步骤横向溢出");
  }
  await checkPublishedSteps();
  await page.reload();
  await checkPublishedSteps();
  await page.screenshot({ path: "mobile/16-reloaded-steps.png" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await completed.press("Enter");
  await read.waitFor();
  await page.screenshot({ path: "desktop/16-reloaded-steps.png" });
  const showReplyTrace = success.getByRole("button", { name: "查看追踪" });
  await showReplyTrace.press("Enter");
  const detail = page.getByRole("dialog", { name: "追踪" });
  await detail.getByText("导出开发", { exact: true }).waitFor();
  await detail.getByRole("button", { name: /读取列名.*列名.csv/ }).waitFor();
  if ((await detail.innerText()).match(/检查列名|比较样本|读取样例|private-/)) throw new Error("追踪显示了其它轮次或内部数据");
  await page.screenshot({ path: "desktop/17-reply-trace.png" });
  await page.keyboard.press("Escape");
  await detail.waitFor({ state: "detached" });
  if (!await showReplyTrace.evaluate(el => el === document.activeElement)) throw new Error("关闭追踪后焦点未返回回复");
  await page.setViewportSize({ width: 390, height: 844 });
  await failed.getByRole("button", { name: "查看追踪" }).click();
  await detail.getByRole("button", { name: /检查列名.*失败/ }).waitFor();
  await detail.getByRole("button", { name: /比较样本.*待核对/ }).waitFor();
  await page.screenshot({ path: "mobile/17-reply-trace.png" });
  await detail.getByRole("button", { name: "关闭追踪" }).click();
  await detail.waitFor({ state: "detached" });
  return { result: "activity-flow-e2e passed", messageY, trace };
}
