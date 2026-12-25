import { initSeries, sectionFor } from "./series.js";
import { discoverEditions } from "./editions.js";
import { initReleaseDates } from "./release-dates.js";

const languages = new Map([
  ["zh-CN", "简体中文"],
  ["zh-TW", "繁體中文"],
  ["en", "英语"],
  ["ko", "韩语"],
  ["fr", "法语"],
  ["de", "德语"],
  ["es", "西班牙语"],
  ["pt", "葡萄牙语"],
  ["ru", "俄语"],
  ["th", "泰语"],
  ["vi", "越南语"],
  ["id", "印度尼西亚语"],
]);

/** Checks a translation setting before importing a browser backup. */
export function isTranslationLanguage(code) {
  return languages.has(code);
}

const workToken = /^RJ(?:\d{6}|\d{8})$/i;
const asmrHosts = [
  "asmr.one",
  "www.asmr.one",
  "asmr-100.com",
  "asmr-200.com",
  "asmr-300.com",
];

function asmrOneNumber(token) {
  const id = Number(token.replace(/^RJ/i, ""));
  if (!id) return null;
  const digits = String(id).padStart(id < 1000000 ? 6 : 8, "0");
  return { workno: "RJ" + digits, liveSource: "asmrone" };
}

/** Extracts a known source and ID. The original URL is never fetched. */
export function parseWorkLink(input, mirrorHost = "") {
  const raw = input.trim();
  if (workToken.test(raw)) return asmrOneNumber(raw);
  if (!/^https:\/\/[^/:\s@\\]+\/[^\s\\]*$/i.test(raw)) return null;
  if (/(?:^|\/)(?:\.|%2e){1,2}(?:\/|$)/i.test(raw)) return null;
  const url = URL.parse(raw);
  if (!url || url.username || url.password || url.port) return null;
  const path = url.pathname.toLowerCase();
  if (url.hostname === "asmr18.fans") {
    const match = /^\/(allages|boys|girls)\/(rj(?:\d{6}|\d{8}))\/?$/.exec(path);
    if (!match || !Number(match[2].slice(2))) return null;
    return {
      workno: match[2].toUpperCase(),
      liveSource: "asmr18",
      liveCategory: match[1],
    };
  }
  if (["www.dlsite.com", "dlsite.com"].includes(url.hostname)) {
    const match = /\/product_id\/(rj(?:\d{6}|\d{8}))(?:\.html)?\/?$/.exec(path);
    return match ? asmrOneNumber(match[1]) : null;
  }
  const host = url.hostname.replace(/^api\./, "");
  const custom = mirrorHost.toLowerCase().replace(/^api\./, "");
  if (!asmrHosts.includes(host) && host !== custom) return null;
  const token = /^\/work\/([^/]+)\/?$/.exec(path)?.[1];
  if (!token || (!workToken.test(token) && !/^\d{1,8}$/.test(token)))
    return null;
  return asmrOneNumber(token);
}

function node(tag, text, className) {
  const element = document.createElement(tag);
  if (text) element.textContent = text;
  if (className) element.className = className;
  return element;
}

function button(label, onClick) {
  const el = node("button", label);
  el.type = "button";
  el.addEventListener("click", onClick);
  return el;
}

function detailDialog(title) {
  const dialog = node("dialog", "", "work-dialog");
  const header = node("header");
  const label = node("h2", title);
  dialog.setAttribute("aria-label", title);
  header.append(
    label,
    button("关闭", () => dialog.close()),
  );
  dialog.append(header);
  dialog.addEventListener("keydown", (event) => {
    if (event.key === "Escape") event.stopPropagation();
  });
  dialog.addEventListener("close", () => dialog.remove(), { once: true });
  document.body.append(dialog);
  return dialog;
}

function ageMode(ctx) {
  return new URLSearchParams(ctx.state.browseQuery).get("age") || "general";
}

