import { enrichSavedWork, visibleLibraryWork } from "./library.js";
import { loadCandidates, profileFor } from "./recommendations.js";

const CLICK_INTERVAL = 86_400_000;
const MAX_CLICKS = 100;
const MAX_SEARCHES = 20;
const REFERENCE_SIZE = 200;
const PAGE_CACHE_SIZE = 12;
const SOURCES = ["asmrone", "asmr18"];

/** Validate activity before importing a backup or opening a browser profile. */
export function checkActivity(value) {
  if (
    !Array.isArray(value?.clicks) ||
    value.clicks.length > MAX_CLICKS ||
    !value.clicks.every(
      (entry) =>
        typeof entry?.name === "string" &&
        Number.isSafeInteger(entry.time) &&
        entry.time >= 0,
    ) ||
    !Array.isArray(value.searches) ||
    value.searches.length > MAX_SEARCHES ||
    !value.searches.every((query) => typeof query === "string")
  ) {
    throw new TypeError("标签或搜索历史无效");
  }
  return value;
}

/** Multiple visits to one tag within a day count as one signal. */
export function addClicks(previous, names, time) {
  const seen = new Set(
    previous
      .filter(
        (entry) => time >= entry.time && time - entry.time < CLICK_INTERVAL,
      )
      .map((entry) => entry.name),
  );
  const fresh = [...new Set(names)].filter((name) => name && !seen.has(name));
  return [...fresh.map((name) => ({ name, time })), ...previous].slice(
    0,
    MAX_CLICKS,
  );
}

function chooseTags(ctx, record) {
  const params = new URLSearchParams(location.search);
  const current = document.getElementById("filter-tag");
  const selected = new Set(
    [current.value, ...params.getAll("extra_tag")].filter(Boolean),
  );
  const options = [...current.options].filter((option) => option.value);
  const dialog = document.createElement("dialog");
  dialog.className = "tag-picker";
  dialog.setAttribute("aria-label", "多选标签");
  dialog.innerHTML = `<h2>同时包含这些标签</h2>
    <input type="search" aria-label="搜索标签" placeholder="搜索标签" autofocus/>
    <div class="tag-options"></div>
    <form method="dialog" class="settings-actions">
      <button value="apply" class="primary">应用</button>
      <button value="clear" type="button">重置</button>
      <button value="cancel">取消</button>
    </form>`;
  const list = dialog.querySelector(".tag-options");
  const search = dialog.querySelector("input");
  function draw() {
    const query = search.value.trim().toLowerCase();
    list.innerHTML = options
      .filter((option) =>
        (option.textContent + option.value).toLowerCase().includes(query),
      )
      .map(
        (option) =>
          `<button type="button" value="${ctx.esc(option.value)}" aria-pressed="${selected.has(option.value)}">${ctx.esc(option.textContent)}</button>`,
      )
      .join("");
  }
  search.addEventListener("input", draw);
  list.addEventListener("click", ({ target }) => {
    if (!target.matches("button")) return;
    if (!selected.delete(target.value)) selected.add(target.value);
    target.setAttribute("aria-pressed", String(selected.has(target.value)));
  });
  dialog.querySelector('[value="clear"]').onclick = () => {
    selected.clear();
    draw();
  };
  dialog.addEventListener("close", () => {
    dialog.remove();
    if (dialog.returnValue !== "apply") return;
    const [first, ...extra] = selected;
    for (const name of ["tag", "extra_tag", "page"]) params.delete(name);
    params.set("source", document.getElementById("filter-source").value);
    if (first) params.set("tag", first);
    for (const value of extra) params.append("extra_tag", value);
    record(
      options
        .filter(({ value }) => selected.has(value))
        .map(({ textContent }) => textContent),
    );
    ctx
      .requestPage("/?" + params, { navigate: true })
      .catch((error) => ctx.notify(error.message));
  });
  draw();
  document.body.append(dialog);
  dialog.showModal();
}

