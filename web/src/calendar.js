import {
  CalendarCache,
  CHECK_MS,
  PERIODS,
  STORES,
  acknowledge,
  checkReminders,
  notices,
  refreshBookmarks,
  releaseDay,
  releaseMonths,
  schedule,
  unfollow,
  validateCalendarData,
} from "./calendar-model.js";
import { visibleLibraryWork } from "./library.js";
import { createIntroduction } from "./detail.js";

export { validateCalendarData };

const SECTIONS = {
  schedule: "发售预告",
  bookmarks: "预告收藏",
  updates: "新作提醒",
  follows: "关注",
};
const ORIGINS = { asmrone: "ASMR.one", asmr18: "ASMR18", dlsite: "DLsite" };
const CREDIT = { circle: "社团", va: "声优" };
const AGES = ["未分级", "全年龄", "R15", "R18"];
const WEEKDAYS = ["一", "二", "三", "四", "五", "六", "日"];
const REQUEST_TIMEOUT_MS = 45_000;

function newId() {
  return crypto.getRandomValues(new Uint32Array(4)).join("-");
}

function releaseLabel(work) {
  return work.release_date || work.month + " " + PERIODS[work.season];
}

function storeOptions(age) {
  if (age === "r18") return ["maniax", "girls", "bl"];
  if (age === "all" || age === "r15") return Object.keys(STORES);
  return ["home"];
}

function storeForAge(age, preferred) {
  const stores = storeOptions(age);
  return stores.includes(preferred) ? preferred : stores[0];
}

function monthGrid(view, counts, icon) {
  const { month, today, selected, section, age } = view;
  const months = releaseMonths(today);
  const current = months.indexOf(month);
  const start = new Date(month + "-01T00:00:00Z");
  const offset = (start.getUTCDay() + 6) % 7;
  const last = new Date(start);
  last.setUTCMonth(start.getUTCMonth() + 1, 0);
  const days = WEEKDAYS.map((day) => `<span>${day}</span>`);
  for (let day = 1; day <= last.getUTCDate(); day++) {
    const date = month + "-" + String(day).padStart(2, "0");
    const count = counts.get(date) ?? 0;
    days.push(`<button type="button" data-calendar="day" data-value="${date}"
      aria-pressed="${selected === date}" aria-label="${date}，${count} 部"
      ${day === 1 ? `style="grid-column:${offset + 1}"` : ""}
      ${date === today ? 'aria-current="date"' : ""} ${date < today ? "disabled" : ""}>
      <strong>${day}</strong><small>${count || ""}</small></button>`);
  }
  const stores = storeOptions(age);
  const picker =
    stores.length === 1
      ? "DLsite · 全年龄"
      : `<select data-calendar-select="section" aria-label="DLsite 分区">
      ${stores.map((key) => `<option value="${key}" ${section === key ? "selected" : ""}>DLsite · ${STORES[key]}</option>`).join("")}
    </select>`;
  return `<div class="calendar-month">
    <div class="calendar-controls">
      <button type="button" data-calendar="previous" class="icon-button" aria-label="上个月" ${current === 0 ? "disabled" : ""}>${icon("chevron-left")}</button>
      <select data-calendar-select="month" aria-label="发售月份">
        ${months.map((value) => `<option value="${value}" ${month === value ? "selected" : ""}>${value.replace("-", " 年 ")} 月</option>`).join("")}
      </select>
      <button type="button" data-calendar="next" class="icon-button" aria-label="下个月" ${current === months.length - 1 ? "disabled" : ""}>${icon("chevron-right")}</button>
      <button type="button" data-calendar="today">今天</button>
    </div>
    <div class="calendar-grid">${days.join("")}</div>
    <div class="calendar-controls">
      ${picker}
      <button type="button" data-calendar="following" aria-pressed="${view.onlyFollowing}">只看关注</button>
      <button type="button" data-calendar="load" ${view.loading ? "disabled" : ""}>${view.failures.length ? "重试" : "刷新"}</button>
    </div>
  </div>`;
}