function showWorkLink(ctx) {
  const dialog = detailDialog("打开作品链接");
  const form = node("form");
  const label = node("label", "RJ 号或 ASMR.one、ASMR18、DLsite 作品链接");
  const input = node("input");
  input.required = true;
  input.autocomplete = "off";
  input.placeholder = "RJ123456";
  input.maxLength = 2048;
  label.append(input);
  const message = node("p");
  message.setAttribute("role", "alert");
  const submit = node("button", "打开作品", "primary");
  submit.type = "submit";
  form.append(label, message, submit);
  dialog.append(form);
  dialog.showModal();
  input.focus();
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const mirror =
      document.querySelector("[data-page-tab]")?.dataset.mirrorHost;
    const link = parseWorkLink(input.value, mirror);
    if (!link) {
      message.textContent = "请输入有效的 RJ 号或 HTTPS 作品链接。";
      return;
    }
    const age = ageMode(ctx);
    const restricted = link.liveCategory && link.liveCategory !== "allages";
    const hidden = "此作品不在当前分级范围内，请先调整分级。";
    if (restricted && !["all", "r18"].includes(age)) {
      message.textContent = hidden;
      return;
    }
    submit.disabled = true;
    message.textContent = "正在打开…";
    try {
      await ctx.openWorkDrawer(link.workno, { ...link, age });
      dialog.close();
    } catch (error) {
      message.textContent = error.status === 403 ? hidden : error.message;
    } finally {
      submit.disabled = false;
    }
  });
}

function disclosure(title) {
  const details = node("details", "", "drawer-section work-disclosure");
  details.append(node("summary", title, "drawer-section-title"));
  return details;
}

function introductionNode(block) {
  if (block.kind === "heading") return node("h4", block.text);
  if (block.kind === "paragraph") return node("p", block.text);
  const image = node("img");
  image.alt = block.text || "";
  image.loading = "lazy";
  image.referrerPolicy = "no-referrer";
  image.decoding = "async";
  if (block.fallback) {
    image.addEventListener(
      "error",
      () => {
        image.src = block.fallback;
      },
      { once: true },
    );
  }
  image.src = block.url;
  return image;
}

/** Creates a lazy, retryable product or announcement introduction. */
export function createIntroduction(
  workno,
  section = "maniax",
  preview = false,
) {
  const details = disclosure("作品介绍");
  const content = node("article", "", "work-intro");
  content.lang = "ja";
  content.setAttribute("aria-live", "polite");
  details.append(content);
  const query = new URLSearchParams({ section });
  if (preview) query.set("preview", "1");
  const address =
    "/api/works/" + encodeURIComponent(workno) + "/introduction?" + query;
  async function load() {
    content.textContent = "正在读取 DLsite 原文…";
    try {
      const response = await fetch(address, {
        signal: AbortSignal.timeout(22000),
      });
      if (response.status === 404) {
        content.textContent = "暂无此版本的作品介绍。";
        return;
      }
      if (!response.ok) throw new Error("无法获取作品介绍");
      const blocks = await response.json();
      if (!details.isConnected) return;
      if (!blocks.length) {
        content.textContent = "该版本暂无介绍内容。";
        return;
      }
      content.replaceChildren(...blocks.map(introductionNode));
    } catch {
      content.replaceChildren("无法读取作品介绍。", button("重试", load));
    }
  }
  details.addEventListener("toggle", async () => {
    if (details.open && !content.hasChildNodes()) await load();
  });
  return details;
}

const titlePrefix = /^(?:[0-9０-９]+[.．、_\- ]+|[【\[]\d+[】\]]\s*)/;
const audioSuffix = /\.(?:mp3|wav|flac|m4a|aac|ogg|opus|webm|wma|alac|aiff)$/i;

/** Preserves numbering and original extensions around translated names. */
export function splitName(title, chineseEdition = false) {
  const single = title.replace(/[\r\n\u2028\u2029]+/g, " ").trim();
  const prefix = single.match(titlePrefix)?.[0] || "";
  const suffix = single.match(audioSuffix)?.[0] || "";
  const text = single
    .slice(prefix.length, single.length - suffix.length)
    .trim();
  if (
    !/[ぁ-ゖァ-ヺｦ-ﾝ]/.test(text) &&
    (chineseEdition || !/[\u3400-\u9fff]/.test(text))
  )
    return null;
  return { prefix, text, suffix };
}

