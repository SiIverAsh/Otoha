import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { Script } from "node:vm";

const source = readFileSync(new URL("../src/app.js", import.meta.url), "utf8")
  .replaceAll("\r\n", "\n")
  .replace(/^import \{[^}]*\} from "\.\/(?:library|dropdowns)\.js";\n/gm, "")
  .replace(/\nstartApp\(\);\s*$/, "");
const librarySource = readFileSync(new URL("../src/library.js", import.meta.url), "utf8")
  .replace(/^export /gm, "");
const navigationScript = new Script(`${librarySource}\n${source}
  render = recordRender;
  notify = onNotification;
  ({ state, syncSidebarPresentation, captureDrawerInputs, restoreDrawerInputs,
    renderFavoritesTab, renderPlayerHTML, setLibraryUser, syncPage, connectTaskSSE,
    syncTaskIndicator });
`, { filename: "web/src/app.js" });

function loadNavigation({
  preferences = new Map(),
  elements = new Map(),
  responses = new Map(),
  drawers = new Map(),
  pathname = "/",
  search = "",
  onNotification = (message) => assert.fail(message),
} = {}) {
  const documentListeners = new Map();
  const fragmentRequests = [];
  const gets = [];
  const posts = [];
  const taskStreams = [];
  let renderCount = 0;
  const drawerTarget = {
    id: "drawer-region",
    classList: { contains: () => false },
    querySelector: () => elements.get(".drawer") ?? null,
  };
  const navigation = navigationScript.runInNewContext({
    Audio: EventTarget,
    EventSource: class {
      constructor(url) {
        this.url = url;
        taskStreams.push(this);
      }
    },
    FormData,
    URL,
    URLSearchParams,
    closeDropdown: () => false,
    document: {
      get activeElement() { return elements.get(":focus") ?? null; },
      addEventListener: (event, callback) => documentListeners.set(event, callback),
      getElementById: (id) => elements.get(id),
      querySelector: (selector) => elements.get(selector) ?? null,
      querySelectorAll: () => [],
    },
    enhanceDropdowns() {},
    onNotification,
    async fetch(url, options) {
      if (options.method) posts.push({ url, method: options.method, body: options.body && JSON.parse(options.body) });
      else gets.push(url);
      return { ok: true, json: async () => responses.get(url) ?? {} };
    },
    localStorage: {
      getItem: (key) => preferences.get(key) ?? null,
      setItem: (key, value) => preferences.set(key, value),
    },
    location: { pathname, search },
    recordRender() { renderCount++; },
    window: {
      addEventListener() {},
      matchMedia: () => Object.assign(new EventTarget(), { matches: true }),
      htmx: {
        async ajax(method, path, options) {
          const url = new URL(path, "http://otoha.test");
          fragmentRequests.push({ method, path, url, target: options.target, headers: options.headers });
          if (options.target !== "#drawer-region") return;

          const work = drawers.get(url.pathname);
          assert.ok(work, `Missing drawer fixture for ${url.pathname}`);
          const detail = {
            target: drawerTarget,
            requestConfig: { headers: options.headers },
            shouldSwap: true,
            xhr: { status: 200 },
          };
          documentListeners.get("htmx:beforeSwap")({ detail });
          if (!detail.shouldSwap) return;
          elements.set(".drawer", {
            dataset: { workno: work.workno, detail: JSON.stringify(work) },
            scrollTop: 0,
            contains: () => false,
            querySelectorAll: () => [],
            remove: () => elements.delete(".drawer"),
          });
          documentListeners.get("htmx:afterSwap")({ detail });
        },
      },
    },
  });
  const clickOn = (target, preventDefault = () => {}) => documentListeners.get("click")({ target, preventDefault });
  return {
    ...navigation,
    fragmentRequests,
    gets,
    posts,
    get renderCount() { return renderCount; },
    emitTask(snapshot) {
      const stream = taskStreams.at(-1);
      assert.equal(stream.url, "/api/tasks/events");
      stream.onmessage({ data: JSON.stringify(snapshot) });
    },
    clickOn,
    navigationPath(elt, path) {
      const detail = { elt, path };
      documentListeners.get("htmx:configRequest")({ detail });
      return detail.path;
    },
    catalogParameters(control, parameters) {
      documentListeners.get("htmx:configRequest")({
        detail: {
          elt: { id: "catalog-filters", dataset: {} },
          triggeringEvent: { target: { name: control } },
          parameters,
        },
      });
      return parameters;
    },
    click(action, fields = {}) {
      const target = clickTarget("[data-action]");
      target.dataset = { action, ...fields };
      return clickOn(target);
    },
  };
}

