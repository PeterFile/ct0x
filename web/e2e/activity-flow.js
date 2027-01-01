async (page, checkAvatarFrames) => {
  page.setDefaultTimeout(8000);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole("button", { name: "项目", exact: true }).click();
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

  async function checkStoppedWork(expected) {
    await page.setViewportSize({ width: 1440, height: 900 });
    await running.getByText("运行测试", { exact: true }).click();
    const show = running.getByRole("button", { name: "查看工作结果" });
    const response = page.waitForResponse(r => new URL(r.url()).pathname.endsWith("/me/agent-runs/" + expected) && r.ok());
    await show.press("Enter");
    const result = page.getByRole("dialog", { name: "工作结果", exact: true });
    await result.getByText("已终止", { exact: true }).waitFor();
    const run = await (await response).json();
    const receipt = run.receipt;
    if (run.id !== expected || run.trigger?.content !== prompt || run.state !== "aborted" ||
        receipt.state !== "aborted" || run.reply || run.reply_message_id || !run.cancel_requested_at) {
      throw Error("已停止的工作与原请求或终态回执不符");
    }
    const text = await result.innerText();
    if (/private-|表头一致|排查失败原因|运行测试|执行回执|查看追踪|取消运行/.test(text) || text.includes(run.id)) {
      throw Error("工作结果显示内部记录、不能执行的操作或废弃回复");
    }
    if (receipt.tools.length !== 4 || receipt.tools.filter(tool => tool.state === "failed").length !== 1 ||
        receipt.usage.input_tokens + receipt.usage.output_tokens !== 1072 || receipt.usage.cache_read_tokens !== 256 ||
        receipt.accounting.cost.amount !== "0.003") throw Error("取消后原始工作量或步骤丢失");
    const sample = receipt.tools[0];
    const toolDurationMs = Date.parse(sample.finished_at) - Date.parse(sample.started_at);
    if (!(toolDurationMs >= 0) || !receipt.phases.length) throw Error("原工作耗时或阶段未保留");
    for (const [view, width, height] of [["desktop", 1440, 900], ["mobile", 390, 844]]) {
      await page.setViewportSize({ width, height });
      if (await result.evaluate(el => el.scrollWidth > el.clientWidth || el.getBoundingClientRect().width > innerWidth)) {
        throw Error("工作结果横向溢出");
      }
      await page.screenshot({ path: view + "/stopped-work.png" });
    }
    await page.keyboard.press("Escape");
    await result.waitFor({ state: "detached" });
    if (!await show.evaluate(node => node === document.activeElement) || await input.inputValue() !== draft) {
      throw Error("关闭工作结果后焦点或草稿丢失");
    }
    return { phases: receipt.phases.length, toolDurationMs };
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
    await running.getByText(expected).waitFor();
    await capture(stage, ordered, status);
  }

  await input.fill(prompt);
  await input.press("Enter");
  await original.waitFor();
  await developer.getByText("导出开发", { exact: true }).waitFor();
  await developer.getByText("正在思考", { exact: true }).waitFor();
  if (await running.count() || !await stop.isEnabled()) throw new Error("思考期间出现独立消息或无法停止");
  const avatar = developer.getByRole("img", { name: "导出开发 正在思考" });
  await checkAvatarFrames(page, avatar, { mood: "thinking" });
  const memberButton = page.getByRole("button", { name: /^频道成员/ });
  const members = page.getByRole("dialog", { name: "频道成员", exact: true });
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await memberButton.hover();
  await memberButton.locator('.avatar-art[data-mood="thinking"] > svg').waitFor();
  await avatar.locator('.avatar-art[data-mood="thinking"] > .avatar-figure').waitFor();
  await memberButton.click();
  const panel = page.getByRole("complementary", { name: "频道详情" });
  const face = members.getByRole("button", { name: /^成员头像 导出开发/ });
  await face.hover();
  const hint = members.getByRole("button", { name: /^成员头像 导出开发/, description: /正在思考/ });
  await hint.waitFor();
  await face.locator('.avatar-art[data-mood="thinking"] > svg').waitFor();
  await avatar.locator('.avatar-art[data-mood="thinking"] > .avatar-figure').waitFor();
  await page.screenshot({ path: "desktop/avatar-thinking.png" });
  await face.press("Enter");
  const menu = page.getByRole("menu", { name: /^导出开发/ });
  await menu.getByText("正在思考", { exact: true }).waitFor();
  await menu.locator('.avatar-art[data-mood="thinking"] > svg').waitFor();
  await face.locator('.avatar-art[data-mood="thinking"] > .avatar-figure').waitFor();
  await avatar.locator('.avatar-art[data-mood="thinking"] > .avatar-figure').waitFor();
  await page.emulateMedia({ reducedMotion: null });
  if (await menu.getByRole("group", { name: "历史记录" }).count()) throw new Error("资料卡不应内联展示历史记录");
  await page.screenshot({ path: "desktop/member-work.png" });
  await menu.getByRole("menuitem", { name: "Agent 设置" }).click();
  const editor = page.getByRole("dialog", { name: "编辑成员" });
  await editor.getByRole("button", { name: /选择 Agent/ }).waitFor();
  if (await editor.getByLabel("名称").inputValue() !== "导出开发") throw Error("资料卡打开了其他成员的设置");
  await page.screenshot({ path: "desktop/agent-settings.png" });
  await page.keyboard.press("Escape");
  await editor.waitFor({ state: "hidden" });
  await members.getByRole("button", { name: "设置 导出开发 的 Agent" }).click();
  await editor.waitFor();
  await editor.getByRole("button", { name: "关闭", exact: true }).click();
  await face.click();
  await menu.waitFor();
  await page.keyboard.press("Escape");
  if (!await face.evaluate(node => node === document.activeElement)) throw new Error("关闭资料卡没有恢复头像焦点");
  await input.hover();
  await face.press("Tab");
  await page.keyboard.press("Shift+Tab");
  await hint.waitFor();
  if (!await face.evaluate(node => node === document.activeElement)) throw Error("键盘焦点未返回成员头像");
  await face.click();
  await menu.getByRole("menuitem", { name: "更多操作" }).click();
  await page.getByRole("menu", { name: /^导出开发.*的更多操作$/ }).getByRole("menuitem", { name: "成员工作记录" }).click();
  await panel.getByRole("group", { name: "当前运行" }).getByText(prompt, { exact: true }).waitFor();
  await panel.getByRole("button", { name: "查看成员用量" }).waitFor();
  await panel.getByRole("button", { name: "关闭详情" }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  await avatar.click();
  await menu.getByText("正在思考", { exact: true }).waitFor();
  const bounds = await menu.boundingBox();
  if (!bounds || bounds.x < 0 || bounds.x + bounds.width > 390 || bounds.y < 0 || bounds.y + bounds.height > 844) {
    throw new Error("窄屏成员面板超出可视范围");
  }
  await page.screenshot({ path: "mobile/member-work.png" });
  await menu.getByRole("menuitem", { name: "关闭成员资料" }).click();
  await input.fill(draft);
  await capture("01-thinking", ["导出开发", "正在思考"], "正在思考");
  await advance("02-first-character", "我", ["导出开发", "我"], "正在回复");
  await running.getByRole("img", { name: "导出开发 正在回复" }).waitFor();
  const introduction = "我先核对表头。";
  await advance("03-first-sentence", introduction, [introduction]);

  const step = developer.getByRole("button", { name: /导出开发的实时步骤/ });
  const dialog = page.getByRole("dialog", { name: "导出开发的实时步骤" });
  const steps = dialog.getByRole("group", { name: "工具进度" });
  async function advanceStep(stage, action, target, state) {
    await fixture("advance");
    await step.getByText(target, { exact: true }).waitFor();
    await step.getByText(state, { exact: true }).waitFor();
    if (!(await step.innerText()).includes(action) || await running.getByText(target, { exact: true }).count() ||
        await timeline.getByRole("group", { name: "工具进度" }).count()) throw new Error(stage + " 当前步骤缺失或占用了消息行");
    await capture(stage, [introduction], state);
    if (await progress.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("窄屏回复进度横向溢出");
    const stopBox = await stop.boundingBox(), stepBox = await step.boundingBox();
    if (stopBox.height > 40 || stopBox.x < stepBox.x + stepBox.width) throw new Error("窄屏步骤挤压了停止按钮");
  }
  await advanceStep("04-tool-pending", "读取样例", "导出样例.csv", "等待执行");
  const waiting = developer.getByRole("img", { name: "导出开发 等待执行" });
  await checkAvatarFrames(page, waiting, { mood: "waiting" });
  await advanceStep("05-tool-running", "读取样例", "导出样例.csv", "进行中");
  await developer.getByRole("img", { name: /正在执行 读取样例/ }).waitFor();
  await page.setViewportSize({ width: 1440, height: 900 });
  await memberButton.click();
  const memberStep = members.getByRole("button", { name: /导出开发的实时步骤/ });
  await memberStep.getByText("进行中", { exact: true }).waitFor();
  await memberStep.getByText("导出样例.csv", { exact: true }).waitFor({ state: "hidden" });
  if (await memberStep.getAttribute("aria-label") !== await step.getAttribute("aria-label") ||
    !/读取样例.*进行中/s.test(await memberStep.innerText()) || !await step.getByText("导出样例.csv", { exact: true }).isVisible()) {
    throw new Error("同一轮应由底部展示完整目标，名单保留动作、状态和等同的可访问说明");
  }
  if (await running.locator(".active-avatar .avatar-art[data-mood]").count() ||
    !await developer.locator(".active-avatar .avatar-art[data-mood]").count()) throw new Error("相同轮次的动作应只在进度头像上显示");
  await page.screenshot({ path: "desktop/member-step.png" });
  await memberStep.press("Enter");
  await steps.getByText("导出样例.csv", { exact: true }).waitFor();
  await steps.getByText("进行中", { exact: true }).waitFor();
  await fixture("advance");
  await steps.getByText("已完成", { exact: true }).waitFor();
  await page.screenshot({ path: "desktop/member-live-dialog.png" });
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  if (!await memberStep.evaluate(el => el === document.activeElement)) throw new Error("未返回成员实时步骤入口");
  await members.getByRole("button", { name: "关闭成员列表" }).click();
  await capture("06-tool-succeeded", [introduction], "已完成");
  await advanceStep("07-tools-grouped", "核对列名", "旧版表头.csv", "已完成");
  await step.click();
  const summary = steps.locator("summary").filter({ hasText: "已完成 2 项" });
  await summary.waitFor();
  const headers = steps.getByText("旧版表头.csv", { exact: true });
  if (await headers.isVisible()) throw new Error("连续成功的工具未折叠");
  await summary.press("Enter");
  await headers.waitFor();
  await steps.getByText("导出样例.csv", { exact: true }).waitFor();
  await page.screenshot({ path: "mobile/08-tools-expanded.png" });
  await summary.press("Enter");
  await headers.waitFor({ state: "hidden" });
  await dialog.getByRole("button", { name: "关闭实时步骤" }).click();
  await dialog.waitFor({ state: "detached" });
  if (!await step.evaluate(el => el === document.activeElement)) throw new Error("未返回底部实时步骤入口");

  await advanceStep("09-tool-failed", "运行测试", "go test ./...", "失败");
  const lint = "npm run check.projects.experimental.column.integration.samples.export.layout";
  await advanceStep("09a-tool-running", "运行命令", lint, "进行中");
  await step.click();
  await steps.getByText(lint, { exact: true }).waitFor();
  if (await steps.evaluate(node => node.scrollWidth > node.clientWidth)) throw new Error("窄屏工具进度横向溢出");
  await steps.getByText("失败", { exact: true }).waitFor();
  await dialog.getByRole("status").getByText("1 项失败", { exact: true }).waitFor();
  if (await steps.locator(".live-successes > summary").getByText("1 项失败").count()) throw Error("失败项被归入成功组");
  if ((await dialog.innerText()).includes("private-")) throw new Error("实时步骤公开了内部工具标识");
  await page.screenshot({ path: "mobile/live-dialog.png" });
  await fixture("advance");
  await steps.getByText("已完成 3 项", { exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  await capture("09b-tool-completed", [introduction], "已完成");
  const continued = [introduction, "表头一致，测试未通过。"];
  await advance("10-continued", "表头一致，测试未通过。", continued, "正在回复");
  await fixture("disconnect-events");
  const offline = page.getByText("连接中断，正在重连", { exact: true });
  await offline.waitFor();
  await developer.getByRole("img", { name: /连接中断，当前动作未知/ }).waitFor();
  if (await stop.isEnabled() || await step.isEnabled()) throw new Error("断线时仍可操作旧运行");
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
  await step.getByText("1 项失败", { exact: true }).waitFor();
  await step.click();
  await steps.getByText("go test ./...", { exact: true }).waitFor();
  await steps.getByText("失败", { exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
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
  const stoppedWork = await checkStoppedWork((await answer.json()).id);
  async function ask(question, answer) {
    await input.fill(question);
    await input.press("Enter");
    const published = timeline.locator("[data-message]").filter({ hasText: answer });
    await published.waitFor();
    return published;
  }
  const success = await ask("请读取列名", "已读取列名。");
  const completed = success.getByRole("button", { name: /查看追踪.*1 个步骤.*秒/ });
  const read = success.getByText("读取列名", { exact: true });
  await completed.waitFor();
  if (await read.isVisible()) throw new Error("单步成功后仍展开");
  await page.screenshot({ path: "mobile/15-published-steps.png" });
  const failed = await ask("请检查列名", "检查未通过。");
  const plain = await ask("先讨论", "可以继续讨论。");
  async function checkPublishedSteps() {
    await failed.getByRole("button", { name: /查看追踪.*2 个步骤.*1 个失败.*1 个待核对.*秒/ }).waitFor();
    await plain.waitFor();
    await completed.waitFor();
    if (await plain.getByLabel("回复步骤").count() || await read.isVisible()) throw new Error("空步骤占位或成功步骤未收起");
    if (await timeline.getByText("检查列名", { exact: true }).count()) throw new Error("失败步骤仍在消息中展开");
    if ((await timeline.innerText()).includes("private-")) throw new Error("公开步骤泄漏了内部调用标识");
    if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error("回复步骤横向溢出");
  }
  await checkPublishedSteps();
  await page.reload();
  await checkPublishedSteps();
  await page.screenshot({ path: "mobile/16-reloaded-steps.png" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.screenshot({ path: "desktop/16-reloaded-steps.png" });
  await completed.press("Enter");
  const detail = page.getByRole("dialog", { name: "追踪" });
  await detail.getByText("导出开发", { exact: true }).waitFor();
  await detail.getByRole("listitem").filter({ hasText: /读取列名.*列名\.csv/ }).waitFor();
  if ((await detail.innerText()).match(/检查列名|比较样本|读取样例|private-/)) throw new Error("追踪显示了其它轮次或内部数据");
  await page.screenshot({ path: "desktop/17-reply-trace.png" });
  await page.keyboard.press("Escape");
  await detail.waitFor({ state: "detached" });
  if (!await completed.evaluate(el => el === document.activeElement)) throw new Error("关闭追踪后焦点未返回回复");
  await page.setViewportSize({ width: 390, height: 844 });
  await failed.getByRole("button", { name: /查看追踪/ }).click();
  await detail.getByRole("listitem").filter({ hasText: /检查列名.*失败/ }).waitFor();
  await detail.getByRole("listitem").filter({ hasText: /比较样本.*待核对/ }).waitFor();
  await page.screenshot({ path: "mobile/17-reply-trace.png" });
  await detail.getByRole("button", { name: "关闭追踪" }).click();
  await detail.waitFor({ state: "detached" });
  return { result: "activity-flow-e2e passed", messageY, stoppedWork };
}