function recentSearches(form, activity, save) {
  const input = form.querySelector("#search-input");
  const panel = document.createElement("div");
  panel.className = "search-suggestions search-history";
  panel.hidden = true;
  form.append(panel);
  function show() {
    panel.hidden = Boolean(input.value || !activity.searches.length);
    if (panel.hidden) return;
    panel.replaceChildren();
    for (const query of activity.searches) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "search-suggestion";
      button.textContent = query;
      button.onclick = () => {
        input.value = query;
        panel.hidden = true;
        form.requestSubmit();
      };
      const remove = document.createElement("button");
      remove.type = "button";
      remove.className = "icon-button";
      remove.textContent = "×";
      remove.setAttribute("aria-label", "移除搜索记录 " + query);
      remove.onclick = () => {
        activity.searches = activity.searches.filter((item) => item !== query);
        save();
        input.focus();
        show();
      };
      const row = document.createElement("div");
      row.className = "search-history-row";
      row.append(button, remove);
      panel.append(row);
    }
    const clear = document.createElement("button");
    clear.type = "button";
    clear.textContent = "清除搜索记录";
    clear.onclick = () => {
      activity.searches = [];
      save();
      panel.hidden = true;
    };
    panel.append(clear);
  }
  const listener = new AbortController();
  const opts = { signal: listener.signal };
  form.addEventListener(
    "submit",
    () => {
      panel.hidden = true;
      const query = input.value.trim();
      if (!query) return;
      activity.searches = [
        query,
        ...activity.searches.filter((item) => item !== query),
      ].slice(0, MAX_SEARCHES);
      save();
    },
    opts,
  );
  input.addEventListener("focus", show, opts);
  input.addEventListener("click", show, opts);
  input.addEventListener("input", show, opts);
  form.addEventListener(
    "focusout",
    (event) => {
      if (!form.contains(event.relatedTarget)) panel.hidden = true;
    },
    opts,
  );
  form.addEventListener(
    "keydown",
    (event) => {
      if (event.key === "Escape") panel.hidden = true;
    },
    opts,
  );
  return () => {
    listener.abort();
    panel.remove();
  };
}