test("persistent navigation uses the current rating and source instead of the initial URL", () => {
  const navigation = loadNavigation();
  const query = "?age=r18&source=asmr18&category=girls";
  for (const path of ["/", "/favorites", "/calendar"]) {
    const link = {
      dataset: { navPath: path },
      getAttribute: (name) => name === "href" ? path + query : null,
    };
    assert.equal(navigation.navigationPath(link, path + "?age=general"), path + query);
  }
  assert.equal(navigation.navigationPath({ dataset: {} }, "/ui/works/RJ100001"), "/ui/works/RJ100001");
});

test("browsing from empty favorites keeps current playback filters", () => {
  const navigation = loadNavigation();
  navigation.state.browseQuery = "?age=r18&source=all";
  assert.match(navigation.renderFavoritesTab(), /href="\/\?age=r18&amp;source=all"/);
});

test("online catalog requests retain compatible filters when changing scope", () => {
  const navigation = loadNavigation();
  assert.deepEqual(navigation.catalogParameters("source", {
    source: "asmr18", age: "all", q: "wind", category: "girls",
    circle: "Previous Circle", va: "Previous VA", tag: "Previous Tag",
    facet_label: "1", storage_id: "2", subtitle_only: "1",
  }), { source: "asmr18", age: "all", q: "wind" });
  assert.deepEqual(navigation.catalogParameters("va", {
    source: "asmr18", age: "all", category: "girls",
    q: "wind", circle: "previous", va: "selected", tag: "subtle", facet_label: "1",
  }), { source: "asmr18", age: "all", category: "girls", q: "wind", circle: "previous", va: "selected", tag: "subtle" });
  assert.deepEqual(navigation.catalogParameters("va", {
    source: "asmrone", age: "all", q: "wind", circle: "Retained", va: "Selected", facet_label: "1",
  }), { source: "asmrone", age: "all", q: "wind", circle: "Retained", va: "Selected" });
});

test("an ASMR18 drawer facet adds or removes only its own condition", async () => {
  const baseQuery = "?source=asmr18&age=all&category=girls&q=wind&circle=existing&va=selected&page=3";
  const tag = clickTarget("[data-action]", ".drawer");
  tag.dataset = { action: "filter-tag", val: "日语" };

  const addFacet = loadNavigation({ search: baseQuery });
  addFacet.state.detail = { live_source: "asmr18", live_category: "girls" };
  await addFacet.clickOn(tag);
  assert.deepEqual(Object.fromEntries(addFacet.fragmentRequests[0].url.searchParams), {
    source: "asmr18", age: "all", category: "girls", q: "wind", circle: "existing",
    va: "selected", tag: "日语", facet_label: "1",
  });

  const removeFacet = loadNavigation({
    search: baseQuery + "&tag=source-slug",
    elements: new Map([["filter-tag", { selectedOptions: [{ value: "source-slug", textContent: "日语" }] }]]),
  });
  removeFacet.state.detail = { live_source: "asmr18", live_category: "girls" };
  await removeFacet.clickOn(tag);
  assert.deepEqual(Object.fromEntries(removeFacet.fragmentRequests[0].url.searchParams), {
    source: "asmr18", age: "all", category: "girls", q: "wind", circle: "existing", va: "selected",
  });
});