function previewRow(work, bookmark, esc, icon) {
  const date = bookmark?.released ? "已发售" : releaseLabel(work);
  const creators = [work.circle, ...work.actors].filter(Boolean).join(" · ");
  const cover = work.cover
    ? `<img src="${esc(work.cover)}" loading="lazy" decoding="async" referrerpolicy="no-referrer" alt=""/>`
    : icon("headphones");
  return `<article class="calendar-row">
    <button type="button" data-calendar="preview" data-value="${work.workno}" class="calendar-item">
      <span class="calendar-cover">${cover}</span>
      <span class="calendar-copy">
        <small>${date} · ${AGES[work.age_category]} · ${work.workno}</small>
        <strong>${esc(work.title)}</strong>
        <small>${esc(creators)}</small>
      </span>
    </button>
    <button type="button" class="icon-button calendar-heart" data-calendar="save" data-value="${work.workno}"
      aria-pressed="${Boolean(bookmark)}" aria-label="${bookmark ? "取消收藏" : "收藏预告"} ${esc(work.title)}">
      ${icon("heart")}
    </button>
  </article>`;
}

function productURL(work, released) {
  const path = released ? "work" : "announce";
  return `https://www.dlsite.com/${work.section}/${path}/=/product_id/${work.workno}.html`;
}

function releaseList(view, personal, esc, icon) {
  const saved = new Map(
    personal.bookmarks
      .filter((entry) => visibleLibraryWork(entry.work, view.age))
      .map((entry) => [entry.work.workno, entry]),
  );
  const renderRow = (work) =>
    previewRow(work, saved.get(work.workno), esc, icon);
  if (view.tab === "bookmarks") {
    return (
      `<h2>预告收藏 · ${saved.size}</h2>` +
      ([...saved.values()].map((entry) => renderRow(entry.work)).join("") ||
        '<p class="calendar-empty">在发售预告中点心形图标，开售后会在这里提醒你。</p>')
    );
  }
  const { dated, pending, counts } = schedule(view.works.values(), {
    ...view,
    follows: personal.follows,
  });
  const { selected } = view;
  const works = selected
    ? dated.filter((work) => work.release_date === selected)
    : dated;
  const status = view.failures
    .map(
      (failure) =>
        `<p role="alert">${PERIODS[failure.season]}第 ${failure.page} 页加载失败 · ${esc(failure.message)}</p>`,
    )
    .join("");
  const pendingList =
    !selected && pending.length
      ? `<h2>具体日期待定 · ${pending.length} 部</h2>${pending.map(renderRow).join("")}`
      : "";
  let empty = view.onlyFollowing ? "暂无关注的社团或声优预告" : "暂无音声预告";
  if (view.failures.length) empty = "部分预告加载失败，请重试。";
  if (view.loading) empty = "正在加载音声预告…";
  return `<div class="calendar-body">
    <section>${monthGrid(view, counts, icon)}
      <div class="calendar-status" role="status">
        ${view.loading ? "正在读取 DLsite 预告…" : ""}
        ${view.skipped ? `已跳过 ${view.skipped} 条格式异常的预告` : ""}
        ${status}
      </div>
    </section>
    <section class="calendar-list" aria-busy="${view.loading}">
      <div class="calendar-controls">
        <h2>${selected || "即将发售"} · ${works.length} 部</h2>
        ${selected ? '<button type="button" data-calendar="all">查看整月</button>' : ""}
      </div>
      ${works.map(renderRow).join("")}${pendingList}
      ${!works.length && !pendingList ? `<p class="calendar-empty">${empty}</p>` : ""}
    </section>
  </div>`;
}

function followList(follows, esc) {
  return (
    `<h2>关注的社团与声优 · ${follows.length}</h2>` +
    (follows
      .map(
        (item) => `<article class="calendar-row">
      <button type="button" class="calendar-item" data-calendar="browse" data-value="${esc(item.id)}">
        <span class="calendar-copy"><small>${ORIGINS[item.source]} · ${CREDIT[item.kind]}</small>
          <strong>${esc(item.name)}</strong></span>
      </button>
      <button type="button" data-calendar="unfollow" data-value="${esc(item.id)}">取消关注</button>
    </article>`,
      )
      .join("") ||
      '<p class="calendar-empty">在作品详情或筛选结果中关注社团和声优，就能在这里查看他们的新作。</p>')
  );
}