function setupTranslation(ctx, drawer, lifetime, targetLanguage) {
  const control = drawer.querySelector("[data-detail-translate]");
  const edition = drawer.querySelector(".drawer-edition[aria-pressed=true]");
  const chinese = ["CHI_HANS", "CHI_HANT", "zh-CN", "zh-TW"].includes(
    edition?.dataset.lang,
  );
  const labels = [];
  for (const element of drawer.querySelectorAll("[data-detail-name]")) {
    const original = element.textContent;
    const parts = splitName(original, chinese);
    if (parts) labels.push({ element, original, ...parts });
  }
  const names = [...new Set(labels.map(({ text }) => text))];
  let translated;
  let request;
  let shown = false;
  function display() {
    shown = !shown;
    for (const { element, original, prefix, text, suffix } of labels) {
      element.textContent = shown
        ? prefix + translated.get(text) + suffix
        : original;
    }
    control.setAttribute("aria-pressed", String(shown));
    control.textContent = shown ? "查看原文" : "查看译文";
  }
  control.addEventListener("click", async () => {
    if (request) {
      request.abort();
      return;
    }
    if (translated) {
      display();
      return;
    }
    if (!names.length) {
      ctx.notify("未找到需要翻译的日文名称");
      return;
    }
    const target = targetLanguage();
    if (
      !window.confirm(
        "将本作标题、目录、版本和音轨名发给 Google 网页翻译，翻译为" +
          languages.get(target) +
          "？无痕模式下也会发送这些文字，不含音频与地址。",
      )
    )
      return;
    request = new AbortController();
    const signal = AbortSignal.any([
      lifetime,
      request.signal,
      AbortSignal.timeout(50000),
    ]);
    control.textContent = "取消翻译";
    try {
      const results = new Map();
      const limit = 256;
      for (let index = 0; index < names.length; index += limit) {
        const batch = names.slice(index, index + limit);
        const lines = await ctx.api("/api/translate", {
          method: "POST",
          body: { names: batch, target },
          signal,
        });
        if (
          !Array.isArray(lines) ||
          lines.length !== batch.length ||
          lines.some((line) => typeof line !== "string" || !line.trim())
        ) {
          throw new Error("译文与原文不匹配，已保留原文");
        }
        batch.forEach((name, i) => results.set(name, lines[i]));
      }
      if (signal.aborted) return;
      translated = results;
      display();
    } catch (error) {
      if (!lifetime.aborted && !request.signal.aborted) {
        ctx.notify(error.message, { tone: "error" });
      }
    } finally {
      request = null;
      if (!translated) control.textContent = "翻译名称";
    }
  });
}

function creditFields(work) {
  const fields = node("dl", "", "work-credits");
  const rows = [
    ["社团", work.circle_name],
    ["系列", work.series_name],
    ["声优", work.vas],
    ["画师", work.illusts],
    ["剧本", work.scenarios],
    ["音乐", work.musics],
    ["发售", work.release_date],
    [
      "标签",
      work.tags?.map((tag) => (typeof tag === "string" ? tag : tag.name)),
    ],
  ];
  for (const [name, value] of rows) {
    if (!value?.length) continue;
    fields.append(
      node("dt", name),
      node("dd", Array.isArray(value) ? value.join(" / ") : value),
    );
  }
  return fields;
}

function seriesID(work) {
  if (!work.series_name || !work.series_id) return "";
  if (work.live_source !== "asmr18" && !/^SRI[0-9]+$/.test(work.series_id))
    return "";
  return work.series_id;
}

function sourceQuery(work, ctx) {
  const query = new URLSearchParams({
    source: work.live_source || "asmrone",
    section: sectionFor(work),
    age: ageMode(ctx),
  });
  if (work.live_category) query.set("category", work.live_category);
  return query;
}

/** Merges partial retries without moving successful editions. */
export function mergeSeriesRetry(previous, fetched) {
  const replacements = new Map(fetched.map((item) => [item.workno, item]));
  return previous.flatMap((item) => {
    if (!item.failed) return [item];
    const restored = replacements.get(item.workno);
    return restored ? [restored] : [];
  });
}