test("a drawer facet uses the opened work's online source and label", async () => {
  const navigation = loadNavigation({ search: "?source=asmrone&age=all&circle=Earlier&subtitle_only=1&page=3" });
  const tag = clickTarget("[data-action]", ".drawer");
  tag.dataset = { action: "filter-tag", val: "日语" };
  navigation.state.detail = { live_source: "asmr18", live_category: "girls" };
  await navigation.clickOn(tag);
  const [request] = navigation.fragmentRequests;
  assert.deepEqual(Object.fromEntries(request.url.searchParams), {
    source: "asmr18", age: "all", category: "girls", tag: "日语", facet_label: "1",
  });

  navigation.state.detail = { live_source: "asmrone" };
  await navigation.clickOn(tag);
  const asmrOneRequest = navigation.fragmentRequests.at(-1);
  assert.deepEqual(Object.fromEntries(asmrOneRequest.url.searchParams), {
    source: "asmrone", age: "all", circle: "Earlier", subtitle_only: "1", tag: "日语", facet_label: "1",
  });
});

function clickTarget(...matchingSelectors) {
  return {
    dataset: { action: "unhandled" },
    closest(selector) {
      return selector.split(",").some((part) => matchingSelectors.includes(part.trim())) ? this : null;
    },
  };
}

test("sidebar preferences update the mounted layout and survive a reload", async () => {
  const attributes = () => ({
    values: new Map(),
    setAttribute(name, value) { this.values.set(name, value); },
  });
  const preferences = new Map();
  const elements = new Map();
  const collapse = attributes();
  const visibility = {
    ...attributes(),
    focus(options) {
      assert.equal(options.preventScroll, true);
      elements.set(":focus", this);
    },
  };
  const classes = new Set();
  const layout = {
    classList: {
      toggle(name, enabled) {
        if (enabled) classes.add(name);
        else classes.delete(name);
      },
    },
  };
  const sidebar = {
    ...attributes(),
    inert: false,
    toggleAttribute(name, enabled) {
      assert.equal(name, "inert");
      this.inert = enabled;
    },
    contains: (target) => target === collapse,
    querySelector: (selector) => selector === ".sidebar-toggle" ? collapse : null,
    closest: (selector) => selector === ".layout" ? layout : null,
  };
  elements.set("library-sidebar", sidebar);
  elements.set(".sidebar-visibility-toggle", visibility);
  elements.set(":focus", collapse);

  const navigation = loadNavigation({ preferences, elements });
  await navigation.click("toggle-sidebar");
  assert.equal(classes.has("sidebar-collapsed"), true);
  assert.equal(collapse.values.get("aria-expanded"), "false");

  await navigation.click("toggle-sidebar-visibility");
  assert.equal(sidebar.inert, true);
  assert.equal(sidebar.values.get("aria-hidden"), "true");
  assert.equal(visibility.values.get("aria-expanded"), "false");
  assert.equal(elements.get(":focus"), visibility);

  const reloaded = loadNavigation({ preferences, elements });
  reloaded.syncSidebarPresentation();
  assert.equal(reloaded.state.sidebarHidden, true);
  assert.equal(reloaded.state.sidebarCollapsed, true);
  await reloaded.click("toggle-sidebar-visibility");
  assert.equal(sidebar.inert, false);
  assert.equal(sidebar.values.get("aria-hidden"), "false");
  assert.equal(visibility.values.get("aria-expanded"), "true");
  assert.equal(classes.has("sidebar-collapsed"), true);
  await reloaded.click("toggle-sidebar");
  assert.equal(classes.has("sidebar-collapsed"), false);
  assert.equal(collapse.values.get("aria-expanded"), "true");
  assert.equal(navigation.renderCount + reloaded.renderCount, 0);
});

