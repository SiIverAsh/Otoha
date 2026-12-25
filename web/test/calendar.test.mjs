import assert from "node:assert/strict";
import test from "node:test";
import {
  CalendarCache,
  CHECK_MS,
  acknowledge,
  checkReminders,
  dueBookmarks,
  notices,
  refreshBookmarks,
  releaseDay,
  releaseMonths,
  schedule,
  unfollow,
  validateCalendarData,
} from "../src/calendar-model.js";

const preview = {
  workno: "RJ123456",
  title: "雪",
  cover: "https://img.dlsite.jp/preview.jpg",
  circle: "Moon",
  actors: ["桜"],
  description: "星",
  age_category: 1,
  section: "home",
  month: "2027-01",
  season: 11,
  release_date: "2027-01-11",
};
const bookmark = {
  id: "saved",
  work: preview,
  checkedAt: null,
  released: false,
  unread: false,
};
const follow = {
  id: "voice",
  kind: "va",
  name: "桜",
  archive: "",
  maker: "",
  source: "asmrone",
  checkpoints: {},
};
function personal() {
  return structuredClone({
    bookmarks: [bookmark],
    follows: [follow],
    updates: [],
  });
}

const start = Date.parse("2027-01-10T15:00:00Z");

test("Japan midnight, month boundaries and undated periods", () => {
  assert.equal(releaseDay(start - 1), "2027-01-10");
  assert.equal(releaseDay(start), "2027-01-11");
  const months = releaseMonths("2026-12-31");
  assert.equal(months.length, 12);
  assert.equal(months.at(-1), "2027-11");
  const works = [
    preview,
    { ...preview, workno: "RJ123457", age_category: 2 },
    { ...preview, workno: "RJ123458", release_date: "" },
    { ...preview, workno: "RJ123459", actors: ["Another"] },
    { ...preview, workno: "RJ123460", release_date: "2027-01-10" },
  ];
  const result = schedule(works, {
    today: "2027-01-11",
    follows: [follow],
    age: "general",
    onlyFollowing: true,
  });
  assert.deepEqual(result.dated, [preview]);
  assert.equal(result.pending[0].workno, "RJ123458");
  assert.deepEqual([...result.counts], [["2027-01-11", 1]]);
});

test("calendar skips past periods, retries only failed page and retains old results through refresh", async () => {
  const cache = new CalendarCache();
  const query = {
    today: "2027-01-11",
    month: "2027-01",
    age: "general",
    section: "home",
  };
  let fail = true;
  const attempts = [];
  const snapshots = [];
  const loaded = [];
  const options = {
    signal: new AbortController().signal,
    async read({ season, page }) {
      attempts.push([season, page]);
      if (season === 11 && page === 2 && fail) throw new Error("网络超时");
      return {
        announcements: [
          {
            ...preview,
            workno: "RJ123" + season + page,
            season,
            release_date: "2027-01-" + season,
          },
        ],
        skipped: page === 2 ? 1 : 0,
        has_next: season === 11 && page === 1,
      };
    },
    publish: (entry) => snapshots.push(entry),
    onLoaded: (items) => loaded.push(items.size),
  };
  await cache.load(query, options);
  assert.deepEqual(attempts, [
    [11, 1],
    [11, 2],
    [21, 1],
  ]);
  assert.equal(snapshots.at(-1).works.size, 2);
  assert.deepEqual(snapshots.at(-1).failures, [
    { season: 11, page: 2, message: "网络超时" },
  ]);
  assert.deepEqual(loaded, [1]);
  fail = false;
  attempts.length = 0;
  await cache.load(query, options);
  assert.deepEqual(attempts, [[11, 2]]);
  assert.equal(snapshots.at(-1).works.size, 3);
  assert.equal(snapshots.at(-1).skipped, 1);
  attempts.length = 0;
  await cache.load(query, options);
  assert.deepEqual(attempts, []);
  fail = true;
  await cache.load(query, { ...options, refresh: true });
  assert.deepEqual(attempts, [
    [11, 1],
    [11, 2],
    [21, 1],
  ]);
  assert.equal(snapshots.at(-1).works.size, 3);
  assert.equal(snapshots.at(-1).loading, false);
});