function updateList(view, personal, unread, esc, icon) {
  const follows = new Map(personal.follows.map((item) => [item.id, item]));
  const allowed =
    follows.size ||
    personal.bookmarks.some((entry) =>
      visibleLibraryWork(entry.work, view.age),
    );
  const rows = [];
  for (const [key, entry] of unread) {
    const credits =
      entry.followIds
        .map((id) => follows.get(id))
        .map((item) => CREDIT[item.kind] + " " + item.name)
        .join("、") || "收藏的预告已发售";
    const date = entry.release_date ? " · " + entry.release_date : "";
    const label = `<span class="calendar-copy">
      <small>${ORIGINS[entry.source]}${date} · ${entry.workno}</small>
      <strong>${esc(entry.title)}</strong><small>${esc(credits)}</small></span>`;
    const action =
      entry.source === "dlsite"
        ? `<a href="${productURL(entry, true)}" target="_blank" rel="noopener noreferrer" class="calendar-item">${label}${icon("external")}</a>`
        : `<button type="button" class="calendar-item" data-calendar="open" data-value="${key}">${label}</button>`;
    rows.push(`<article class="calendar-row">${action}
      <button type="button" data-calendar="read" data-value="${key}">标为已读</button>
    </article>`);
  }
  return `<div class="calendar-controls">
      <button type="button" data-calendar="check" ${!allowed || view.checking ? "disabled" : ""}>
        ${view.checking ? "正在检查…" : "检查更新"}
      </button>
      ${rows.length ? '<button type="button" data-calendar="read-all">全部已读</button>' : ""}
    </div>
    ${view.failedChecks ? `<p class="calendar-status" role="status">${view.failedChecks} 项查询失败，稍后可重新检查。</p>` : ""}
    ${rows.join("") || '<p class="calendar-empty">暂无未读的新作提醒</p>'}`;
}

function loadData(key) {
  const raw = localStorage.getItem(key);
  return raw === null
    ? { bookmarks: [], follows: [], updates: [] }
    : validateCalendarData(JSON.parse(raw));
}

function sameCredit(item, credit) {
  return (
    item.source === credit.source &&
    item.kind === credit.kind &&
    item.name.toLowerCase() === credit.name.toLowerCase()
  );
}

function followButtons(ctx, personal) {
  function insert(anchor, credit, compact) {
    let button = anchor.nextElementSibling;
    if (!button?.matches("[data-calendar=follow]")) {
      button = document.createElement("button");
      button.type = "button";
      button.className = "calendar-follow";
      button.dataset.calendar = "follow";
      anchor.after(button);
    }
    button.dataset.value = JSON.stringify(credit);
    const active = personal.follows.some((item) => sameCredit(item, credit));
    const label = (active ? "取消关注" : "关注") + CREDIT[credit.kind];
    button.setAttribute("aria-pressed", String(active));
    button.setAttribute("aria-label", label + " " + credit.name);
    button.title = label + " " + credit.name;
    if (compact) button.innerHTML = ctx.icon(active ? "check" : "plus");
    else button.textContent = label;
  }
  const source = document.getElementById("filter-source")?.value;
  if (source === "asmrone" || source === "asmr18") {
    for (const kind of Object.keys(CREDIT)) {
      const select = document.getElementById("filter-" + kind);
      const option = select?.selectedOptions[0];
      if (!option?.value) continue;
      const name =
        source === "asmrone" ? option.value : option.textContent.trim();
      const archive = source === "asmr18" ? option.value : "";
      insert(
        select.closest(".dropdown") ?? select,
        { kind, name, source, archive, maker: "" },
        false,
      );
    }
  }
  const detail = ctx.state.detail;
  if (!detail) return;
  const origin =
    detail.live_source ||
    (detail.asmr18_source_url && !detail.asmrone_id ? "asmr18" : "asmrone");
  for (const link of document.querySelectorAll(
    '.drawer-header [data-action="filter-circle"], .drawer-header [data-action="filter-va"]',
  )) {
    const kind = link.dataset.action.slice(7);
    const name = link.dataset.val?.trim();
    if (!name) continue;
    const maker =
      kind === "circle" && /^RG(?:\d{5}|\d{8})$/.test(detail.circle_id)
        ? detail.circle_id
        : "";
    insert(link, { kind, name, source: origin, archive: "", maker }, true);
  }
}