test("local work links open the drawer fragment, and an external link preserves native navigation", async () => {
  const original = { workno: "RJ000002", title: "原作 <雨> & 海" };
  const workPath = `/ui/works/${original.workno}`;
  const navigation = loadNavigation({ drawers: new Map([[workPath, original]]) });
  await navigation.click("open-work", { workno: original.workno });
  assert.equal(navigation.state.detail.title, original.title);
  assert.equal(navigation.state.selectedWorkno, original.workno);
  assert.deepEqual(navigation.fragmentRequests.map(({ path }) => path), [workPath]);

  const link = clickTarget(".workspace", "a.dlsite-link", "a", "[data-action]");
  link.dataset = { action: "open-work", workno: "RJ000001" };
  await navigation.clickOn(link, () => assert.fail("native link navigation was intercepted"));
  assert.equal(navigation.state.detail.workno, original.workno);
  assert.equal(navigation.fragmentRequests.length, 1);
  assert.deepEqual(navigation.posts, []);
});

test("the player saves and removes a favorite using the matching open work details", async () => {
  const work = { workno: "RJ000001", title: "夜雨", age_category: 1, vas: ["声优"] };
  const preferences = new Map();
  const navigation = loadNavigation({ preferences });
  navigation.setLibraryUser({ id: 101 });
  navigation.state.detail = work;
  navigation.state.player.workno = work.workno;
  const storedFavorites = () => JSON.parse(preferences.get("otoha.library.v1.101")).favorites;

  await navigation.click("toggle-favorite", { workno: work.workno });

  assert.deepEqual(storedFavorites(), [{ ...work, tags: [] }]);
  assert.match(navigation.renderFavoritesTab(), /夜雨/);
  assert.match(navigation.renderPlayerHTML(), /data-action="toggle-favorite"[^>]*aria-pressed="true"/);

  await navigation.click("toggle-favorite", { workno: work.workno });

  assert.deepEqual(storedFavorites(), []);
  assert.match(navigation.renderFavoritesTab(), /还没有收藏/);
  assert.match(navigation.renderPlayerHTML(), /data-action="toggle-favorite"[^>]*aria-pressed="false"/);
  assert.equal(navigation.renderCount, 2);
  assert.deepEqual(navigation.gets, []);
});

test("repeated player favorite clicks save the requested work while its details load", async () => {
  const work = { workno: "RJ000001", title: "夜雨", age_category: 1 };
  const otherWork = { workno: "RJ000002", title: "潮声" };
  const path = `/api/works/${work.workno}?skip_remote_tracks=1`;
  const detail = Promise.withResolvers();
  const preferences = new Map();
  const responses = new Map([[path, detail.promise]]);
  const navigation = loadNavigation({ preferences, responses });
  navigation.setLibraryUser({ id: 101 });
  navigation.state.detail = otherWork;
  navigation.state.player.workno = work.workno;

  const saving = navigation.click("toggle-favorite", { workno: work.workno });
  const retrying = navigation.click("toggle-favorite", { workno: work.workno });
  navigation.state.player.workno = otherWork.workno;
  detail.resolve(work);
  await Promise.all([saving, retrying]);

  assert.deepEqual(navigation.gets, [path]);
  const { favorites } = JSON.parse(preferences.get("otoha.library.v1.101"));
  assert.deepEqual(favorites, [{ ...work, vas: [], tags: [] }]);
  assert.equal(navigation.state.detail, otherWork);
  assert.deepEqual(navigation.fragmentRequests, []);
});

test("a drawer tag resets pagination and keeps the drawer while navigating from works or favorites", async () => {
  const name = "雨 & 睡眠";
  for (const tab of ["works", "favorites"]) {
    const navigation = loadNavigation({ search: "?page=4&view=table&source=asmrone" });
    const detail = { workno: "RJ000001", title: "海声", tags: [{ name, source: "user" }] };
    Object.assign(navigation.state, { tab, detail, selectedWorkno: detail.workno, browseQuery: "?view=table&source=asmrone" });
    const button = clickTarget(".workspace", ".drawer", "button", "[data-action]");
    button.dataset = { action: "filter-tag", val: name };

    await navigation.clickOn(button);

    const [request] = navigation.fragmentRequests;
    assert.equal(request.target, "#page-content");
    assert.equal(request.url.pathname, "/");
    assert.equal(request.url.searchParams.get("tag"), name);
    assert.equal(request.url.searchParams.get("source"), "asmrone");
    assert.equal(request.url.searchParams.get("view"), "table");
    assert.equal(request.url.searchParams.has("page"), false);
    assert.equal(request.headers["X-Otoha-Navigate"], "1");
    assert.equal(request.headers["X-Otoha-Keep-Drawer"], "1");
    assert.equal(navigation.state.detail, detail);
  }
});

