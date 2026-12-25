import { visibleLibraryWork } from "./library.js";

const CACHE_MS = 15 * 60_000;
const MAX_PERIODS = 9;
const HISTORY_LIMIT = 512;
const SOURCE_PAGE_LIMIT = 5;
const WORKNO = /^[RBV]J(?:\d{6}|\d{8})$/;
const ARCHIVE = /^(?:[a-zA-Z0-9._~!$&'()*+,;=:@-]|%[\da-fA-F]{2})+$/;
const SEASONS = [1, 11, 21];
const FEEDS = ["source", "maniax", "girls", "bl"];
const SOURCES = ["asmrone", "asmr18"];

export const CHECK_MS = 30 * 60_000;
export const STORES = {
  home: "全年龄",
  maniax: "男性向",
  girls: "女性向",
  bl: "BL",
};
export const PERIODS = { 1: "上旬", 11: "中旬", 21: "下旬" };

const tokyo = new Intl.DateTimeFormat("sv-SE", {
  timeZone: "Asia/Tokyo",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
});

/** Format an instant as the calendar date advertised by DLsite. */
export function releaseDay(now = Date.now()) {
  return tokyo.format(now);
}

/** Return the current month in Japan and the following eleven months. */
export function releaseMonths(today) {
  const date = new Date(today.slice(0, 7) + "-01T00:00:00Z");
  return Array.from({ length: 12 }, () => {
    const month = date.toISOString().slice(0, 7);
    date.setUTCMonth(date.getUTCMonth() + 1);
    return month;
  });
}

function validDate(value) {
  if (typeof value !== "string" || !/^\d{4}-\d{2}-\d{2}$/.test(value))
    return false;
  const date = new Date(value);
  return (
    Number.isFinite(date.getTime()) && date.toISOString().slice(0, 10) === value
  );
}

function nonBlank(value) {
  return typeof value === "string" && value.trim() !== "";
}

function validCover(value) {
  if (value === "") return true;
  if (typeof value !== "string" || !URL.canParse(value)) return false;
  const url = new URL(value);
  return (
    url.origin === "https://img.dlsite.jp" &&
    url.protocol === "https:" &&
    !url.username &&
    !url.password
  );
}

function validWork(work) {
  return (
    nonBlank(work?.workno) &&
    WORKNO.test(work.workno) &&
    nonBlank(work.title) &&
    [0, 1, 2, 3].includes(work.age_category) &&
    (work.release_date === "" || validDate(work.release_date))
  );
}

function validPreview(work) {
  if (
    !validWork(work) ||
    !work.workno.startsWith("RJ") ||
    typeof work.section !== "string" ||
    !Object.hasOwn(STORES, work.section) ||
    !SEASONS.includes(work.season) ||
    typeof work.month !== "string" ||
    !validDate(work.month + "-01") ||
    !validCover(work.cover) ||
    typeof work.description !== "string" ||
    typeof work.circle !== "string" ||
    !(Array.isArray(work.actors) && work.actors.every(nonBlank))
  )
    return false;
  if (!work.release_date) return true;
  const day = Number(work.release_date.slice(8));
  return (
    work.release_date.slice(0, 7) === work.month &&
    work.season === SEASONS.findLast((start) => day >= start)
  );
}

function validTime(value) {
  return Number.isSafeInteger(value) && value >= 0;
}

function validArchive(id) {
  if (id === "") return true;
  return (
    typeof id === "string" &&
    id.length <= 4096 &&
    ARCHIVE.test(id) &&
    id !== "." &&
    id !== ".."
  );
}

function validCheckpoint([feed, point]) {
  if (
    !FEEDS.includes(feed) ||
    !validTime(point?.at) ||
    !Array.isArray(point.seen) ||
    point.seen.length > HISTORY_LIMIT ||
    !point.seen.every((id) => typeof id === "string" && WORKNO.test(id))
  )
    return false;
  if (feed !== "source") return point.latest === "" || validDate(point.latest);
  return (
    typeof point.end === "boolean" &&
    Array.isArray(point.window) &&
    point.window.every((id) => point.seen.includes(id))
  );
}

function validFollow(item) {
  return (
    nonBlank(item?.id) &&
    nonBlank(item.name) &&
    ["circle", "va"].includes(item.kind) &&
    SOURCES.includes(item.source) &&
    validArchive(item.archive) &&
    (item.maker === "" ||
      (item.kind === "circle" && /^RG(?:\d{5}|\d{8})$/.test(item.maker))) &&
    item.checkpoints !== null &&
    typeof item.checkpoints === "object" &&
    !Array.isArray(item.checkpoints) &&
    Object.entries(item.checkpoints).every(validCheckpoint)
  );
}

function validNotice(item, ids) {
  if (
    !validWork(item) ||
    !Array.isArray(item.followIds) ||
    !item.followIds.length ||
    !item.followIds.every((id) => ids.has(id))
  )
    return false;
  if (item.source === "dlsite")
    return ["maniax", "girls", "bl", "aix"].includes(item.section);
  if (item.source === "asmr18")
    return ["allages", "boys", "girls"].includes(item.category);
  return item.source === "asmrone" && item.category === "";
}

/** Check untrusted backups before writing any of the account's settings. */
export function validateCalendarData(value) {
  const { bookmarks, follows, updates } = value ?? {};
  if (
    !Array.isArray(bookmarks) ||
    !Array.isArray(follows) ||
    !Array.isArray(updates) ||
    !follows.every(validFollow) ||
    !bookmarks.every(
      (entry) =>
        nonBlank(entry?.id) &&
        validPreview(entry.work) &&
        typeof entry.unread === "boolean" &&
        typeof entry.released === "boolean" &&
        (!entry.unread || entry.released) &&
        (entry.checkedAt === null || validTime(entry.checkedAt)),
    )
  ) {
    throw new Error("关注或预告收藏格式有误");
  }
  const ids = new Set(follows.map((item) => item.id));
  if (
    ids.size !== follows.length ||
    !updates.every((item) => validNotice(item, ids)) ||
    new Set(bookmarks.map((item) => item.work.workno)).size !==
      bookmarks.length ||
    new Set(updates.map(noticeKey)).size !== updates.length
  ) {
    throw new Error("重复的收藏或无效的新作提醒");
  }
  return { bookmarks, follows, updates };
}

/** Partition visible dates without assigning approximate dates to a day. */
export function schedule(works, { today, age, follows, onlyFollowing }) {
  const normalized = (name) => name.trim().toLowerCase();
  const names = new Set(
    follows.map((item) => item.kind + ":" + normalized(item.name)),
  );
  const dated = [],
    pending = [];
  const counts = new Map();
  for (const work of works) {
    if (!visibleLibraryWork(work, age)) continue;
    if (
      onlyFollowing &&
      !names.has("circle:" + normalized(work.circle)) &&
      !work.actors.some((name) => names.has("va:" + normalized(name)))
    )
      continue;
    if (!work.release_date) {
      pending.push(work);
    } else if (work.release_date >= today) {
      dated.push(work);
      counts.set(work.release_date, (counts.get(work.release_date) ?? 0) + 1);
    }
  }
  dated.sort((a, b) => a.release_date.localeCompare(b.release_date));
  pending.sort((a, b) => a.season - b.season);
  return { dated, pending, counts };
}

/** Keep successful pages while a refresh, retry or cancellation is in flight. */
export class CalendarCache {
  #periods = new Map();

  #prepare(query, refresh) {
    const periods = [];
    const day =
      query.month === query.today.slice(0, 7)
        ? Number(query.today.slice(8))
        : 1;
    for (const season of SEASONS) {
      if (season !== 21 && day >= season + 10) continue;
      const key = [query.month, query.section, season, query.age].join(":");
      let entry = this.#periods.get(key);
      const elapsed = Date.now() - entry?.at;
      if (refresh || !entry || elapsed < 0 || elapsed >= CACHE_MS) {
        const previous = new Map([
          ...(entry?.previous ?? []),
          ...(entry?.works ?? []),
        ]);
        entry = {
          season,
          at: Date.now(),
          previous,
          works: new Map(),
          next: 1,
          skipped: 0,
        };
      }
      this.#periods.delete(key);
      this.#periods.set(key, entry);
      periods.push(entry);
    }
    while (this.#periods.size > MAX_PERIODS) {
      this.#periods.delete(this.#periods.keys().next().value);
    }
    return periods;
  }

  /** Request one page at a time, continuing other periods after an error. */
  async load(query, { read, publish, onLoaded, signal, refresh = false }) {
    const periods = this.#prepare(query, refresh);
    const failures = [];
    const emit = (loading) => {
      const works = new Map();
      let skipped = 0;
      for (const period of periods) {
        for (const [id, work] of period.previous) works.set(id, work);
        for (const [id, work] of period.works) works.set(id, work);
        skipped += period.skipped;
      }
      publish({ works, skipped, failures: [...failures], loading });
    };
    emit(true);
    for (const entry of periods) {
      while (entry.next !== null) {
        if (signal.aborted) return;
        const { season, next: page } = entry;
        let response;
        try {
          response = await read({ ...query, season, page }, signal);
          if (
            !Array.isArray(response?.announcements) ||
            typeof response.has_next !== "boolean" ||
            !Number.isSafeInteger(response.skipped) ||
            response.skipped < 0
          ) {
            throw new Error("预告页格式异常");
          }
          for (const work of response.announcements) {
            work.actors ??= [];
            if (
              !validPreview(work) ||
              work.month !== query.month ||
              work.section !== query.section ||
              work.season !== season
            ) {
              throw new Error("预告条目与请求不符");
            }
          }
        } catch (error) {
          if (signal.aborted) return;
          failures.push({ season, page, message: error.message });
          emit(true);
          break;
        }
        if (signal.aborted) return;
        for (const work of response.announcements) {
          entry.works.set(work.workno, work);
        }
        entry.skipped += response.skipped;
        entry.next = response.has_next ? page + 1 : null;
        if (!response.has_next) {
          entry.previous.clear();
          onLoaded(entry.works);
        }
        emit(true);
      }
    }
    emit(false);
  }
}

function earliest(work) {
  return (
    work.release_date || work.month + "-" + String(work.season).padStart(2, "0")
  );
}

/** A vanished announcement alone is not evidence that a sale has started. */
export function refreshBookmarks(bookmarks, works) {
  for (const entry of bookmarks) {
    const work = works.get(entry.work.workno);
    if (!work || entry.released) continue;
    if (
      entry.work.release_date !== work.release_date ||
      earliest(entry.work) !== earliest(work)
    ) {
      entry.checkedAt = null;
    }
    entry.work = work;
  }
}

function isDue(at, now) {
  return at == null || now < at || now - at >= CHECK_MS;
}

/** Only visible previews within their release window should be checked. */
export function dueBookmarks(bookmarks, { age, now, force }) {
  const today = releaseDay(now);
  return bookmarks.filter(
    (item) =>
      !item.released &&
      visibleLibraryWork(item.work, age) &&
      earliest(item.work) <= today &&
      (force || isDue(item.checkedAt, now)),
  );
}

/** Group matching notices by official edition and source. */
export function noticeKey(item) {
  return item.source + ":" + item.workno;
}

export function notices(personal, age) {
  const visible = new Map();
  for (const item of personal.updates) {
    if (visibleLibraryWork(item, age)) visible.set(noticeKey(item), item);
  }
  for (const entry of personal.bookmarks) {
    if (!entry.unread || !visibleLibraryWork(entry.work, age)) continue;
    const sale = { ...entry.work, source: "dlsite", followIds: [] };
    if (!visible.has(noticeKey(sale))) visible.set(noticeKey(sale), sale);
  }
  return visible;
}

/** Remove only notices that were visible when the action was requested. */
export function acknowledge(personal, shown) {
  personal.updates = personal.updates.filter((item) => {
    const ids = shown.get(noticeKey(item))?.followIds;
    if (!ids) return true;
    item.followIds = item.followIds.filter((id) => !ids.includes(id));
    return item.followIds.length > 0;
  });
  for (const entry of personal.bookmarks) {
    if (shown.has("dlsite:" + entry.work.workno)) entry.unread = false;
  }
}

export function unfollow(personal, id) {
  personal.follows = personal.follows.filter((item) => item.id !== id);
  personal.updates = personal.updates.filter((item) => {
    item.followIds = item.followIds.filter((value) => value !== id);
    return item.followIds.length > 0;
  });
}

function seenWorks(keys, previous) {
  return [...new Set([...keys, ...(previous?.seen ?? [])])].slice(
    0,
    HISTORY_LIMIT,
  );
}

/** Stop at the last known anchor to avoid notifying about older rows
 * shifted onto the page after another work disappeared.
 */
async function checkSource(follow, now, read) {
  const old = follow.checkpoints.source;
  const previous = new Set(old?.window);
  const works = new Map();
  let archive = follow.archive;
  let end = false;
  for (let page = 1; page <= SOURCE_PAGE_LIMIT; page++) {
    const response = await read("source", {
      source: follow.source,
      archive,
      page,
    });
    archive = response.archive;
    for (const item of response.works) works.set(item.workno, item);
    end = !response.has_next;
    if (
      end ||
      (!previous.size && works.size) ||
      response.works.some((item) => previous.has(item.workno))
    )
      break;
  }
  const window = [...works.keys()];
  const anchor = window.findLastIndex((id) => previous.has(id));
  const candidates =
    old && !old.end && anchor >= 0 ? window.slice(0, anchor) : window;
  const updates = old
    ? candidates
        .filter((id) => !old.seen.includes(id))
        .map((id) => ({
          ...works.get(id),
          source: follow.source,
          followIds: [follow.id],
        }))
    : [];
  return {
    archive,
    point: { at: now, window, seen: seenWorks(window, old), end },
    updates,
  };
}

async function checkStore(follow, feed, now, read) {
  const old = follow.checkpoints[feed];
  const seen = new Set(
    FEEDS.slice(1).flatMap((key) => follow.checkpoints[key]?.seen ?? []),
  );
  const works = await read("follow", { section: feed, maker: follow.maker });
  const updates = [];
  let latest = old?.latest ?? "";
  for (const work of works) {
    if (work.release_date > latest) latest = work.release_date;
    if (old && work.release_date >= old.latest && !seen.has(work.workno)) {
      updates.push({ ...work, source: "dlsite", followIds: [follow.id] });
    }
  }
  const keys = works.map((item) => item.workno);
  return { point: { at: now, seen: seenWorks(keys, old), latest }, updates };
}

function commitFeed(personal, follow, feed, result) {
  const current = personal.follows.find((item) => item.id === follow.id);
  if (
    !current ||
    current.checkpoints[feed]?.at !== follow.checkpoints[feed]?.at
  )
    return;
  current.checkpoints[feed] = result.point;
  if (feed === "source") current.archive = result.archive;
  const grouped = new Map(
    personal.updates.map((item) => [noticeKey(item), item]),
  );
  for (const item of result.updates) {
    const key = noticeKey(item);
    const ids = grouped.get(key)?.followIds ?? [];
    grouped.set(key, { ...item, followIds: [...new Set([...ids, follow.id])] });
  }
  personal.updates = [...grouped.values()].sort((a, b) =>
    b.release_date.localeCompare(a.release_date),
  );
}

/** Bound concurrent lookups and advance each successful feed independently. */
export async function checkReminders(
  personal,
  { now, age, force, read, change },
) {
  const jobs = [];
  for (const bookmark of dueBookmarks(personal.bookmarks, {
    now,
    age,
    force,
  })) {
    const { work, id } = bookmark;
    jobs.push(async () => {
      const { released } = await read("released", {
        section: work.section,
        workno: work.workno,
      });
      change((data) => {
        const current = data.bookmarks.find((entry) => entry.id === id);
        if (
          !current ||
          current.released ||
          current.checkedAt !== bookmark.checkedAt ||
          earliest(current.work) !== earliest(work) ||
          current.work.section !== work.section
        )
          return;
        current.released = released;
        current.unread = released;
        current.checkedAt = now;
      });
    });
  }
  for (const follow of personal.follows) {
    const lookup = (endpoint, params) =>
      read(endpoint, {
        kind: follow.kind,
        name: follow.name,
        age: "all",
        ...params,
      });
    for (const feed of FEEDS) {
      if (!force && !isDue(follow.checkpoints[feed]?.at, now)) continue;
      jobs.push(async () => {
        const result =
          feed === "source"
            ? await checkSource(follow, now, lookup)
            : await checkStore(follow, feed, now, lookup);
        change((data) => commitFeed(data, follow, feed, result));
      });
    }
  }
  let failures = 0;
  async function worker() {
    while (jobs.length) {
      const job = jobs.shift();
      try {
        await job();
      } catch (error) {
        console.warn("新作检查失败", error.name);
        failures++;
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(3, jobs.length) }, worker));
  return failures;
}