test("canceled calendar response cannot publish stale results", async () => {
  const cache = new CalendarCache();
  const controller = new AbortController();
  const snapshots = [];
  await cache.load(
    { month: "2027-01", today: "2027-01-21", section: "home", age: "general" },
    {
      signal: controller.signal,
      read: async () => {
        controller.abort();
        return { announcements: [preview], has_next: false, skipped: 0 };
      },
      publish: (value) => snapshots.push(value),
      onLoaded: () => assert.fail("stale results"),
    },
  );
  assert.equal(snapshots.length, 1);
  assert.equal(snapshots[0].works.size, 0);
});

test("account backup rejects untrusted links, malformed dates and invalid references", () => {
  const snapshot = personal();
  assert.deepEqual(validateCalendarData(snapshot), snapshot);
  for (const invalid of [
    { workno: "RJ123456/../" },
    { section: "../home" },
    { release_date: "2027-01-31" },
    { release_date: "2027-02-31" },
    { month: "2027-13" },
    { cover: "http://img.dlsite.jp/x.png" },
    { cover: "https://other.org/x.png" },
    { cover: "https://name@img.dlsite.jp/x.png" },
    { cover: "https://img.dlsite.jp:8888/a" },
    { actors: [1] },
    { title: "" },
  ]) {
    const data = personal();
    Object.assign(data.bookmarks[0].work, invalid);
    assert.throws(() => validateCalendarData(data));
  }
  assert.throws(() =>
    validateCalendarData({
      ...snapshot,
      follows: [{ ...follow, archive: "../a" }],
    }),
  );
  assert.throws(() =>
    validateCalendarData({
      ...snapshot,
      updates: [{ ...preview, source: "dlsite", followIds: ["missing"] }],
    }),
  );
  assert.throws(() =>
    validateCalendarData({ ...snapshot, bookmarks: [bookmark, bookmark] }),
  );
});

test("pending releases respect age, approximate dates, re-schedules and cooldown", () => {
  const { bookmarks } = personal();
  bookmarks[0].work.release_date = "";
  const options = { now: start, age: "general", force: false };
  assert.equal(
    dueBookmarks(bookmarks, { ...options, now: start - 1 }).length,
    0,
  );
  assert.equal(dueBookmarks(bookmarks, options).length, 1);
  bookmarks[0].checkedAt = start;
  assert.equal(dueBookmarks(bookmarks, options).length, 0);
  assert.equal(dueBookmarks(bookmarks, { ...options, force: true }).length, 1);
  assert.equal(
    dueBookmarks(bookmarks, { ...options, now: start + CHECK_MS }).length,
    1,
  );
  assert.equal(
    dueBookmarks(bookmarks, { ...options, age: "r18", force: true }).length,
    0,
  );
  refreshBookmarks(
    bookmarks,
    new Map([[preview.workno, { ...preview, release_date: "2027-01-15" }]]),
  );
  assert.equal(bookmarks[0].checkedAt, null);
  assert.equal(dueBookmarks(bookmarks, { ...options, force: true }).length, 0);
});

function runChecks(store, read, now = start, force = false) {
  return checkReminders(structuredClone(store), {
    now,
    age: "general",
    read,
    force,
    change(edit) {
      edit(store);
      validateCalendarData(store);
    },
  });
}

test("removing and re-adding a saved preview ignores the previous response", async () => {
  const store = personal();
  store.follows = [];
  await runChecks(store, async (endpoint) => {
    assert.equal(endpoint, "released");
    store.bookmarks[0].id = "replacement";
    return { released: true };
  });
  assert.equal(store.bookmarks[0].released, false);
  await runChecks(store, async () => ({ released: true }));
  assert.equal(notices(store, "general").size, 1);
  acknowledge(store, notices(store, "general"));
  assert.equal(notices(store, "general").size, 0);
  assert.equal(
    dueBookmarks(store.bookmarks, { age: "general", now: start, force: true })
      .length,
    0,
  );
});