test("drawer saves post explicit fields and refresh the same work with draft preservation", async () => {
  const workno = "RJ000001";
  const apiPath = `/api/works/${workno}`;
  const drawerPath = `/ui/works/${workno}`;
  const tags = [{ id: 2, name: "雨", source: "user" }, { id: 1, name: "助眠", source: "dlsite" }];
  const savedState = { progress: "listening", rating: 4, review: "已保存" };
  const elements = new Map([
    ["state-progress", { value: "listening" }],
    ["state-rating", { value: "4" }],
    ["state-review", { value: "笔记" }],
    ["user-tags-input", { value: " 雨，海,, " }],
  ]);
  const drawers = new Map([[drawerPath, { workno, state: savedState, progress: savedState.progress }]]);
  const navigation = loadNavigation({ elements, drawers });
  navigation.state.detail = { workno };
  navigation.state.selectedWorkno = workno;

  await navigation.click("save-state");
  assert.equal(navigation.state.detail.state.review, "已保存");
  assert.equal(navigation.state.detail.progress, "listening");

  drawers.set(drawerPath, { ...drawers.get(drawerPath), tags });
  await navigation.click("save-user-tags");
  assert.deepEqual(navigation.posts, [
    { url: `${apiPath}/state`, method: "POST", body: { progress: "listening", rating: 4, review: "笔记" } },
    { url: `${apiPath}/tags`, method: "POST", body: { tags: ["雨", "海"] } },
  ]);
  assert.equal(navigation.state.detail.tags[0].name, "雨");
  assert.deepEqual(navigation.fragmentRequests.map(({ path }) => path), [drawerPath, "/", drawerPath, "/"]);
  for (const request of navigation.fragmentRequests.filter(({ target }) => target === "#drawer-region")) {
    assert.equal(request.headers["X-Otoha-Preserve-Input"], "1");
  }
});

test("track sync uses the active catalog source and refreshes the drawer and catalog", async () => {
  const work = { workno: "RJ000001", tracks: [{ id: 1, title: "曲目" }] };
  const apiPath = `/api/works/${work.workno}/sync-tracks`;
  const drawerPath = `/ui/works/${work.workno}`;
  const search = "?source=asmr18";
  const message = "已从 DLsite 核对并补全音轨";
  const notifications = [];
  const responses = new Map([[apiPath + search, { sync_message: message }]]);
  const navigation = loadNavigation({
    drawers: new Map([[drawerPath, work]]),
    responses,
    search,
    onNotification: (text) => notifications.push(text),
  });
  navigation.state.detail = { workno: work.workno };
  navigation.state.browseQuery = search;

  await navigation.click("sync-work-tracks");

  assert.deepEqual(navigation.posts, [{ url: apiPath + search, method: "POST", body: undefined }]);
  assert.deepEqual(navigation.fragmentRequests.map(({ path }) => path), [drawerPath, "/" + search]);
  assert.equal(navigation.state.detail.tracks[0].title, "曲目");
  assert.deepEqual(notifications, [message]);
});

test("track sync leaves provider selection to the server unless a catalog source is active", async () => {
  const work = { workno: "RJ000001" };
  const apiPath = `/api/works/${work.workno}/sync-tracks`;
  const drawers = new Map([[`/ui/works/${work.workno}`, work]]);
  for (const [tab, search, expectedQuery] of [
    ["works", "?source=asmrone", "?source=asmrone"],
    ["works", "?source=all", ""],
    ["works", "", ""],
    ["favorites", "?source=asmr18", ""],
  ]) {
    const navigation = loadNavigation({ drawers, search });
    Object.assign(navigation.state, { tab, detail: work, browseQuery: search });
    await navigation.click("sync-work-tracks");
    assert.equal(navigation.posts[0].url, apiPath + expectedQuery);
  }
});

