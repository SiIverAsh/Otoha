const cacheLimit = 180;
const seriesLookupConcurrency = 3;

function normalized(text) {
  return text.normalize("NFKC").trim().toLowerCase().replace(/\s+/gu, " ");
}

/** Identify a series by a unique normalized title. */
export function matchSeries(name, options) {
  const matches = new Map();
  const target = normalized(name);
  for (const option of options) {
    if (target && normalized(option.name) === target)
      matches.set(option.id, option);
  }
  return matches.size === 1 ? matches.values().next().value : null;
}

function facetName(name, kind) {
  const text = normalized(name);
  if (kind !== "tag") return text;
  if (text === "掏耳") return "耳かき";
  if (text === "耳语" || text === "耳語") return "ささやき";
  return text;
}

/** Preserve native identifiers, refusing ambiguous translated names. */
export function matchFacet(name, kind, source, options) {
  const wanted = facetName(name, kind);
  const matches = new Set();
  for (const { Name, Value } of options) {
    const labels =
      source === "asmrone" && kind === "tag" ? [Name, Value] : [Name];
    if (wanted && labels.some((label) => facetName(label, kind) === wanted)) {
      matches.add(Value);
    }
  }
  return matches.size === 1 ? matches.values().next().value : null;
}

/** Preserve existing compatible facets when concentrating on a series. */
export function seriesParameters(current, source, series) {
  const params = new URLSearchParams(current);
  if (params.get("source") && params.get("source") !== source) {
    for (const key of [
      "category",
      "circle",
      "va",
      "tag",
      "extra_tag",
      "storage_id",
      "facet_label",
      "subtitle_only",
      "q",
    ]) {
      params.delete(key);
    }
  }
  params.set("source", source);
  for (const key of ["page", "series", "series_section", "series_name"])
    params.delete(key);
  if (series) {
    params.set("series", series.id);
    params.set("series_name", series.name);
    params.set("series_section", series.section);
    params.set("sort_by", "release_date");
  }
  return params;
}

function seriesOption(work) {
  if (!work.series_id || !work.series_name) return null;
  if (work.live_source === "asmrone" && !/^SRI[0-9]+$/.test(work.series_id))
    return null;
  return {
    id: work.series_id,
    name: work.series_name,
    section: sectionFor(work),
  };
}

/** Resolve the appropriate edition storefront, including BJ and VJ. */
export function sectionFor(work) {
  if (work.workno.startsWith("BJ")) return "books";
  if (work.workno.startsWith("VJ"))
    return work.age_category === 1 ? "soft" : "pro";
  return work.age_category === 1 ? "home" : "maniax";
}

function cardWorks() {
  const selector =
    "#page-content > .card-grid, #page-content .works-table, .series-album > .card-grid";
  return [...document.querySelectorAll(selector)].flatMap((grid) => {
    return [...grid.querySelectorAll("[data-work-card]")].map((card) => {
      const {
        workno,
        liveSource,
        liveCategory,
        series,
        seriesName,
        ageCategory,
      } = (
        card.matches("[data-workno]")
          ? card
          : card.querySelector("[data-action=open-work]")
      ).dataset;
      return {
        workno,
        live_source: liveSource,
        live_category: liveCategory,
        age_category: Number(ageCategory),
        series_id: series,
        series_name: seriesName,
      };
    });
  });
}

function optionFromIndex(item) {
  return { id: item.Value, name: item.Label, section: "home" };
}

function createButton(label, action) {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = label;
  button.addEventListener("click", action);
  return button;
}

async function browse(ctx, source, series, dialog) {
  const current = new URLSearchParams(
    ctx.state.tab === "works" ? location.search : ctx.state.browseQuery,
  );
  if (!current.has("source")) {
    current.set(
      "source",
      new URLSearchParams(ctx.state.browseQuery).get("source") || "all",
    );
  }
  const params = seriesParameters(current, source, series);
  if (series?.category) params.set("category", series.category);
  try {
    await ctx.requestPage("/?" + params, { navigate: true });
    dialog?.close();
    document.querySelector('.drawer [data-action="close-drawer"]')?.click();
  } catch (error) {
    ctx.notify(error.message, { tone: "error" });
  }
}

function activeSeries() {
  const filters = document.getElementById("catalog-filters");
  const value = (name) => filters.elements.namedItem(name)?.value;
  const id = value("series");
  return id
    ? { id, name: value("series_name") || id, section: value("series_section") }
    : null;
}