/** Connect calendar pages, account-scoped reminders and creator controls. */
export function initCalendar(ctx) {
  const { esc, icon, notify, api } = ctx;
  const key = "otoha.calendar.v1." + ctx.userId;
  let personal;
  let unavailable = false;
  try {
    personal = loadData(key);
  } catch (error) {
    console.warn("无法读取关注与预告收藏", error.name);
    unavailable = true;
    personal = { bookmarks: [], follows: [], updates: [] };
    notify("无法读取关注与预告收藏，本次修改仅在此页面有效。", {
      tone: "error",
    });
  }
  const cache = new CalendarCache();
  const today = releaseDay();
  const view = {
    tab: "schedule",
    age: "general",
    today,
    month: today.slice(0, 7),
    section: "home",
    selected: "",
    onlyFollowing: false,
    loading: false,
    failures: [],
    skipped: 0,
    works: new Map(),
    checking: false,
    failedChecks: 0,
  };
  const preview = document.createElement("dialog");
  preview.className = "calendar-preview";
  preview.setAttribute("aria-labelledby", "preview-title");
  preview.addEventListener("click", (event) => {
    if (event.target !== preview) return;
    // Both the backdrop and the dialog's padding target the dialog.
    const bounds = preview.getBoundingClientRect();
    if (
      event.clientX < bounds.left ||
      event.clientX >= bounds.right ||
      event.clientY < bounds.top ||
      event.clientY >= bounds.bottom
    ) {
      preview.close();
    }
  });
  document.body.append(preview);
  let previewWork;
  let request;
  let pendingCheck = false;

  function change(edit) {
    const next = unavailable ? structuredClone(personal) : loadData(key);
    edit(next);
    if (!unavailable) {
      const serialized = JSON.stringify(validateCalendarData(next));
      if (serialized !== localStorage.getItem(key))
        localStorage.setItem(key, serialized);
    }
    personal = next;
  }

  function report(error) {
    console.warn("日历操作失败", error.name);
    const message =
      error.name === "QuotaExceededError"
        ? "浏览器存储空间不足，修改未保存。"
        : error.message;
    notify(message, { tone: "error" });
  }

  function render() {
    const unread = notices(personal, view.age);
    const nav = document.querySelector('[data-nav-tab="calendar"]');
    if (nav) {
      if (unread.size) nav.dataset.unread = String(unread.size);
      else delete nav.dataset.unread;
      nav.title = unread.size
        ? `发售日历 · ${unread.size} 条新作提醒`
        : "发售日历";
      nav.setAttribute("aria-label", nav.title);
    }
    const root = document.getElementById("calendar-content");
    if (!root) return;
    const tabs = Object.entries(SECTIONS)
      .map(
        ([id, name]) =>
          `<button type="button" data-calendar="tab" data-value="${id}" aria-pressed="${view.tab === id}">
        ${name}${id === "updates" && unread.size ? " · " + unread.size : ""}
      </button>`,
      )
      .join("");
    let content;
    if (view.tab === "updates")
      content = updateList(view, personal, unread, esc, icon);
    else if (view.tab === "follows")
      content = followList(personal.follows, esc);
    else content = releaseList(view, personal, esc, icon);
    const focused = root.contains(document.activeElement)
      ? document.activeElement.dataset
      : null;
    root.innerHTML = `<nav class="calendar-tabs" aria-label="发售日历">${tabs}</nav>${content}`;
    if (focused?.calendar) {
      const replacement = [...root.querySelectorAll("[data-calendar]")].find(
        (node) =>
          node.dataset.calendar === focused.calendar &&
          node.dataset.value === focused.value,
      );
      replacement?.focus({ preventScroll: true });
    }
  }

  function requestJSON(path, params, signal) {
    const timeout = AbortSignal.timeout(REQUEST_TIMEOUT_MS);
    return api(path + "?" + new URLSearchParams(params), {
      signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
      cache: "no-store",
    });
  }

  async function load(refresh = false) {
    request?.abort();
    request = new AbortController();
    const { age, month, section, today } = view;
    view.works = new Map();
    await cache.load(
      { age, month, section, today },
      {
        refresh,
        signal: request.signal,
        read: ({ age, month, section, season, page }, signal) =>
          requestJSON(
            "/api/calendar",
            { age, month, section, season, page },
            signal,
          ),
        onLoaded(works) {
          if (!personal.bookmarks.length) return;
          try {
            change((data) => refreshBookmarks(data.bookmarks, works));
          } catch (error) {
            report(error);
          }
        },
        publish(results) {
          Object.assign(view, results);
          render();
        },
      },
    );
  }

  async function check(force = false) {
    if (
      document.hidden ||
      (!personal.bookmarks.length && !personal.follows.length)
    )
      return;
    if (view.checking) {
      pendingCheck = true;
      return;
    }
    view.checking = true;
    render();
    try {
      view.failedChecks = await checkReminders(personal, {
        now: Date.now(),
        age: view.age,
        force,
        read: (endpoint, params) =>
          requestJSON("/api/calendar/" + endpoint, params),
        change,
      });
    } finally {
      view.checking = false;
      render();
      if (pendingCheck) {
        pendingCheck = false;
        check().catch(report);
      }
    }
  }

  function findWork(workno) {
    if (preview.open && previewWork?.workno === workno) return previewWork;
    if (view.tab === "schedule") return view.works.get(workno);
    return personal.bookmarks.find((item) => item.work.workno === workno)?.work;
  }

  function openPreview(work) {
    previewWork = work;
    const entry = personal.bookmarks.find(
      (item) => item.work.workno === work.workno,
    );
    const released = Boolean(entry?.released);
    preview.innerHTML = `<div class="calendar-controls">
      <span class="mono">${work.workno} · ${AGES[work.age_category]}</span>
      <button type="button" class="icon-button" data-calendar="close" aria-label="关闭预告">${icon("close")}</button>
      </div>
      ${work.cover ? `<img src="${esc(work.cover)}" alt="" referrerpolicy="no-referrer"/>` : ""}
      <h2 id="preview-title">${esc(work.title)}</h2>
      <p>${esc([work.circle, ...work.actors].filter(Boolean).join(" · "))}</p>
      <p>${released ? "已发售" : "预计 " + releaseLabel(work) + " · 日本时间"}</p>
      <div class="calendar-controls">
        <button type="button" class="primary" data-calendar="save" data-value="${work.workno}">
          ${entry ? "取消收藏" : "收藏预告"}
        </button>
        <a class="dlsite-link" href="${productURL(work, released)}" target="_blank" rel="noopener noreferrer">在 DLsite 查看 ${icon("external")}</a>
      </div>
      <p>${esc(work.description)}</p>`;
    preview.append(createIntroduction(work.workno, work.section, !released));
    preview.showModal();
    preview.scrollTop = 0;
  }

  function updateMonth(month, selected = "") {
    view.month = month;
    view.selected = selected;
    return load();
  }

  function updateFilter(name, value) {
    const url = new URL(location.href);
    if (name === "age") {
      url.searchParams.set("calendar_age", value);
      url.searchParams.set("calendar_store", storeForAge(value, view.section));
    } else {
      url.searchParams.set("calendar_store", value);
    }
    history.replaceState(history.state, "", url);
    syncPage();
    if (name === "age") check().catch(report);
  }

  async function onAction(button) {
    const { calendar: action, value } = button.dataset;
    const months = releaseMonths(view.today);
    switch (action) {
      case "tab": {
        if (value === view.tab) return;
        request?.abort();
        view.tab = value;
        const url = new URL(location.href);
        url.searchParams.set("section", value);
        history.replaceState(history.state, "", url);
        if (value === "schedule") await load();
        else render();
        return;
      }
      case "load":
        return load(!view.failures.length);
      case "previous":
        return updateMonth(months[months.indexOf(view.month) - 1]);
      case "next":
        return updateMonth(months[months.indexOf(view.month) + 1]);
      case "today":
        return updateMonth(months[0], view.today);
      case "day":
        view.selected = view.selected === value ? "" : value;
        break;
      case "all":
        view.selected = "";
        break;
      case "following":
        view.onlyFollowing = !view.onlyFollowing;
        break;
      case "preview":
        return openPreview(findWork(value));
      case "close":
        return preview.close();
      case "save": {
        const work = findWork(value);
        change((data) => {
          const index = data.bookmarks.findIndex(
            (item) => item.work.workno === value,
          );
          if (index >= 0) data.bookmarks.splice(index, 1);
          else
            data.bookmarks.unshift({
              id: newId(),
              work,
              released: false,
              unread: false,
              checkedAt: null,
            });
        });
        if (preview.open) preview.close();
        check().catch(report);
        break;
      }
      case "unfollow":
        change((data) => unfollow(data, value));
        followButtons(ctx, personal);
        break;
      case "follow": {
        const credit = JSON.parse(value);
        change((data) => {
          const item = data.follows.find((entry) => sameCredit(entry, credit));
          if (item) unfollow(data, item.id);
          else
            data.follows.unshift({ ...credit, id: newId(), checkpoints: {} });
        });
        followButtons(ctx, personal);
        check().catch(report);
        break;
      }
      case "browse": {
        const follow = personal.follows.find((item) => item.id === value);
        const params = new URLSearchParams({
          source: follow.source,
          age: view.age,
        });
        if (follow.source === "asmr18" && follow.archive)
          params.set(follow.kind, follow.archive);
        else {
          params.set(follow.kind, follow.name);
          params.set("facet_label", "1");
        }
        return ctx.requestPage("/?" + params, { navigate: true });
      }
      case "check":
        return check(true);
      case "open": {
        const item = notices(personal, view.age).get(value);
        return ctx.openWorkDrawer(item.workno, {
          age: view.age,
          liveSource: item.source,
          liveCategory: item.category,
        });
      }
      case "read":
      case "read-all": {
        const shown = notices(personal, view.age);
        if (action === "read")
          change((data) =>
            acknowledge(data, new Map([[value, shown.get(value)]])),
          );
        else change((data) => acknowledge(data, shown));
        break;
      }
    }
    render();
  }

  function syncPage() {
    request?.abort();
    if (preview.open) preview.close();
    const params = new URLSearchParams(location.search);
    view.age =
      new URLSearchParams(ctx.state.browseQuery).get("age") ?? "general";
    const picker = document.querySelector('[data-calendar-select="age"]');
    if (picker) {
      const age = params.get("calendar_age");
      if ([...picker.options].some((option) => option.value === age))
        view.age = age;
      picker.value = view.age;
      document.querySelector("[data-calendar-today]").textContent =
        "日本时间 · " + view.today;
    }
    view.section = storeForAge(view.age, params.get("calendar_store"));
    const section = params.get("section");
    view.tab = Object.hasOwn(SECTIONS, section) ? section : "schedule";
    followButtons(ctx, personal);
    if (picker && view.tab === "schedule") load().catch(report);
    else render();
  }

  function updateDay() {
    if (document.hidden) return;
    const next = releaseDay();
    if (next !== view.today) {
      view.today = next;
      if (view.month < next.slice(0, 7)) view.month = next.slice(0, 7);
      if (view.selected < next) view.selected = "";
      syncPage();
    }
    check().catch(report);
  }

  function scheduleMidnight() {
    const midnight = Date.parse(releaseDay() + "T00:00:00+09:00") + 86_400_000;
    setTimeout(
      () => {
        updateDay();
        scheduleMidnight();
      },
      Math.max(1, midnight - Date.now()),
    );
  }

  document.addEventListener("click", (event) => {
    const button = event.target.closest("button[data-calendar]");
    if (button) onAction(button).catch(report);
  });
  document.addEventListener("change", (event) => {
    const { calendarSelect } = event.target.dataset;
    if (calendarSelect === "age" || calendarSelect === "section")
      updateFilter(calendarSelect, event.target.value);
    else if (calendarSelect === "month")
      updateMonth(event.target.value).catch(report);
  });
  document.addEventListener("htmx:afterSwap", ({ detail }) => {
    if (detail.target.id === "drawer-region") followButtons(ctx, personal);
    if (detail.target.id === "page-content") syncPage();
  });
  document.addEventListener("htmx:historyRestore", syncPage);
  document.addEventListener("visibilitychange", updateDay);
  window.addEventListener("online", updateDay);
  window.addEventListener("storage", (event) => {
    if (event.key !== key) return;
    try {
      personal = loadData(key);
      followButtons(ctx, personal);
      render();
    } catch (error) {
      report(error);
    }
  });
  syncPage();
  check().catch(report);
  setInterval(updateDay, CHECK_MS);
  scheduleMidnight();
}