function createSeries(ctx, work, lifetime) {
  const details = disclosure("同系列作品 · " + work.series_name);
  const controls = node("div", "", "work-series-controls");
  const status = node("p");
  status.setAttribute("role", "status");
  const members = node("div", "", "work-series-members");
  const search = node("input");
  search.type = "search";
  search.placeholder = "本页搜索作品、社团、声优或标签";
  search.setAttribute("aria-label", search.placeholder);
  let entries = [];
  let page = 1;
  let ascending = false;
  let loaded = false;
  let more = false;
  const previous = button("上一页", () => load(page - 1));
  const next = button("下一页", () => load(page + 1));
  const direction = button("发售 ↓", () => load(1, !ascending));
  const counter = node("input");
  counter.type = "number";
  counter.min = "1";
  counter.max = "10000";
  counter.required = true;
  counter.value = "1";
  counter.setAttribute("aria-label", "系列页码");
  counter.addEventListener("keydown", async (event) => {
    if (event.key === "Enter" && counter.reportValidity())
      await load(counter.valueAsNumber);
  });
  controls.append(previous, counter, next);
  if (work.live_source !== "asmr18") controls.append(direction);
  const actions = node("div", "", "work-series-controls");
  actions.append(...ctx.series.actions(work, lifetime));
  details.append(actions, controls, search, status, members);

  function renderEntries() {
    members.replaceChildren();
    const term = search.value.trim().toLowerCase();
    for (const { work: member } of entries) {
      if (!member) continue;
      const labels = [
        member.workno,
        member.title,
        member.circle_name,
        ...(member.vas || []),
        ...(member.tags || []).map((tag) => tag.name),
      ];
      if (term && !labels.some((label) => label?.toLowerCase().includes(term)))
        continue;
      const open = button("", async () => {
        const options = {
          liveSource: work.live_source || "asmrone",
          age: ageMode(ctx),
        };
        if (options.liveSource === "asmr18") {
          options.liveCategory = new URL(member.source_url).pathname.split(
            "/",
          )[1];
        }
        open.disabled = true;
        try {
          await ctx.openWorkDrawer(member.workno, options);
          details.closest("dialog")?.close();
        } catch (error) {
          ctx.notify(error.message, { tone: "error" });
        } finally {
          open.disabled = false;
        }
      });
      if (member.workno === work.workno)
        open.setAttribute("aria-current", "true");
      const coverURL = URL.parse(member.cover_url);
      if (
        coverURL?.protocol === "https:" &&
        !coverURL.username &&
        !coverURL.password
      ) {
        const cover = node("img");
        cover.alt = "";
        cover.referrerPolicy = "no-referrer";
        cover.loading = "lazy";
        cover.src = coverURL.href;
        open.append(cover);
      }
      const label = node("span", member.title);
      label.append(
        node(
          "small",
          [member.workno, member.release_date].filter(Boolean).join(" · "),
        ),
      );
      open.append(label);
      members.append(open);
    }
    status.textContent =
      "第 " + page + " 页 · " + members.childElementCount + " 部";
    const failed = entries
      .filter((entry) => entry.failed)
      .map((entry) => entry.workno);
    if (failed.length) {
      status.append(
        button("重试失败的 " + failed.length + " 部", () =>
          load(page, ascending, failed),
        ),
      );
    }
  }

  async function load(requestedPage, order = ascending, retry = []) {
    if (details.hasAttribute("aria-busy")) return;
    details.setAttribute("aria-busy", "true");
    controls.inert = true;
    search.disabled = true;
    status.textContent = "正在读取第 " + requestedPage + " 页…";
    const query = sourceQuery(work, ctx);
    query.set("series", seriesID(work));
    query.set("page", String(requestedPage));
    query.set("order", order ? "asc" : "desc");
    for (const number of retry) query.append("retry", number);
    try {
      const result = await ctx.api(
        "/api/works/" + encodeURIComponent(work.workno) + "/series?" + query,
        {
          signal: AbortSignal.any([lifetime, AbortSignal.timeout(30000)]),
        },
      );
      if (retry.length) {
        entries = mergeSeriesRetry(entries, result.entries);
      } else {
        entries = result.entries;
        more = result.has_more;
      }
      ascending = order;
      page = requestedPage;
      counter.value = String(page);
      direction.textContent = ascending ? "发售 ↑" : "发售 ↓";
      previous.disabled = page <= 1;
      next.disabled = !more;
      loaded = true;
      renderEntries();
    } catch (error) {
      if (!lifetime.aborted) {
        status.replaceChildren(
          error.message,
          button("重试", () => load(requestedPage, order, retry)),
        );
      }
    } finally {
      details.removeAttribute("aria-busy");
      controls.inert = false;
      search.disabled = false;
    }
  }
  search.addEventListener("input", renderEntries);
  details.addEventListener("toggle", async () => {
    if (details.open && !loaded) await load(page);
  });
  return details;
}