function seriesAlbum(series) {
  const grid = document.querySelector("#page-content > .card-grid");
  if (!grid) return;
  const album = document.createElement("details");
  album.className = "series-album";
  album.open = true;
  const title = document.createElement("summary");
  title.textContent = series.name + " · 本页 " + grid.childElementCount + " 部";
  grid.before(album);
  album.append(title, grid);
}

/** Mount the archive picker on the active HTMX page, with bounded lookups. */
export function initSeries(ctx) {
  const seen = new Map();
  const indexed = new Map();
  const age = () =>
    new URLSearchParams(ctx.state.browseQuery).get("age") ?? "general";
  const cacheKey = (work) =>
    [age(), work.live_source, work.live_category, work.workno].join(":");
  function remember(work) {
    if (!work.live_source || ctx.state.player.incognito) return;
    const key = cacheKey(work);
    const option = seriesOption(work) || seen.get(key);
    seen.delete(key);
    seen.set(key, option);
    if (seen.size > cacheLimit) seen.delete(seen.keys().next().value);
  }

  async function findPublished(work, signal) {
    const query = new URLSearchParams({
      source: "asmrone",
      section: sectionFor(work),
      age: age(),
    });
    const path =
      "/api/works/" + encodeURIComponent(work.workno) + "/credits?" + query;
    try {
      const result = await ctx.api(path, { signal });
      return { ...work, ...result, age_category: work.age_category };
    } catch (error) {
      if (error.status === 404) return work;
      throw error;
    }
  }

  async function sourceSeries(signal, refresh = false) {
    if (!refresh && indexed.has("asmr18")) return indexed.get("asmr18");
    const list = await ctx.api("/api/discovery/series", { signal });
    const options = list.map(optionFromIndex);
    if (!signal.aborted) indexed.set("asmr18", options);
    return options;
  }

  function pick(source, selected) {
    const dialog = document.createElement("dialog");
    dialog.className = "work-dialog series-picker";
    dialog.setAttribute("aria-label", "选择系列");
    dialog.innerHTML =
      '<header><h2>选择系列</h2></header><input type="search" aria-label="搜索系列" placeholder="搜索系列" autofocus>' +
      '<p role="status"></p><div class="work-series-list"></div>';
    const header = dialog.querySelector("header");
    const status = dialog.querySelector('[role="status"]');
    const search = dialog.querySelector("input");
    const list = dialog.querySelector(".work-series-list");
    const controller = new AbortController();
    const choices = new Map();
    const add = (option) => {
      if (option) choices.set(option.id, option);
    };
    const prefix = [age(), source, ""].join(":");
    if (!ctx.state.player.incognito) {
      for (const [key, option] of seen) {
        if (key.startsWith(prefix)) add(option);
      }
    }
    add(selected);
    const works = cardWorks().filter((work) => work.live_source === source);
    for (const work of works) add(seriesOption(work));

    function draw() {
      const term = normalized(search.value);
      const options = [...choices.values()].filter(({ name }) =>
        normalized(name).includes(term),
      );
      list.replaceChildren(
        ...options
          .sort((a, b) => a.name.localeCompare(b.name))
          .map((option) => {
            const select = createButton(option.name, () =>
              browse(ctx, source, option, dialog),
            );
            select.setAttribute(
              "aria-pressed",
              String(option.id === selected?.id),
            );
            select.title = option.id;
            return select;
          }),
      );
    }

    async function discover(refresh = false) {
      let failures = 0;
      status.textContent =
        source === "asmrone" ? "正在读取本页作品的系列…" : "正在读取系列索引…";
      const signal = controller.signal;
      if (source === "asmr18") {
        try {
          for (const option of await sourceSeries(signal, refresh)) add(option);
        } catch {
          failures++;
        }
      } else {
        const waiting = works.filter(
          (work) =>
            !seriesOption(work) && (refresh || !seen.has(cacheKey(work))),
        );
        async function next() {
          while (waiting.length && !signal.aborted) {
            const work = waiting.shift();
            try {
              const result = await findPublished(work, signal);
              if (signal.aborted) return;
              remember(result);
              add(seriesOption(result));
              if (result.series_id) draw();
            } catch {
              failures++;
            }
          }
        }
        await Promise.all(
          Array.from({ length: seriesLookupConcurrency }, next),
        );
      }
      if (signal.aborted) return;
      draw();
      status.textContent =
        (source === "asmrone" ? "已发现 " : "索引与已发现 ") +
        choices.size +
        " 个系列";
      if (failures)
        status.append(createButton("重试未读到的资料", () => discover()));
      else status.append(createButton("刷新", () => discover(true)));
    }
    if (selected)
      header.append(
        createButton("清除系列", () => browse(ctx, source, null, dialog)),
      );
    header.append(createButton("关闭", () => dialog.close()));
    dialog.addEventListener(
      "close",
      () => {
        controller.abort();
        dialog.remove();
      },
      { once: true },
    );
    dialog.addEventListener("keydown", (event) => {
      if (event.key === "Escape") event.stopPropagation();
    });
    search.addEventListener("input", draw);
    document.body.append(dialog);
    dialog.showModal();
    draw();
    discover().catch((error) => ctx.notify(error.message));
  }

  function sync() {
    const region = document.querySelector("#catalog-filters .filter-options");
    const source = document.getElementById("filter-source")?.value;
    if (!region || !["asmrone", "asmr18"].includes(source)) return;
    region.querySelector("[data-series-control]")?.remove();
    for (const work of cardWorks()) {
      if (seriesOption(work)) remember(work);
    }
    const selected = activeSeries();
    const control = createButton(
      selected ? "系列 · " + selected.name : "选择系列",
      () => pick(source, selected),
    );
    control.dataset.seriesControl = "";
    control.setAttribute("aria-pressed", String(Boolean(selected)));
    region.append(control);
    if (selected) seriesAlbum(selected);
  }
  document.addEventListener("htmx:afterSwap", ({ detail }) => {
    if (detail.target.id === "page-content") sync();
  });
  document.addEventListener("htmx:historyRestore", sync);
  sync();

  function actions(work, signal) {
    const origin = work.live_source || "asmrone";
    const selected = seriesOption(work);
    if (!selected) return [];
    const current = createButton("在发现页筛选", () =>
      browse(
        ctx,
        origin,
        {
          ...selected,
          category: work.live_category,
        },
        current.closest("dialog"),
      ),
    );
    const other = origin === "asmrone" ? "asmr18" : "asmrone";
    const cross = createButton(
      other === "asmr18" ? "查找 ASMR18 同系列" : "查找 ASMR.one 同系列",
      async () => {
        cross.disabled = true;
        try {
          const options =
            other === "asmr18"
              ? await sourceSeries(signal)
              : [
                  seriesOption(
                    await findPublished(
                      {
                        ...work,
                        live_source: other,
                        series_id: "",
                        series_name: "",
                      },
                      signal,
                    ),
                  ),
                ].filter(Boolean);
          if (signal.aborted) return;
          const match = matchSeries(selected.name, options);
          if (!match) {
            ctx.notify("另一音源未找到唯一匹配的系列");
            return;
          }
          await browse(ctx, other, match, cross.closest("dialog"));
        } catch (error) {
          if (!signal.aborted) ctx.notify(error.message, { tone: "error" });
        } finally {
          cross.disabled = false;
        }
      },
    );
    return [current, cross];
  }
  function crossSourceLinks(work, signal) {
    const group = document.createElement("details");
    group.className = "cross-source-links";
    if (!work.live_source) return group;
    const other = work.live_source === "asmrone" ? "asmr18" : "asmrone";
    const summary = document.createElement("summary");
    summary.textContent =
      "在 " + (other === "asmr18" ? "ASMR18" : "ASMR.one") + " 查找";
    group.append(summary);
    const facets = [
      ["circle", work.circle_name?.split(" / ")],
      ["va", work.vas],
      [
        "tag",
        work.tags?.map((tag) => (typeof tag === "string" ? tag : tag.name)),
      ],
    ];
    for (const [kind, names] of facets) {
      for (const name of names || []) {
        const link = createButton(name, async () => {
          link.disabled = true;
          const key = other + ":" + kind;
          try {
            const query = new URLSearchParams({ kind, source: other });
            const options =
              indexed.get(key) ??
              (await ctx.api("/api/discovery/facets?" + query, { signal }));
            if (signal.aborted) return;
            indexed.set(key, options);
            const destination = matchFacet(name, kind, other, options);
            if (!destination) {
              ctx.notify("另一音源未找到唯一匹配的筛选条件");
              return;
            }
            const params = new URLSearchParams(ctx.state.browseQuery);
            params.set("source", other);
            params.set(kind, destination);
            if (other === "asmr18" && work.age_category === 3)
              params.set("category", "boys");
            else params.delete("category");
            await ctx.requestPage("/?" + params, { navigate: true });
            group.closest("dialog")?.close();
            document
              .querySelector('.drawer [data-action="close-drawer"]')
              ?.click();
          } catch (error) {
            if (!signal.aborted) ctx.notify(error.message, { tone: "error" });
          } finally {
            link.disabled = false;
          }
        });
        link.className = "tag-pill";
        group.append(link);
      }
    }
    group.hidden = group.childElementCount === 1;
    return group;
  }
  return { remember, actions, crossSourceLinks };
}