function sourceWork(id) {
  return {
    workno: "RJ00000" + id,
    title: "Title " + id,
    category: "",
    age_category: 1,
    release_date: "2027-01-11",
  };
}

test("added works span multiple pages, old shifted rows and duplicate follows never double count", async () => {
  const store = personal();
  store.bookmarks = [];
  store.follows.push({
    ...structuredClone(follow),
    id: "creator",
    kind: "circle",
    name: "Moon",
  });
  let pages = [
    [1, 2],
    [3, 4],
  ];
  const calls = [];
  const read = async (endpoint, params) => {
    if (endpoint !== "source") return [];
    calls.push(params.page);
    return {
      archive: params.kind === "va" ? "voice-id" : "7",
      works: pages[params.page - 1].map(sourceWork),
      has_next: params.page < pages.length,
    };
  };
  assert.equal(await runChecks(store, read), 0);
  assert.deepEqual(calls, [1, 1]);
  assert.deepEqual(store.updates, []);
  pages = [[5, 6], [1, 3], [4]];
  calls.length = 0;
  await runChecks(store, read, start + CHECK_MS);
  assert.deepEqual(calls.sort(), [1, 1, 2, 2]);
  assert.deepEqual(
    store.updates.map((item) => item.title),
    ["Title 5", "Title 6"],
  );
  assert.equal(store.updates[0].followIds.length, 2);
  const displayed = notices(store, "general");
  unfollow(store, "voice");
  assert.deepEqual(store.updates[0].followIds, ["creator"]);
  acknowledge(store, displayed);
  assert.deepEqual(store.updates, []);
  await runChecks(store, read, start + CHECK_MS, true);
  assert.deepEqual(store.updates, []);
});

test("failed storefront retries independently and a bookmark sale merges with its creator notice", async () => {
  const store = personal();
  const read = async (endpoint, params) => {
    if (endpoint === "source")
      return { archive: "voice-id", works: [], has_next: false };
    if (endpoint === "released") return { released: false };
    if (params.section === "girls") throw new Error("offline");
    return [];
  };
  assert.equal(await runChecks(store, read), 1);
  const requests = [];
  await runChecks(store, async (endpoint, query) => {
    requests.push([endpoint, query.section]);
    return [];
  });
  assert.deepEqual(requests, [["follow", "girls"]]);
  await runChecks(
    store,
    async (endpoint, params) => {
      if (endpoint === "released") return { released: true };
      if (endpoint === "follow") return [{ ...preview, section: "girls" }];
      return read(endpoint, params);
    },
    start + CHECK_MS,
  );
  assert.equal(store.updates.length, 1);
  assert.equal(store.bookmarks[0].unread, true);
  assert.equal(notices(store, "general").size, 1);
  acknowledge(store, notices(store, "r18"));
  assert.equal(store.bookmarks[0].unread, true);
  acknowledge(store, notices(store, "general"));
  assert.equal(store.bookmarks[0].unread, false);
  assert.deepEqual(store.updates, []);
});

test("unexpected calendar response stops only the affected period and remains retryable", async () => {
  const cache = new CalendarCache();
  const query = {
    today: "2027-01-21",
    month: "2027-01",
    section: "home",
    age: "general",
  };
  const snapshots = [];
  const options = {
    signal: new AbortController().signal,
    read: async () => ({}),
    publish: (entry) => snapshots.push(entry),
    onLoaded: () => {},
  };
  await cache.load(query, options);
  assert.equal(snapshots.at(-1).loading, false);
  assert.equal(snapshots.at(-1).failures[0].page, 1);
  await cache.load(query, {
    ...options,
    read: async () => ({ announcements: [], has_next: false, skipped: 0 }),
  });
  assert.equal(snapshots.at(-1).failures.length, 0);
});
