async page => {
  page.setDefaultTimeout(9000);
  const button = (host, name) => host.getByRole("button", { name, exact: true });
  const writes = [];
  page.on("request", request => {
    if (request.method() === "POST" && request.url().endsWith("/answer")) writes.push(request.postDataJSON());
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "测试").click();
  await button(page, "群").click();
  const chat = page.getByRole("textbox", { name: "消息", exact: true });
  await chat.fill("普通消息留在草稿中");
  await button(page, "频道侧栏").click();
  const panel = page.locator("#channel-context");
  await button(panel, "待答问题").click();
  const cards = panel.locator(".decision-card");
  const title = "由谁负责这个子区？";
  const note = "附上来源页码";
  const goals = [];
  for (const name of ["继续讨论", "小周"]) {
    await button(panel, title).first().click();
    const card = cards.filter({ has: page.locator(".owner-choices") });
    const frame = card.locator(".owner-context");
    const text = await frame.innerText();
    if (!text.includes("请核实") || !text.includes("目标摘要") || text.includes("assign") ||
        await card.getByText("选定成员并发送答复后，将分派任务。", { exact: true }).count() !== 1) {
      throw Error("拟办工作、原话或分派说明错误");
    }
    goals.push(text.includes("核对月报") ? "核对月报" : "核对周报");
    const submit = button(card, "确认答复");
    await card.getByRole("textbox").fill(note);
    if (await submit.isEnabled() || await card.locator("input:checked").count()) throw Error("未选择就允许分派");
    const choice = card.getByRole("radio", { name, exact: true });
    await choice.check();
    await button(card, "清除选择").click();
    if (await choice.isChecked() || await card.getByRole("textbox").inputValue() !== note) throw Error("清除选项误删补充文字");
    await choice.check();
    if (writes.length !== goals.length - 1) throw Error("点选就提交了答复");
    await page.screenshot({ path: name === "小周" ? "assign.png" : "discuss.png" });
    const response = page.waitForResponse("**/me/decisions/*/answer");
    await submit.click();
    const receipt = await (await response).json();
    const selected = receipt.question?.options?.[receipt.answer_option_index];
    const body = writes.at(-1);
    if (receipt.status !== "answered" || !receipt.answer_id || receipt.answer_progress !== "saved" ||
        receipt.version !== body.version || body.option_index !== receipt.answer_option_index ||
        receipt.answer_text !== note || selected?.label !== name || selected.effect !== (name === "小周" ? "assign" : "dismiss")) {
      throw Error("回执没有确认原选项、说明和分派范围");
    }
    await card.waitFor({ state: "hidden" });
  }
  await button(panel, "任务").click();
  await panel.getByRole("button", { name: new RegExp(goals[1]) }).first().waitFor();
  if (writes.length !== 2 || await chat.inputValue() !== "普通消息留在草稿中" ||
      await panel.getByRole("button", { name: new RegExp(goals[0]) }).count()) throw Error("任务范围或普通消息草稿不符");
  await page.screenshot({ path: "owner.png" });
  return "owner-choice-e2e passed";
}
