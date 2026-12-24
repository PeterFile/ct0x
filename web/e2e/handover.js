async page => {
  page.setDefaultTimeout(8000);
  const button = (host, name) => host.getByRole("button", { name, exact: true });
  const changes = [];
  page.on("request", request => {
    if (request.method() === "POST" && request.url().endsWith("/answer")) changes.push(request.postDataJSON());
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "测试").click();
  await button(page, "群").click();
  await button(page, "频道侧栏").click();
  const panel = page.locator("#channel-context");
  await button(panel, "待答问题").click();
  const cards = panel.locator(".decision-card");
  const active = cards.filter({ hasText: "导出字段" });
  const departed = cards.filter({ hasText: /选择新负责人或取消/ });
  const edit = async target => {
    await target.waitFor();
    await target.locator(".decision-title").click();
    await button(target, "确认答复").waitFor();
  };
  const answer = async target => {
    const [response] = await Promise.all([
      page.waitForResponse("**/me/decisions/*/answer"),
      button(target, "确认答复").click(),
    ]);
    const result = await response.json();
    if (!response.ok() || !result.answer_id || result.status !== "answered" || result.answer_progress !== "saved") {
      throw Error("交接未取得已保存回执");
    }
    await target.waitFor({ state: "detached" });
  };
  await edit(active);
  if (await active.getByRole("combobox").count() || await active.getByText(/取消任务/).count()) throw Error("在任交接出现任意改派或取消");
  await active.getByRole("textbox").fill("交接时保留导出约束");
  if (await button(active, "确认答复").isEnabled()) throw Error("允许只凭补充说明交接");
  await active.getByRole("radio", { name: /确认接手/ }).check();
  if (await active.getByRole("checkbox").count()) throw Error("固定成员出现转固定入口");
  await page.screenshot({ path: "handover-current.png" });
  await answer(active);
  await edit(departed);
  if (await departed.getByRole("radio", { name: /取消任务/ }).isChecked()) throw Error("预选了取消任务");
  const choices = departed.getByRole("combobox");
  if (await page.evaluate(() => CSS.supports("appearance", "base-select"))) {
    const before = await choices.inputValue();
    await choices.press("Space");
    await page.keyboard.press("End");
    const distinguishable = await choices.evaluate(select => {
      const active = select.querySelector("option:focus-visible");
      const current = select.selectedOptions[0];
      if (!active || active === current) return false;
      const color = getComputedStyle(active).backgroundColor;
      return color !== getComputedStyle(current).backgroundColor && color !== "rgba(0, 0, 0, 0)";
    });
    if (!distinguishable) throw Error("键盘焦点与已选成员无法区分");
    await page.keyboard.press("Escape");
    if (await choices.inputValue() !== before || !await choices.evaluate(el => el === document.activeElement)) {
      throw Error("取消选择改动了接手人或丢失焦点");
    }
  }
  await choices.selectOption({ label: "小吴" });
  const permanent = departed.getByRole("checkbox", { name: /转为固定成员/ });
  await permanent.check();
  await choices.selectOption({ label: "小李" });
  if (await permanent.count()) throw Error("勾选影响了下一位接手人");
  await choices.selectOption({ label: "小吴" });
  if (await permanent.isChecked()) throw Error("重新选择时自动转为固定成员");
  await permanent.check();
  await page.screenshot({ path: "handover-left.png" });
  await answer(departed);
  if (changes.length !== 2 || changes[0].option_index !== 0 || changes[0].permanent || !changes[1].permanent ||
      !changes[1].member_id || changes[1].option_index !== undefined) throw Error("提交的交接范围与所选不符");
  return "handover-e2e passed";
}