function attachCredits(ctx, host, original, lifetime, expanded = false) {
  const section = disclosure("创作人员与系列");
  const body = node("div");
  const status = node("p");
  status.setAttribute("role", "status");
  section.append(body, status);
  host.append(section);
  let series;
  let requested = false;
  function render(work) {
    body.replaceChildren(
      creditFields(work),
      ctx.series.crossSourceLinks(work, lifetime),
    );
    if (seriesID(work) && !series) {
      series = createSeries(ctx, work, lifetime);
      section.after(series);
    }
  }
  render(original);
  async function load() {
    requested = true;
    status.textContent = "正在读取署名…";
    const query = sourceQuery(original, ctx);
    const address =
      "/api/works/" + encodeURIComponent(original.workno) + "/credits?" + query;
    try {
      const result = await ctx.api(address, {
        signal: AbortSignal.any([lifetime, AbortSignal.timeout(32000)]),
      });
      const work = {
        ...original,
        ...result,
        age_category: result.age_category || original.age_category,
      };
      ctx.series.remember(work);
      work.vas = [...new Set([...(original.vas || []), ...(result.vas || [])])];
      if (original.tags?.length) work.tags = original.tags;
      render(work);
      status.textContent = body.querySelector("dd") ? "" : "该版本暂无署名。";
    } catch (error) {
      if (!lifetime.aborted)
        status.replaceChildren(error.message, button("重试", load));
    }
  }
  section.addEventListener("toggle", async () => {
    if (section.open && !requested) await load();
  });
  section.open = expanded;
}

/** Opens catalog credits and the matching series without fetching media. */
export function openSeries(workno, source, category) {
  document.dispatchEvent(
    new CustomEvent("otoha:open-series", {
      detail: { workno, live_source: source, live_category: category },
    }),
  );
}

function showCredits(ctx, ref) {
  const dialog = detailDialog("作品资料");
  const card = [
    ...document.querySelectorAll(".work-card[data-work-card]"),
  ].find((item) => item.dataset.workCard === ref.workno);
  const json = card?.querySelector("[data-work]")?.dataset.work;
  const work = json
    ? JSON.parse(json)
    : ctx.getFavorites().find((item) => item.workno === ref.workno);
  const lifetime = new AbortController();
  dialog.addEventListener("close", () => lifetime.abort(), { once: true });
  if (work?.title) dialog.append(node("strong", work.title));
  dialog.append(button(ref.workno, () => ctx.copyDisplayedText(ref.workno)));
  const current = { ...work, ...ref };
  if (
    !current.age_category &&
    (current.live_category === "allages" || ageMode(ctx) === "general")
  ) {
    current.age_category = 1;
  }
  attachCredits(ctx, dialog, current, lifetime.signal, true);
  dialog.showModal();
}

function attachVersionSelector(drawer) {
  const tree = drawer.querySelector("[data-track-tree]");
  const folders = [...tree.querySelectorAll(":scope > .tree-folder")];
  if (folders.length < 2) return;
  const select = node("select");
  select.setAttribute("aria-label", "选择音轨版本");
  select.add(new Option("全部音轨版本", ""));
  const names = [];
  folders.forEach((folder, index) => {
    const title = folder.querySelector("[data-detail-name]").textContent;
    names.push(title);
    const option = new Option(title, String(index));
    option.dataset.detailName = "";
    select.add(option);
  });
  const copy = node("button", "复制版本原名");
  copy.type = "button";
  copy.dataset.action = "copy-text";
  copy.hidden = true;
  select.addEventListener("change", () => {
    folders.forEach((folder, index) => {
      folder.hidden = select.value !== "" && select.value !== String(index);
    });
    copy.hidden = !select.value;
    copy.dataset.copyText = names[Number(select.value)];
  });
  const group = node("div", "", "work-versions");
  group.append(select, copy);
  tree.querySelector(".drawer-section-title").after(group);
}