test("one-click incremental sync starts a single background task", async () => {
  const url = "/api/sources/sync-incremental";
  const responses = new Map([[url, { started: true }]]);
  const navigation = loadNavigation({ responses });

  await navigation.click("sync-sources-incremental");

  assert.deepEqual(navigation.posts, [{ url, method: "POST", body: undefined }]);
});

test("one-click incremental sync reports an already running task", async () => {
  const responses = new Map([["/api/sources/sync-incremental", { started: false }]]);
  const messages = [];
  const navigation = loadNavigation({
    responses,
    onNotification: (message) => messages.push(message),
  });

  await navigation.click("sync-sources-incremental");

  assert.deepEqual(messages, ["已有后台任务正在运行。"]);
});

test("opening or switching online catalogs does not start a library sync", () => {
  const elements = new Map([[".main-pane", { dataset: {} }]]);
  const navigation = loadNavigation({ elements });
  for (const source of ["asmrone", "asmr18"]) {
    elements.set("[data-page-tab]", {
      dataset: { pageTab: "works", browseQuery: `?source=${source}` },
    });
    navigation.syncPage();
  }
  assert.deepEqual(navigation.posts, []);
});

test("an online work is loaded from its selected source on open and read from cache after editing", async () => {
  const work = {
    workno: "RJ000001",
    title: "Online work",
    live_source: "asmr18",
    live_category: "allages",
    tracks: [{ id: 1 }],
  };
  const path = `/ui/works/${work.workno}`;
  const navigation = loadNavigation({
    drawers: new Map([[path, work]]),
    elements: new Map([["user-tags-input", { value: "new tag" }]]),
  });

  await navigation.click("open-work", {
    workno: work.workno,
    liveSource: work.live_source,
    liveCategory: work.live_category,
  });
  await navigation.click("save-user-tags");

  assert.deepEqual(navigation.fragmentRequests.filter(({ target }) => target === "#drawer-region")
    .map(({ method, path }) => ({ method, path })), [
    { method: "POST", path: `${path}?live_source=asmr18&live_category=allages` },
    { method: "GET", path: `${path}?live_source=asmr18&live_category=allages` },
  ]);
  assert.equal(navigation.state.detail.tracks[0].id, 1);
});

test("favoriting an unopened online work preserves its source and cover", async () => {
  const work = {
    workno: "RJ000001",
    title: "Online work",
    age_category: 1,
    live_source: "asmr18",
    live_category: "allages",
    cover_url: "https://img.dlsite.jp/example.jpg",
  };
  const navigation = loadNavigation();
  await navigation.click("toggle-favorite", { workno: work.workno, work: JSON.stringify(work) });
  const saved = navigation.renderFavoritesTab();
  assert.match(saved, /data-live-source="asmr18" data-live-category="allages"/);
  assert.match(saved, /https:\/\/img\.dlsite\.jp\/example\.jpg/);
  assert.deepEqual(navigation.posts, []);
});

test("a completed sync refreshes the active catalog using the same filters", async () => {
  const search = "?source=asmr18&age=all&sort_by=created_at";
  const navigation = loadNavigation({ search, onNotification() {} });
  navigation.connectTaskSSE();
  navigation.emitTask({ running: true, phase: "syncing_sources", started_at: 1 });
  navigation.emitTask({ running: false, phase: "done", started_at: 1 });

  assert.deepEqual(navigation.fragmentRequests.map(({ path }) => path), ["/" + search]);
  assert.equal(navigation.posts.length, 0);
});

