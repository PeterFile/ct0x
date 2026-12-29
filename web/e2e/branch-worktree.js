async entry => {
  const server = new URL(entry.url());
  if (server.protocol !== "http:" || server.hostname !== "127.0.0.1" || !server.port) throw Error("只允许访问本次测试的本机服务");
  const page = await entry.context().browser().newPage({ hasTouch: true, viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(15000);
  const errors = [];
  const branches = "/api/v1/direct-chats/branches";
  let writes = 0;
  let reads = 0;
  page.on("pageerror", error => errors.push(error.message));
  page.on("console", message => { if (message.type() === "error") errors.push(message.text()); });
  page.on("request", request => {
    const path = new URL(request.url()).pathname;
    if (request.method() === "POST" && path === branches) writes++;
    if (path.includes("/repositories")) {
      reads++;
      if (request.method() !== "GET") errors.push("分支流程改写了仓库设置");
    }
  });
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const tree = page.locator("#project-list");
  const stream = page.getByRole("region", { name: "消息时间线" });
  const row = content => stream.locator("[data-message]").filter({ hasText: content });
  const composer = page.getByRole("textbox", { name: "消息", exact: true });
  const origin = page.getByRole("region", { name: "分支来源" });
  const form = page.getByRole("dialog", { name: "新建分支" });
  const action = page.getByRole("menuitem", { name: "从此处分支", exact: true });
  const toggle = form.getByRole("switch", { name: "独立代码工作树", exact: true });
  const select = form.getByRole("combobox", { name: "代码仓库", exact: true });
  const submit = button("创建分支", form);
  const code = root => root.locator('code[aria-label="基准提交"]');
  const route = () => page.evaluate(() => Object.fromEntries(new URLSearchParams(location.hash.split("?")[1])));
  const mobile = () => page.viewportSize().width === 390;
  const activate = target => mobile() ? target.tap() : target.click();
  const read = path => page.waitForResponse(r => r.request().method() === "GET" && new URL(r.url()).pathname === path);
  const capture = async (name, target, repo) => {
    await target.scrollIntoViewIfNeeded();
    const issue = await target.evaluate(async (node, repo) => {
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      const blocks = document.querySelectorAll('dialog:modal, dialog:modal .ui-dialog-body, [aria-label="分支来源"], [aria-label="消息时间线"]');
      if ([document.documentElement, ...blocks].some(el => el.scrollWidth > el.clientWidth)) return "横向溢出";
      const visible = (element, rect, edges = false) => {
        if (rect.left < 0 || rect.right > innerWidth || rect.top < 0 || rect.bottom > innerHeight) return false;
        const points = edges ? [rect.left + 1, rect.right - 1] : [rect.left + rect.width / 2];
        return points.every(x => element.contains(document.elementFromPoint(x, rect.top + rect.height / 2)));
      };
      if (!repo) return visible(node, node.getBoundingClientRect()) ? "" : "操作被遮挡";
      const area = node.closest('dialog, [aria-label="分支来源"]');
      for (const value of [repo.name, repo.base]) {
        const walker = document.createTreeWalker(area, NodeFilter.SHOW_TEXT);
        let found = false;
        while (walker.nextNode()) {
          const text = walker.currentNode;
          const index = text.data.indexOf(value);
          if (index < 0 || text.parentElement.closest("select")) continue;
          const range = document.createRange();
          range.setStart(text, index);
          range.setEnd(text, index + value.length);
          const parts = Array.from(range.getClientRects());
          if (parts.length && parts.every(part => visible(text.parentElement, part, true))) {
            found = true;
            break;
          }
        }
        if (!found) return "仓库全名或完整提交被截断或遮挡";
      }
    }, repo);
    await page.screenshot({ path: name + "-" + page.viewportSize().width + ".png", animations: "disabled" });
    if (issue) throw Error(name + " " + issue);
  };
  const send = async (question, reply) => {
    await composer.fill(question);
    await composer.press("Enter");
    await row(reply).waitFor();
    if (await composer.inputValue() || await row(question).count() !== 1) throw Error("发送后消息重复或草稿未清空");
  };
  const begin = async (question, title) => {
    const target = row(question);
    const source = { direct_chat_id: (await route()).direct, message_id: await target.getAttribute("data-message") };
    const before = reads;
    await target.scrollIntoViewIfNeeded();
    if (!mobile()) await target.hover();
    await activate(button("消息操作", target));
    await activate(action);
    await form.getByRole("textbox", { name: "分支名称", exact: true }).fill(title);
    await capture("default", toggle);
    if (await toggle.isChecked() || await select.count() || await code(form).count() || reads !== before) throw Error("新分支默认启用了代码或提前读取仓库");
    return source;
  };
  const checkBase = async (root, repo, label) => {
    const commit = code(root);
    await commit.filter({ hasText: repo.base }).waitFor();
    await capture(label, commit, repo);
    if (await commit.innerText() !== repo.base) throw Error("显示的基准提交与真实仓库不符");
  };
  const inspect = async (repo, label) => {
    await activate(button("代码基准", origin));
    await checkBase(origin, repo, label);
  };
  const confirm = async (source, title, repo, count) => {
    const note = await form.innerText();
    if (!note.includes("包含这条消息") || !note.includes("与消息时间无关") || !note.includes("不带入未提交") || !note.includes("不会自动合回")) throw Error("未说明消息截止点或代码复制与合回范围");
    if (await select.inputValue() !== repo.id || !await submit.isEnabled()) throw Error("提交前仓库选择不符");
    await capture("create", submit);
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === branches),
      activate(submit),
    ]);
    if (!response.ok()) throw Error("创建失败 " + response.status());
    const sent = response.request().postDataJSON();
    const chat = await response.json();
    const branch = chat.branch;
    const sameSource = item => item?.message_id === source.message_id && item.direct_chat_id === source.direct_chat_id;
    const sameBase = item => item?.repository_id === repo.id && item.base_commit === repo.base && item.source_revision === repo.revision;
    if (!source.direct_chat_id || !source.message_id || !sameSource(sent.source) || !sameSource(branch?.source) ||
      !sameBase(sent.worktree) || Object.keys(sent.worktree).sort().join() !== "base_commit,repository_id,source_revision" ||
      !sameBase(branch.worktree) || branch.worktree.repository_name !== repo.name || branch.message_count !== count ||
      !chat.id || chat.id === source.direct_chat_id || chat.project_id !== repo.project || chat.title !== title || chat.bot_name !== "林星") {
      throw Error("分支的来源、Bot、仓库、提交或预览身份不符");
    }
    await form.waitFor({ state: "hidden" });
    await stream.locator('[data-message="' + branch.anchor_message_id + '"][data-inherited="true"]').waitFor();
    await composer.waitFor();
    if ((await route()).direct !== chat.id || await stream.locator("[data-message]").count() !== count ||
      await row("原会话的后续答复").count() || await row("读到").count()) throw Error("分支越过所选消息，或重复了历史");
    return chat;
  };
  const locate = async chat => {
    await activate(button("返回原消息", origin));
    const source = chat.branch.source;
    const target = stream.locator('[data-message="' + source.message_id + '"][data-located="true"][aria-current="location"]');
    await target.waitFor();
    const current = await route();
    if (current.direct !== source.direct_chat_id || current.message !== source.message_id) throw Error("没有返回正确的原消息");
    await capture("located", target);
  };
  const retired = async (id, reply, repo, label) => {
    await page.getByText(/此私聊仅保留只读历史/).waitFor();
    const target = row(reply);
    await target.waitFor();
    if ((await route()).direct !== id || await composer.count() || await button("发送").count() || await button("添加附件").count() ||
      await button("返回原消息").count() || await button("代码基准").count()) throw Error("只读历史仍有操作入口或切换到了另一会话");
    if (repo) await checkBase(origin, repo, label);
    else await capture("retired-source", target);
    if (!mobile()) await target.hover();
    await activate(button("消息操作", target));
    await page.getByRole("menu", { name: "消息操作" }).waitFor();
    if (await action.count()) throw Error("只读历史仍可创建分支");
    await page.keyboard.press("Escape");
  };
  try {
    const [catalog] = await Promise.all([read("/api/v1/projects"), page.goto(entry.url())]);
    const projects = await catalog.json();
    const project = projects.items?.[0];
    const [marker, apiBase, webBase] = (project?.description || "").split(" ");
    if (projects.items?.length !== 1 || projects.next_cursor || !project.id || project.name !== "临时账单工作树" ||
      marker !== "branch-worktree-e2e" || apiBase === webBase || ![apiBase, webBase].every(value => /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(value))) {
      throw Error("当前服务没有唯一的临时工作树测试项目");
    }
    const projectPath = "/api/v1/projects/" + project.id;
    const repositories = projectPath + "/repositories";
    const basePath = id => repositories + "/" + id + "/branch-base";
    const preview = async (response, repo) => {
      if (!response.ok()) throw Error("仓库基准读取失败 " + response.status());
      const body = await response.json();
      if (body.repository_id !== repo.id || body.repository_name !== repo.name || body.base_commit !== repo.base ||
        !/^[0-9a-f]{64}$/.test(body.source_revision)) throw Error("预览没有绑定所选仓库及完整提交");
      repo.revision = body.source_revision;
    };
    const choose = async repo => {
      const [response] = await Promise.all([read(basePath(repo.id)), select.selectOption(repo.id)]);
      await preview(response, repo);
      await checkBase(form, repo, "preview-" + repo.name);
    };

    await button("私聊 账单原稿", tree).click();
    await send("先核对账单日期", "原会话的后续答复");
    const source = await begin("先核对账单日期", "客户端复核");
    let hold;
    const pending = new Promise(resolve => { hold = resolve; });
    const primaryPath = server.origin + basePath(project.id);
    await page.route(primaryPath, hold, { times: 1 });
    const [listing] = await Promise.all([read(repositories), page.waitForRequest(primaryPath), activate(toggle)]);
    const rows = await listing.json();
    const extra = rows.find(item => !item.primary);
    if (rows.length !== 2 || !rows.some(item => item.primary && item.id === project.id && item.name === "结算接口" && item.root_path === project.root_path) ||
      extra?.name !== "华东区月度账单复核与历史差异对照客户端" || !extra.id || extra.id === project.id ||
      rows.some(item => item.project_id !== project.id)) throw Error("项目的主仓与附加仓库不符");
    const api = { id: project.id, name: "结算接口", project: project.id, base: apiBase };
    const web = { id: extra.id, name: extra.name, project: project.id, base: webBase };
    const delayed = await pending;
    const first = await delayed.fetch();
    await preview(first, api);
    if (await submit.isEnabled() || await code(form).count()) throw Error("基准未到达时仍可创建分支");
    await choose(web);
    await delayed.fulfill({ response: first });
    await checkBase(form, web, "after-late-response");
    const parent = await confirm(source, "客户端复核", web, 1);
    await inspect(web, "opened");
    const parentReply = "读到" + web.name + "定稿";
    await send("核对客户端账单", parentReply);
    await locate(parent);
    await button("分支 客户端复核", tree).click();
    await row(parentReply).waitFor();

    await page.setViewportSize({ width: 390, height: 844 });
    await inspect(web, "reopened");
    const next = await begin("核对客户端账单", "接口复核");
    if (next.direct_chat_id !== parent.id) throw Error("二次分支没有选中父分支");
    await activate(toggle);
    await checkBase(form, api, "primary");
    await activate(toggle);
    if (await toggle.isChecked() || await select.count() || await code(form).count() || !await submit.isEnabled()) throw Error("关闭开关后未恢复普通分支");
    await activate(toggle);
    await checkBase(form, api, "primary-again");
    await choose(web);
    await choose(api);
    const child = await confirm(next, "接口复核", api, 2);
    const childReply = "读到" + api.name + "定稿";
    await send("核对接口账单", childReply);
    await page.reload();
    await row(childReply).waitFor();
    await inspect(api, "reloaded");
    await locate(child);
    await page.goBack();
    await row(childReply).waitFor();

    await entry.setViewportSize({ width: 1440, height: 900 });
    const projectsTree = entry.locator("#project-list");
    await button("项目", projectsTree).click();
    await button("管理项目 " + project.name, projectsTree).click();
    if (await entry.getByRole("textbox", { name: "简介", exact: true }).inputValue() !== project.description ||
      parent.project_id !== project.id || child.project_id !== project.id) throw Error("待删除项目不是本次创建的临时项目");
    await entry.route("**/api/v1/**", intercepted => {
      const request = intercepted.request();
      if (request.method() === "DELETE" && request.url() !== server.origin + projectPath) return intercepted.abort();
      return intercepted.continue();
    });
    await button("永久删除项目", entry).click();
    const remove = entry.getByRole("dialog", { name: "永久删除项目" });
    await remove.getByRole("textbox", { name: "输入名称 " + project.name + " 确认" }).fill(project.name);
    const before = reads;
    const [deleted] = await Promise.all([
      entry.waitForResponse(r => r.request().method() === "DELETE" && new URL(r.url()).pathname === projectPath),
      button("确认永久删除", remove).click(),
    ]);
    if (!deleted.ok()) throw Error("临时项目删除失败 " + deleted.status());
    await page.bringToFront();
    await retired(child.id, childReply, api, "retired-child");
    await page.reload();
    await retired(child.id, childReply, api, "retired-reload");
    await page.setViewportSize({ width: 1440, height: 900 });
    await button("分支 客户端复核", tree).filter({ hasText: "只读" }).click();
    await retired(parent.id, parentReply, web, "retired-parent");
    await button("私聊 账单原稿", tree).filter({ hasText: "只读" }).click();
    await retired(source.direct_chat_id, "原会话的后续答复");
    if (reads !== before || writes !== 2 || errors.length) throw Error("删除后访问了仓库、重复创建或浏览器报错 " + errors.join("，"));
    return "branch-worktree-e2e passed";
  } catch (error) {
    await page.screenshot({ path: "failure.png", animations: "disabled" });
    throw error;
  } finally {
    await page.close();
  }
}