function createEditionLookup(ctx, work, lifetime) {
  const section = disclosure("其他语言版本");
  const status = node("p");
  status.setAttribute("role", "status");
  const list = node("div", "", "drawer-editions");
  section.append(status, list);
  async function load() {
    status.textContent = "正在核对 DLsite 和 ASMR18 的语言版本…";
    const signal = AbortSignal.any([lifetime, AbortSignal.timeout(40000)]);
    const query = sourceQuery(work, ctx);
    try {
      const { editions, failures } = await discoverEditions(
        work.workno,
        (id, source) => {
          query.set("source", source);
          return ctx.api("/api/works/" + id + "/credits?" + query, { signal });
        },
      );
      list.replaceChildren(
        ...editions.map(({ workno, label }) => {
          const link = node(
            "button",
            label + " · " + workno,
            "tag-pill drawer-edition",
          );
          link.type = "button";
          link.dataset.action = "jump-edition";
          link.dataset.workno = workno;
          return link;
        }),
      );
      status.textContent = editions.length ? "" : "暂未找到其他版本。";
      if (failures)
        status.replaceChildren("部分版本无法核对。", button("重试", load));
    } catch (error) {
      if (!lifetime.aborted)
        status.replaceChildren(error.message, button("重试", load));
    }
  }
  section.addEventListener("toggle", async () => {
    if (section.open && !status.hasChildNodes() && !list.hasChildNodes())
      await load();
  });
  return section;
}

function attachSettings(ctx, language) {
  const region = document.getElementById("detail-settings");
  if (!region) return;
  const label = node("label", "翻译目标语言");
  const select = node("select");
  for (const [code, text] of languages) {
    select.add(new Option(text, code));
  }
  select.value = language.current;
  select.addEventListener("change", () => {
    language.current = select.value;
    try {
      localStorage.setItem(language.key, language.current);
    } catch {
      ctx.notify("浏览器不允许保存翻译偏好，本次会话仍有效。", {
        tone: "error",
      });
    }
  });
  label.append(select);
  region.replaceChildren(
    label,
    node(
      "p",
      "每次翻译前确认。仅发送名称给 Google 网页翻译，译文随详情页关闭而清除。",
    ),
  );
}

/** Connects the drawer and personal preferences to the existing player. */
export function initDetail(app) {
  const ctx = { ...app, series: initSeries(app) };
  initReleaseDates(ctx);
  const language = { current: "zh-CN", key: "otoha.translation." + ctx.userId };
  try {
    const stored = localStorage.getItem(language.key);
    if (isTranslationLanguage(stored)) language.current = stored;
  } catch {
    ctx.notify("浏览器不允许读取翻译偏好，已使用简体中文。");
  }
  let currentDrawer;
  let lifetime;
  function enhanceDrawer() {
    const drawer = document.querySelector("#drawer-region .drawer");
    if (drawer === currentDrawer) return;
    lifetime?.abort();
    currentDrawer = drawer;
    if (!drawer) return;
    const work = JSON.parse(drawer.dataset.detail);
    lifetime = new AbortController();
    const host = drawer.querySelector("[data-detail-sections]");
    attachCredits(ctx, host, work, lifetime.signal);
    if (
      work.live_source === "asmr18" &&
      work.live_category &&
      drawer.querySelectorAll(".drawer-edition").length < 2
    ) {
      host.append(createEditionLookup(ctx, work, lifetime.signal));
    }
    if (/^[RBV]J(?:\d{6}|\d{8})$/.test(work.workno)) {
      host.append(createIntroduction(work.workno, sectionFor(work)));
    }
    attachVersionSelector(drawer);
    setupTranslation(ctx, drawer, lifetime.signal, () => language.current);
  }
  const region = document.getElementById("drawer-region");
  if (region) {
    new MutationObserver(enhanceDrawer).observe(region, { childList: true });
    enhanceDrawer();
  }
  attachSettings(ctx, language);
  document.addEventListener("htmx:afterSwap", ({ detail }) => {
    if (detail.target.id === "page-content") attachSettings(ctx, language);
    if (detail.target.id === "drawer-region") enhanceDrawer();
  });
  document.addEventListener("htmx:historyRestore", () =>
    attachSettings(ctx, language),
  );
  document.addEventListener("otoha:open-series", ({ detail }) =>
    showCredits(ctx, detail),
  );
  document.addEventListener("click", async (event) => {
    const control = event.target.closest("button");
    if (!control) return;
    const {
      action,
      workno,
      liveSource,
      liveCategory,
      detailChapter,
      trackId,
      folderRel,
    } = control.dataset;
    if (action === "open-work-link") showWorkLink(ctx);
    if (action === "work-credits") openSeries(workno, liveSource, liveCategory);
    if (detailChapter !== undefined) {
      try {
        await ctx.startPlayFromTree(
          Number(trackId),
          folderRel,
          Number(detailChapter),
        );
      } catch (error) {
        ctx.notify(error.message, { tone: "error" });
      }
    }
  });
}