test("source sync summary shows both outcomes and their own last successes", () => {
  const summary = { hidden: true, textContent: "" };
  const elements = new Map([["source-sync-summary", summary]]);
  const navigation = loadNavigation({ elements });
  navigation.syncTaskIndicator();
  assert.equal(summary.hidden, true);

  navigation.state.task.source_sync = {
    last_attempt_at: 100,
    asmrone: { outcome: "done", last_success_at: 101, works: 2, tracks: 5 },
    asmr18: { outcome: "error", works: 0, tracks: 0 },
  };
  navigation.syncTaskIndicator();
  assert.equal(summary.hidden, false);
  assert.match(summary.textContent, /ASMR\.one 成功 · 新增 2 部 \/ 5 条音轨 · 上次成功/);
  assert.match(summary.textContent, /ASMR18 失败 · 新增 0 部 \/ 0 条音轨 · 尚未成功/);
});

test("a late tag save cannot replace a newly opened drawer", async () => {
  const original = { workno: "RJ000001", tags: [] };
  const next = { workno: "RJ000002", tags: [{ name: "原有标签", source: "user" }] };
  const saved = Promise.withResolvers();
  const elements = new Map([["user-tags-input", { value: "新的标签" }]]);
  const responses = new Map([[`/api/works/${original.workno}/tags`, saved.promise]]);
  const drawers = new Map([[`/ui/works/${next.workno}`, next]]);
  const navigation = loadNavigation({ elements, responses, drawers });
  navigation.state.detail = original;
  navigation.state.selectedWorkno = original.workno;

  const saving = navigation.click("save-user-tags");
  assert.equal(navigation.posts.length, 1);
  await navigation.click("open-work", { workno: next.workno });
  saved.resolve({ tags: [{ name: "新的标签", source: "user" }] });
  await saving;

  assert.equal(navigation.state.detail.workno, next.workno);
  assert.equal(navigation.state.selectedWorkno, next.workno);
  assert.equal(navigation.state.detail.tags[0].name, "原有标签");
  assert.equal(navigation.fragmentRequests.filter(({ target }) => target === "#drawer-region").length, 1);
});

test("drawer redraw restores untouched drafts and focus while keeping a new saved value", () => {
  const review = {
    id: "state-review", tagName: "INPUT", value: "草稿文字", defaultValue: "旧短评",
    selectionStart: 1, selectionEnd: 3,
  };
  const progress = {
    id: "state-progress", tagName: "SELECT", value: "listening",
    querySelector: () => ({ value: "marked" }),
  };
  const workno = "RJ000001";
  const selection = [];
  let focused = false;
  const replacementReview = {
    value: review.defaultValue,
    focus() { focused = true; },
    setSelectionRange(...range) { selection.push(...range); },
  };
  const replacementProgress = { value: "listened" };
  const elements = new Map([
    [":focus", review],
    [review.id, replacementReview],
    [progress.id, replacementProgress],
  ]);
  const { state, captureDrawerInputs, restoreDrawerInputs } = loadNavigation({ elements });
  state.detail = { workno };
  const drawer = { dataset: { workno }, querySelectorAll: () => [review, progress] };

  restoreDrawerInputs(captureDrawerInputs(drawer));

  assert.equal(replacementReview.value, review.value);
  assert.equal(focused, true);
  assert.deepEqual(selection, [1, 3]);
  assert.equal(replacementProgress.value, "listened");
});

test("blank space closes the drawer while controls and drawer content keep it open", async () => {
  const { state, clickOn, fragmentRequests, posts } = loadNavigation();
  const detail = { workno: "RJ000001" };
  state.detail = detail;

  await clickOn(clickTarget(".workspace", ".search-box"));
  await clickOn(clickTarget(".workspace", ".drawer"));
  await clickOn(clickTarget(".workspace", "select"));
  await clickOn(clickTarget(".sidebar", "button"));
  await clickOn(clickTarget(".workspace", "[data-action]"));
  await clickOn(clickTarget(".player-bar"));
  assert.equal(state.detail, detail);
  assert.deepEqual(fragmentRequests, []);
  assert.deepEqual(posts, []);

  for (const shell of [".workspace", ".topbar", ".sidebar"]) {
    state.detail = detail;
    const target = shell === ".topbar" ? clickTarget(".workspace", shell) : clickTarget(shell);
    await clickOn(target);
    assert.equal(state.detail, null);
  }
});