/** Connect online discovery and local collection navigation to the HTMX shell. */
export function initDiscovery(ctx) {
  const { state, requestPage, notify, api } = ctx;
  const key = `otoha.activity.${ctx.userId}`;
  let activity = { searches: [], clicks: [] };
  try {
    const raw = localStorage.getItem(key);
    if (raw) activity = checkActivity(JSON.parse(raw));
  } catch (error) {
    console.warn("无法读取搜索和标签历史", error.name);
  }
  const pages = new Map();
  const options = new Map();
  const known = new Map();
  let controller, panel, signature, incomplete, form, detach, lastPage;
  const age = () =>
    new URLSearchParams(state.browseQuery).get("age") ?? "general";
  const onError = (error) => notify(error.message, { tone: "error" });
  function save() {
    try {
      localStorage.setItem(key, JSON.stringify(activity));
    } catch (error) {
      console.warn("搜索和标签历史仅在当前会话有效", error.name);
    }
  }
  function record(names) {
    if (state.player.incognito) return;
    activity.clicks = addClicks(activity.clicks, names, Date.now());
    save();
  }

  async function load(signal, target, favorites) {
    const visible = (work) => visibleLibraryWork(work, age());
    const sources = { asmrone: [], asmr18: [] };
    const recent = await api("/api/history/recent?limit=100&age=" + age(), {
      signal,
    });
    const local = [...known.values()].filter(visible);
    const input = {
      favorites,
      known: local,
      clicks: activity.clicks,
      recent: recent.items ?? [],
      sources,
    };
    function display(works) {
      if (signal.aborted) return;
      target.hidden = !works.length && !incomplete;
      target.innerHTML = `<div class="section-heading"><h2>为你推荐</h2>
        ${incomplete ? '<button type="button" data-action="retry-recommendations">补查未加载的推荐</button>' : ""}
        </div>${ctx.renderWorkGrid(works)}`;
    }
    display(profileFor(input, Date.now()).rank(local));
    const lists = await Promise.allSettled(
      SOURCES.map(async (source) => {
        const tags =
          options.get(source) ??
          (await api("/api/discovery/facets?kind=tag&source=" + source, {
            signal,
          }));
        if (!signal.aborted) options.set(source, tags);
        sources[source] = tags;
      }),
    );
    if (signal.aborted) return;
    const profile = profileFor(input, Date.now());
    const remote = await loadCandidates(
      profile,
      async ({ source, tag }, page) => {
        const params = new URLSearchParams({ source, tag, age: age(), page });
        const url = "/api/discovery/works?" + params;
        if (pages.has(url)) return pages.get(url);
        const result = await api(url, { signal });
        if (!signal.aborted) {
          pages.set(url, result);
          if (pages.size > PAGE_CACHE_SIZE)
            pages.delete(pages.keys().next().value);
        }
        return result;
      },
      visible,
    );
    if (signal.aborted) return;
    incomplete =
      remote.incomplete || lists.some((list) => list.status === "rejected");
    display(profile.rank([...local, ...remote.works]));
  }

  function sync() {
    const isPrivate = state.player.incognito;
    const nextForm = isPrivate ? null : document.getElementById("search-form");
    if (nextForm !== form) {
      detach?.();
      form = nextForm;
      detach = form && recentSearches(form, activity, save);
    }
    const page = document.querySelector("[data-page-tab]");
    if (lastPage !== page && !isPrivate) {
      lastPage = page;
      for (const button of document.querySelectorAll(
        "#page-content [data-work]",
      )) {
        const work = JSON.parse(button.dataset.work);
        known.delete(work.workno);
        known.set(work.workno, work);
        if (known.size > REFERENCE_SIZE)
          known.delete(known.keys().next().value);
      }
    }
    const target = document.getElementById("recommendations");
    const favorites = ctx
      .getFavorites()
      .filter((work) => visibleLibraryWork(work, age()));
    const next = JSON.stringify([
      age(),
      isPrivate,
      favorites.map(({ workno }) => workno),
      activity.clicks,
    ]);
    if (target === panel && signature === next) return;
    controller?.abort();
    panel = target;
    signature = next;
    incomplete = false;
    if (!target) return;
    target.hidden = true;
    target.replaceChildren();
    if (isPrivate || (!favorites.length && !activity.clicks.length)) return;
    controller = new AbortController();
    const { signal } = controller;
    load(signal, target, favorites).catch((error) => {
      if (signal.aborted) return;
      incomplete = true;
      target.hidden = false;
      target.innerHTML =
        '<button data-action="retry-recommendations">重新获取推荐</button>';
      onError(error);
    });
  }

  const retry = () => {
    signature = undefined;
    sync();
  };
  document.addEventListener("htmx:afterSwap", ({ detail }) => {
    if (
      detail.target.id !== "drawer-region" ||
      !state.detail ||
      state.player.incognito
    )
      return;
    if (enrichSavedWork(state.detail)) {
      signature = undefined;
      ctx.render();
    }
  });
  window.addEventListener("online", () => {
    if (incomplete && panel) retry();
  });
  document.addEventListener("htmx:configRequest", ({ detail }) => {
    if (state.player.incognito) {
      detail.headers["X-Otoha-Catalog"] = "private";
    } else if (
      detail.elt.closest(".pagination, #catalog-filters, [data-nav-tab]")
    ) {
      detail.headers["X-Otoha-Catalog"] = "reuse";
    }
  });
  function favoritesPage(page, order) {
    const params = new URLSearchParams(location.search);
    params.set("page", page);
    if (order !== undefined) params.set("release_order", order);
    requestPage("/favorites?" + params, { navigate: true }).catch(onError);
  }
  function filterFavorites(query) {
    state.favoriteFilter = query.trim();
    if (new URLSearchParams(location.search).has("page")) favoritesPage(1);
    else ctx.render();
  }
  document.addEventListener("submit", (event) => {
    if (event.target.id === "favorite-filter") {
      event.preventDefault();
      filterFavorites(event.target.elements.keyword.value);
      return;
    }
    if (event.target.id !== "favorite-jump") return;
    event.preventDefault();
    favoritesPage(event.target.elements.page.value);
  });
  document.addEventListener("change", ({ target }) => {
    if (target.id === "favorite-order") favoritesPage(1, target.value);
    if (target.id === "filter-tag" && target.value)
      record([target.selectedOptions[0].textContent]);
  });
  document.addEventListener("click", ({ target }) => {
    const tagLink = target.closest(".quick-tag");
    if (tagLink)
      record([tagLink.querySelector(".facet-name").textContent.trim()]);
    const tag = target.closest('[data-action="filter-tag"]');
    if (tag) record([tag.dataset.val]);
    const button = target.closest("button");
    if (!button) return;
    if (button.dataset.favoritePage) favoritesPage(button.dataset.favoritePage);
    switch (button.dataset.action) {
      case "clear-search":
        activity.searches = [];
        save();
        notify("搜索记录已清除");
        break;
      case "clear-favorite-filter":
        filterFavorites("");
        break;
      case "select-tags":
        chooseTags(ctx, record);
        break;
      case "retry-recommendations":
        retry();
        break;
      case "refresh-catalog":
        options.clear();
        pages.clear();
        requestPage(location.pathname + location.search).catch(onError);
        break;
      case "retry-members":
        requestPage(location.pathname + location.search, {
          catalog: "retry",
        }).catch(onError);
        break;
    }
  });
  sync();
  function clearHistory() {
    activity.searches = [];
    activity.clicks = [];
    known.clear();
    pages.clear();
    save();
    retry();
  }
  return { sync, clearHistory };
}
