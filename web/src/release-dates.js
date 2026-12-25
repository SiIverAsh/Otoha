import { enrichSavedWork } from "./library.js";

const cacheLimit = 256;
const timeout = 6_000;
const targets = [
  '.work-card-open[data-live-source="asmr18"]',
  'tr[data-work-card][data-live-source="asmr18"]',
  '.playlist-track-play[data-action="open-work"][data-live-source="asmr18"]',
  ".drawer[data-detail]",
].join(",");

function releaseTime(date) {
  const time = document.createElement("time");
  time.className = "work-release-date";
  time.dateTime = date;
  time.textContent = date;
  time.title = "发售日";
  return time;
}

function updateFavorite(button, summary, date) {
  if (!button) return;
  const work = JSON.parse(button.dataset.work);
  work.release_date ||= date;
  work.live_source = summary.live_source;
  work.live_category = summary.live_category;
  work.cover_url ||= summary.cover_url;
  button.dataset.work = JSON.stringify(work);
}

function releaseTarget(element, ctx) {
  const { workno } = element.dataset;
  if (!/^RJ(?:\d{6}|\d{8})$/.test(workno)) return null;
  if (element.matches(".drawer")) {
    const work = JSON.parse(element.dataset.detail);
    const favorite = element.querySelector(".drawer-toolbar [data-work]");
    if (work.live_source) updateFavorite(favorite, work, work.release_date);
    if (work.live_source !== "asmr18") return null;
    return {
      workno,
      date: work.release_date,
      show(date) {
        if (work.release_date) return;
        work.release_date = date;
        element.dataset.detail = JSON.stringify(work);
        if (
          ctx.state.detail?.live_source === "asmr18" &&
          ctx.state.detail.workno === workno
        ) {
          ctx.state.detail.release_date ||= date;
        }
        updateFavorite(favorite, work, date);
        const row = document.createElement("div");
        const title = document.createElement("dt");
        title.textContent = "发售";
        const value = document.createElement("dd");
        value.append(releaseTime(date));
        row.append(title, value);
        element.querySelector(".drawer-meta").append(row);
      },
    };
  }
  if (element.matches(".work-card-open")) {
    const favorite = element.closest(".work-card").querySelector("[data-work]");
    const work = JSON.parse(favorite.dataset.work);
    return {
      workno,
      date: work.release_date,
      show(date) {
        updateFavorite(favorite, work, date);
        const body = element.querySelector(".work-card-body");
        if (!body.querySelector(".work-release-date"))
          body.append(releaseTime(date));
      },
    };
  }
  const cell = element.querySelector("td[data-release-date]");
  const holder = cell || element;
  return {
    workno,
    date: holder.dataset.releaseDate,
    show(date) {
      if (holder.dataset.releaseDate) return;
      holder.dataset.releaseDate = date;
      if (cell) cell.textContent = date;
      else
        holder
          .querySelector(".playlist-track-meta small")
          .prepend(releaseTime(date), " · ");
    },
  };
}

/** Look up only missing dates in the viewport. Pause on background tabs
 * and cancel a pending lookup when its last visible card goes away. */
export function initReleaseDates(ctx) {
  const cache = new Map();
  const visible = new Map();
  const mounted = new Map();
  let current;

  function remember(workno, date) {
    cache.delete(workno);
    cache.set(workno, date);
    if (cache.size > cacheLimit) cache.delete(cache.keys().next().value);
  }
  for (const work of ctx.getFavorites()) {
    if (work.live_source === "asmr18" && work.release_date)
      remember(work.workno, work.release_date);
  }

  function publish(workno, date, save) {
    if (save) remember(workno, date);
    for (const [element, item] of visible) {
      if (item.workno !== workno) continue;
      visible.delete(element);
      observer.unobserve(element);
      if (date && element.isConnected) item.show(date);
    }
    if (date && save)
      enrichSavedWork({ workno, live_source: "asmr18", release_date: date });
  }

  async function drain() {
    if (current) {
      const stillNeeded = [...visible.values()].some(
        ({ workno }) => workno === current.workno,
      );
      if (document.hidden || !stillNeeded) current.controller.abort();
      return;
    }
    while (visible.size && !document.hidden) {
      const { workno } = visible.values().next().value;
      const save = !ctx.state.player.incognito;
      if (cache.has(workno)) {
        publish(workno, cache.get(workno), save);
        continue;
      }
      const controller = new AbortController();
      current = { controller, workno };
      const signal = AbortSignal.any([
        controller.signal,
        AbortSignal.timeout(timeout),
      ]);
      try {
        const result = await ctx.api("/api/works/" + workno + "/release-date", {
          signal,
        });
        if (signal.aborted) continue;
        if (
          result.workno !== workno ||
          !/^(?:\d{4}-\d{2}-\d{2})?$/.test(result.release_date)
        ) {
          throw new Error("发售日期与作品不匹配");
        }
        publish(
          workno,
          result.release_date,
          save && !ctx.state.player.incognito,
        );
      } catch (error) {
        if (controller.signal.aborted) continue;
        // Transient failures do not poison the cache. A later visit
        // to this card will retry it, without blocking the next work.
        for (const [element, item] of visible) {
          if (item.workno === workno) visible.delete(element);
        }
        console.warn("暂时无法补全发售日期", error.name);
      } finally {
        current = null;
      }
    }
  }

  function updateQueue() {
    drain().catch((error) => ctx.notify(error.message, { tone: "error" }));
  }

  const observer = new IntersectionObserver((entries) => {
    for (const entry of entries) {
      if (
        entry.isIntersecting &&
        entry.target.isConnected &&
        !entry.target.closest("[hidden]")
      ) {
        visible.set(entry.target, mounted.get(entry.target));
      } else {
        visible.delete(entry.target);
      }
    }
    updateQueue();
  });

  function mount(element) {
    if (mounted.has(element)) return;
    const item = releaseTarget(element, ctx);
    if (!item) return;
    mounted.set(element, item);
    if (item.date) {
      item.show(item.date);
      publish(item.workno, item.date, !ctx.state.player.incognito);
    } else {
      observer.observe(element);
    }
  }

  function scan(root) {
    if (root.matches(targets)) mount(root);
    for (const element of root.querySelectorAll(targets)) mount(element);
  }
  const changes = new MutationObserver((records) => {
    for (const record of records) {
      for (const node of record.addedNodes) {
        if (node.nodeType === Node.ELEMENT_NODE && node.isConnected) scan(node);
      }
    }
    if (records.some((record) => record.removedNodes.length)) {
      for (const element of mounted.keys()) {
        if (element.isConnected) continue;
        observer.unobserve(element);
        visible.delete(element);
        mounted.delete(element);
      }
    }
    updateQueue();
  });
  for (const region of document.querySelectorAll(
    "#page-content, #drawer-region",
  )) {
    changes.observe(region, { subtree: true, childList: true });
    scan(region);
  }
  document.addEventListener("visibilitychange", updateQueue);
}
