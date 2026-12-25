const LIBRARY_KEY_PREFIX = "otoha.library.v1.";
const PLAYLIST_NAME_LIMIT = 80;
const PLAYLIST_ORDERS = { manual: "列表顺序", desc: "最新发售", asc: "最早发售" };
const RATING_BATCH_SIZE = 500;
const RATING_TIMEOUT_MS = 15_000;
const memoryByAccount = new Map();
const volatileAccounts = new Set();

let accountKey = `${LIBRARY_KEY_PREFIX}guest`;
let library = { favorites: [], playlists: [] };
let selectedPlaylistId = null;
let playlistOrder = "manual";
let playlistForm = null;
let pickerTrack = null;
let pickerWork = null;
let pickerHTML = "";

function normalizeWork(work) {
  return {
    workno: work.workno,
    title: work.title,
    circle_name: work.circle_name,
    series_name: work.series_name,
    age_category: work.age_category,
    asmrone_id: work.asmrone_id,
    source_type: work.source_type,
    source_url: typeof work.source_url === "string" ? work.source_url : undefined,
    cover_url: typeof work.cover_url === "string" ? work.cover_url : undefined,
    live_source: work.live_source,
    live_category: work.live_category,
    original_workno: typeof work.original_workno === "string" ? work.original_workno : undefined,
    vas: Array.isArray(work.vas) ? work.vas.filter((name) => typeof name === "string") : [],
    tags: Array.isArray(work.tags)
      ? work.tags.filter((tag) => typeof tag?.name === "string").map(({ name, source }) => ({ name, source }))
      : [],
    has_subtitle: work.has_subtitle,
    release_date: work.release_date,
    created_at: work.created_at,
    dl_count: work.dl_count,
    rating: work.rating,
    progress: work.progress,
    track_count: work.track_count,
  };
}

function normalizeTrack(track) {
  return {
    id: track.id,
    workno: track.workno,
    workTitle: track.workTitle,
    age_category: track.age_category,
    workCircle: track.workCircle,
    workTags: Array.isArray(track.workTags) ? track.workTags.filter((name) => typeof name === "string") : [],
    source_track_id: track.source_track_id,
    is_remote: track.is_remote,
    workVas: Array.isArray(track.workVas) ? track.workVas.filter((name) => typeof name === "string") : [],
    live_source: track.live_source,
    live_category: track.live_category,
    title: track.title,
    rel_path: typeof track.rel_path === "string" ? track.rel_path : "",
    duration: track.duration,
    start_seconds: Number.isFinite(track.start_seconds) ? track.start_seconds : undefined,
    end_seconds: Number.isFinite(track.end_seconds) ? track.end_seconds : undefined,
    chapters: Array.isArray(track.chapters)
      ? track.chapters.filter((chapter) => Number.isFinite(chapter?.start)).map(({ title, start }) => ({ title, start }))
      : [],
    has_subtitle: track.has_subtitle,
    streamIsHLS: Boolean(track.streamIsHLS) || /\.m3u8(?:$|\?)/i.test(track.stream_url || ""),
  };
}

function restoreLibrary(serialized) {
  if (!serialized) return { favorites: [], playlists: [] };
  let parsed;
  try {
    parsed = JSON.parse(serialized);
  } catch (error) {
    console.warn("无法读取本地音频库数据", error.name);
    return { favorites: [], playlists: [] };
  }
  const favorites = Array.isArray(parsed?.favorites) ? parsed.favorites : [];
  const playlists = Array.isArray(parsed?.playlists) ? parsed.playlists : [];
  return {
    favorites: favorites.filter((work) => typeof work?.workno === "string").map(normalizeWork),
    playlists: playlists.filter((list) => typeof list?.id === "string" && typeof list.name === "string").map((list) => ({
      id: list.id,
      name: list.name,
      works: Array.isArray(list.works)
        ? list.works.filter((work) => typeof work?.workno === "string").map(normalizeWork)
        : [],
      tracks: Array.isArray(list.tracks)
        ? list.tracks.filter((track) => Number.isSafeInteger(track?.id) && typeof track.workno === "string").map(normalizeTrack)
        : [],
    })),
  };
}

function readLibrary() {
  if (!volatileAccounts.has(accountKey)) {
    try {
      const saved = restoreLibrary(localStorage.getItem(accountKey));
      memoryByAccount.set(accountKey, saved);
      return saved;
    } catch (error) {
      volatileAccounts.add(accountKey);
      console.warn("浏览器拒绝读取本地音频库", error.name);
    }
  }
  return memoryByAccount.get(accountKey) ?? { favorites: [], playlists: [] };
}

function changeLibrary(update) {
  library = readLibrary();
  update(library);
  memoryByAccount.set(accountKey, library);
  if (!volatileAccounts.has(accountKey)) {
    try {
      localStorage.setItem(accountKey, JSON.stringify(library));
    } catch (error) {
      volatileAccounts.add(accountKey);
      console.warn("浏览器拒绝保存本地音频库", error.name);
    }
  }
}

/** Loads the current account's browser-local collection. */
export function setLibraryUser(user) {
  const key = `${LIBRARY_KEY_PREFIX}${user?.id ?? "guest"}`;
  if (key !== accountKey) {
    selectedPlaylistId = null;
    playlistOrder = "manual";
    playlistForm = null;
    closePlaylistPicker();
  }
  accountKey = key;
  library = readLibrary();
}

/** Reloads the collection after a storage event from another tab. */
export function refreshLibrary(key) {
  if ((key !== null && key !== accountKey) || !isLibraryPersistent()) return false;
  library = readLibrary();
  return true;
}

function unratedItems(collection) {
  return [
    ...collection.favorites,
    ...collection.playlists.flatMap(({ works, tracks }) => [...works, ...tracks]),
  ].filter((item) => item.age_category == null && /^[RBV]J(?:\d{6}|\d{8})$/.test(item.workno));
}

/** Fill legacy ratings in batches, preserving newer edits made in other tabs. */
export async function refreshMissingRatings(api) {
  const key = accountKey;
  const numbers = [...new Set(unratedItems(library).map(({ workno }) => workno))];
  const ratings = new Map();
  for (let i = 0; i < numbers.length; i += RATING_BATCH_SIZE) {
    const batch = numbers.slice(i, i + RATING_BATCH_SIZE);
    const result = await api("/api/personal/ratings", {
      method: "POST", body: batch, signal: AbortSignal.timeout(RATING_TIMEOUT_MS),
    });
    if (accountKey !== key) return false;
    for (const workno of batch) {
      const rating = result[workno];
      if (rating === undefined) continue;
      if (![0, 1, 2, 3].includes(rating)) throw new Error("收到无效的作品分级");
      ratings.set(workno, rating);
    }
  }
  if (!ratings.size) return false;
  let changed = false;
  changeLibrary((current) => {
    for (const item of unratedItems(current)) {
      if (!ratings.has(item.workno)) continue;
      item.age_category = ratings.get(item.workno);
      changed = true;
    }
  });
  return changed;
}

/** Indicates whether changes are being saved to browser storage. */
export function isLibraryPersistent() {
  return !volatileAccounts.has(accountKey);
}

/** Returns work summaries in order of most recently favorited. */
export function getFavorites() {
  return library.favorites.slice();
}

/** Checks whether a work is saved in the current user's favorites. */
export function isFavorite(workno) {
  return library.favorites.some((work) => work.workno === workno);
}

/** Fill in missing archive metadata without changing the saved source or order. */
export function enrichSavedWork(detail) {
  const matches = (work) => work.workno === detail.workno && work.live_source === detail.live_source;
  const summaries = (collection) => [
    ...collection.favorites,
    ...collection.playlists.flatMap((list) => list.works),
  ].filter(matches);
  const fields = ["circle_name", "release_date", "vas", "tags", "original_workno"];
  const fresh = normalizeWork(detail);
  const missing = (work, field) => !work[field]?.length && fresh[field]?.length;
  if (!summaries(library).some((item) => fields.some((field) => missing(item, field)))) return false;
  changeLibrary((current) => {
    for (const item of summaries(current)) {
      for (const field of fields) {
        if (missing(item, field)) item[field] = fresh[field];
      }
    }
  });
  return true;
}

/** Adds a work to favorites or removes an already saved work. */
export function toggleFavorite(work) {
  const shouldAdd = !isFavorite(work.workno);
  changeLibrary((collection) => {
    collection.favorites = collection.favorites.filter((item) => item.workno !== work.workno);
    if (shouldAdd) collection.favorites.unshift(normalizeWork(work));
  });
  return shouldAdd;
}

function findPlaylist(id) {
  return library.playlists.find((playlist) => playlist.id === id);
}

/** Applies the same rating choices as the catalog. */
export function visibleLibraryWork(work, age) {
  const rating = work.age_category ?? 0;
  switch (age) {
    case "all": return true;
    case "r18": return rating === 3;
    case "r15": return rating === 1 || rating === 2;
    case "sfw_unrated": return rating === 0 || rating === 1;
    default: return rating === 1;
  }
}

/** Filters before sorting and paging so hidden works never occupy a slot. */
export function favoritePage(favorites, age, order, requested, filter = "") {
  const size = 30;
  const needle = filter.trim().toLowerCase();
  const works = favorites.filter((work) => {
    if (!visibleLibraryWork(work, age)) return false;
    if (!needle) return true;
    const fields = [work.title, work.workno, work.circle_name, work.series_name,
      ...(work.vas ?? []), ...(work.tags ?? []).map((tag) => tag.name)];
    return fields.some((field) => typeof field === "string" && field.toLowerCase().includes(needle));
  });
  if (order === "asc" || order === "desc") {
    works.sort((a, b) => {
      if (!a.release_date || !b.release_date) {
        return Number(!a.release_date) - Number(!b.release_date);
      }
      return a.release_date.localeCompare(b.release_date) * (order === "asc" ? 1 : -1);
    });
  }
  const count = Math.max(1, Math.ceil(works.length / size));
  const page = Math.max(1, Math.min(count, Number.isSafeInteger(requested) ? requested : 1));
  const start = (page - 1) * size;
  return { works: works.slice(start, start + size), total: works.length, page, count };
}

function visiblePlaylist(playlist, age) {
  return {
    ...playlist,
    tracks: playlist.tracks.filter((track) => visibleLibraryWork(track, age)),
    works: playlist.works.filter((work) => visibleLibraryWork(work, age)),
  };
}

/** Gets a saved playlist with tracks in their playback order. */
export function getPlaylist(id, age = "all") {
  const playlist = findPlaylist(id);
  return playlist ? visiblePlaylist(playlist, age) : undefined;
}

/** Opens the playlist picker for an audio track from the work details. */
export function showPlaylistPicker(track) {
  pickerWork = null;
  pickerTrack = normalizeTrack(track);
}

/** Saves a whole work independently of a particular track version. */
export function showWorkPicker(work) {
  pickerTrack = null;
  pickerWork = normalizeWork(work);
}

/** Closes the picker and returns whether it had been open. */
export function closePlaylistPicker() {
  if (!pickerTrack && !pickerWork) return false;
  pickerTrack = null;
  pickerWork = null;
  return true;
}

function trackName(track) {
  return track.title || track.rel_path?.split(/[\\/]/).pop() || `音轨 ${track.id}`;
}

function playlistNameForm(mode, label, name, esc) {
  const isPicker = mode === "create-and-add";
  return `
    <form class="playlist-picker-form" data-library-form="${mode}">
      <label for="playlist-name-${mode}">${label}</label>
      <input id="playlist-name-${mode}" name="playlist-name" maxlength="${PLAYLIST_NAME_LIMIT}" value="${esc(name)}"
        placeholder="输入播放列表名称" required />
      <button type="submit" class="primary">${isPicker ? "新建并添加" : "保存"}</button>
      ${isPicker ? "" : '<button type="button" data-action="playlist-cancel-form">取消</button>'}
    </form>
  `;
}

function playlistFormDisclosure(mode, name, esc) {
  return `<div id="playlist-form-${mode}" class="disclosure playlist-form-disclosure" data-playlist-form="${mode}" aria-hidden="true" inert>
    <div class="disclosure-content">${playlistNameForm(mode, "列表名称", name, esc)}</div>
  </div>`;
}

/** Reconciles the inline forms without replacing their controls or interrupting transitions. */
export function syncPlaylistForms(region) {
  for (const panel of region.querySelectorAll(".playlist-form-disclosure")) {
    const mode = panel.dataset.playlistForm;
    const trigger = region.querySelector(`[aria-controls="${panel.id}"]`);
    const isOpen = mode === playlistForm?.mode && (mode !== "rename" || trigger.dataset.playlistId === playlistForm.id);
    if (panel.getAttribute("aria-hidden") === String(!isOpen)) continue;

    const form = panel.querySelector("form");
    if (isOpen) form.reset();
    else if (panel.contains(region.ownerDocument.activeElement)) trigger.focus({ preventScroll: true });
    panel.setAttribute("aria-hidden", String(!isOpen));
    panel.inert = !isOpen;
    trigger.setAttribute("aria-expanded", String(isOpen));
    form.elements.namedItem("playlist-name").toggleAttribute("data-library-autofocus", isOpen);
  }
}

function playlistTrackRows(playlist, esc, icon) {
  if (!playlist.tracks.length && (playlist.works.length || playlist.hidden)) return "";
  if (!playlist.tracks.length) return '<p class="playlist-empty">列表为空。可从作品详情或播放器添加。</p>';
  const id = esc(playlist.id);
  return `
    <ol class="playlist-tracks">
      ${playlist.tracks.map((track, index) => `
        <li class="playlist-track">
          <button type="button" class="playlist-track-play" data-action="playlist-play" data-playlist-id="${id}" data-index="${index}" data-track-id="${track.id}">
            ${icon("play")}
            <span class="playlist-track-meta">
              <strong>${esc(trackName(track))}</strong>
              <small>${esc(track.workTitle || track.workno)}${track.workVas.length ? ` · ${esc(track.workVas.join(" / "))}` : ""}</small>
            </span>
          </button>
          <div class="playlist-track-actions">
            <button type="button" class="icon-button" data-action="playlist-move-track" data-playlist-id="${id}" data-track-id="${track.id}" data-direction="-1" aria-label="上移音轨" title="上移音轨" ${index === 0 ? "disabled" : ""}>${icon("chevron-up")}</button>
            <button type="button" class="icon-button" data-action="playlist-move-track" data-playlist-id="${id}" data-track-id="${track.id}" data-direction="1" aria-label="下移音轨" title="下移音轨" ${index === playlist.tracks.length - 1 ? "disabled" : ""}>${icon("chevron-down")}</button>
            <button type="button" class="icon-button" data-action="playlist-remove-track" data-playlist-id="${id}" data-track-id="${track.id}" aria-label="移出列表" title="移出列表">${icon("x")}</button>
          </div>
        </li>
      `).join("")}
    </ol>
  `;
}

function playlistSummary(playlist, age) {
  const visible = visiblePlaylist(playlist, age);
  const hiddenWorks = playlist.works.length - visible.works.length;
  const hiddenTracks = playlist.tracks.length - visible.tracks.length;
  const counts = [];
  if (hiddenWorks) counts.push(`${hiddenWorks} 部`);
  if (hiddenTracks) counts.push(`${hiddenTracks} 首`);
  return { ...visible, hidden: counts.length ? "按分级隐藏 " + counts.join(" · ") : "" };
}

function playlistWorkRows(playlist, esc, icon) {
  if (!playlist.works.length) return "";
  const id = esc(playlist.id);
  const works = playlist.works;
  const manual = playlistOrder === "manual";
  // This array belongs to the filtered view. Never reorder persisted entries.
  if (!manual) {
    works.sort((left, right) => {
      if (!left.release_date || !right.release_date) {
        return Number(!left.release_date) - Number(!right.release_date);
      }
      return left.release_date.localeCompare(right.release_date) * (playlistOrder === "asc" ? 1 : -1);
    });
  }
  const controls = works.length > 1
    ? `<div class="playlist-order" role="group" aria-label="作品排序">
        ${Object.entries(PLAYLIST_ORDERS).map(([order, label]) => `
          <button type="button" data-action="playlist-order" data-order="${order}"
            id="playlist-order-${order}" aria-pressed="${order === playlistOrder}">${label}</button>
        `).join("")}
      </div>` : "";
  return controls + works.map((work, index) => `
    <div class="playlist-track">
      <button class="playlist-track-play" data-action="open-work" data-release-date="${esc(work.release_date || "")}" data-workno="${esc(work.workno)}" data-live-source="${esc(work.live_source)}" data-live-category="${esc(work.live_category)}">
        ${icon("headphones")}
        <span class="playlist-track-meta">
          <strong>${esc(work.title)}</strong>
          <small>${esc([work.release_date, work.circle_name, work.workno].filter(Boolean).join(" · "))}</small>
        </span>
      </button>
      <div class="playlist-track-actions">
        ${manual && works.length > 1 ? `
          <button class="icon-button" data-action="playlist-move-work" data-direction="-1" data-playlist-id="${id}" data-workno="${esc(work.workno)}" aria-label="上移作品" ${index === 0 ? "disabled" : ""}>${icon("chevron-up")}</button>
          <button class="icon-button" data-action="playlist-move-work" data-direction="1" data-playlist-id="${id}" data-workno="${esc(work.workno)}" aria-label="下移作品" ${index === works.length - 1 ? "disabled" : ""}>${icon("chevron-down")}</button>
        ` : ""}
        <button class="icon-button" data-action="playlist-remove-work" data-playlist-id="${id}" data-workno="${esc(work.workno)}" aria-label="移出作品">${icon("x")}</button>
      </div>
    </div>`).join("");
}

/** Renders the playlist index and the selected playlist. */
export function renderPlaylists(esc, icon, age = "all") {
  const lists = library.playlists.map((playlist) => playlistSummary(playlist, age));
  const selected = lists.find(({ id }) => id === selectedPlaylistId) ?? lists[0];
  const id = esc(selected?.id);
  return `
    <section class="playlists" aria-label="播放列表">
      <div class="playlist-sidebar">
        <div class="playlist-heading">
          <h2>我的列表</h2>
          <button type="button" class="icon-button" id="playlist-create-trigger" data-action="playlist-create"
            aria-label="新建播放列表" title="新建播放列表" aria-controls="playlist-form-create" aria-expanded="false">${icon("plus")}</button>
        </div>
        ${playlistFormDisclosure("create", "", esc)}
        <div class="playlist-index">
          ${lists.map((playlist) => `
            <button type="button" class="playlist-option" data-action="playlist-select" data-playlist-id="${esc(playlist.id)}" aria-pressed="${playlist.id === selected?.id}">
              ${icon("list-music")}
              <span>${esc(playlist.name)}${playlist.hidden ? `<small class="playlist-hidden">${playlist.hidden}</small>` : ""}</span>
              <small>${playlist.works.length} 部 · ${playlist.tracks.length} 首</small>
            </button>
          `).join("")}
        </div>
      </div>
      <div class="playlist-detail">
        ${selected ? `
          <div class="playlist-heading">
            <h2>${esc(selected.name)}</h2>
            <div class="playlist-track-actions">
              ${selected.tracks.length ? `<button type="button" data-action="playlist-play" data-playlist-id="${id}" data-index="0">${icon("play")} 播放全部音轨</button>` : ""}
              <button type="button" class="icon-button" id="playlist-rename-trigger" data-action="playlist-rename" data-playlist-id="${id}"
                aria-label="重命名" title="重命名" aria-controls="playlist-form-rename" aria-expanded="false">${icon("pencil")}</button>
              <button type="button" class="icon-button" data-action="playlist-delete" data-playlist-id="${id}" aria-label="删除播放列表" title="删除播放列表">${icon("trash")}</button>
            </div>
          </div>
          ${playlistFormDisclosure("rename", selected.name, esc)}
          ${selected.hidden ? `<p class="playlist-hidden">${selected.hidden}
            <a href="/settings?age=${esc(age)}" hx-boost="true" hx-target="#page-content">分级设置</a></p>` : ""}
          ${playlistWorkRows(selected, esc, icon)}
          ${playlistTrackRows(selected, esc, icon)}
        ` : '<p class="playlist-empty">暂无播放列表</p>'}
      </div>
    </section>
  `;
}

function renderPlaylistPicker(esc, icon) {
  if (!pickerTrack && !pickerWork) return "";
  return `
    <div class="playlist-heading">
      <h2 id="playlist-picker-title">${pickerWork ? "管理作品所在列表" : "添加到播放列表"}</h2>
      <button type="button" class="icon-button" data-action="playlist-close-picker" aria-label="关闭" title="关闭" autofocus>${icon("x")}</button>
    </div>
    <p id="playlist-picker-track">${esc(pickerWork ? pickerWork.title : trackName(pickerTrack))}</p>
    <div class="playlist-index">
      ${library.playlists.map((playlist) => {
        if (pickerWork) {
          const checked = playlist.works.some((work) => work.workno === pickerWork.workno);
          return `
            <button type="button" class="playlist-option" data-action="playlist-toggle-work"
              data-playlist-id="${esc(playlist.id)}" aria-pressed="${checked}">
              ${icon(checked ? "check" : "list-music")}
              <span>${esc(playlist.name)}</span>
              <small>${playlist.works.length} 部作品</small>
            </button>
          `;
        }
        const isAdded = playlist.tracks.some((track) => track.id === pickerTrack.id);
        return `
          <button type="button" class="playlist-option" data-action="playlist-save-track" data-playlist-id="${esc(playlist.id)}" ${isAdded ? "disabled" : ""}>
            ${icon(isAdded ? "check" : "list-music")}
            <span>${esc(playlist.name)}</span>
            <small>${isAdded ? "已添加" : `${playlist.tracks.length} 首`}</small>
          </button>
        `;
      }).join("")}
    </div>
    ${playlistNameForm("create-and-add", "新列表名称", "", esc)}
  `;
}

function removePlaylistPicker(dialog) {
  dialog.close();
  dialog.remove();
}

function dismissPlaylistPicker(dialog) {
  dialog.inert = true;
  delete dialog.dataset.visible;
  const fade = dialog.getAnimations().find((animation) => animation.transitionProperty === "opacity");
  if (!fade) {
    removePlaylistPicker(dialog);
    return;
  }
  const finish = () => {
    if (dialog.isConnected) removePlaylistPicker(dialog);
  };
  fade.finished.then(finish, finish);
}

function updatePlaylistPicker(dialog, html) {
  const input = dialog.querySelector("input");
  const draft = input.value;
  const selection = [input.selectionStart, input.selectionEnd];
  const active = dialog.ownerDocument.activeElement;
  dialog.innerHTML = html;
  const nextInput = dialog.querySelector("input");
  nextInput.value = draft;
  if (active === input) {
    nextInput.focus({ preventScroll: true });
    nextInput.setSelectionRange(...selection);
  } else {
    const previous = active?.dataset?.playlistId;
    const choice = previous && Array.from(dialog.querySelectorAll("[data-playlist-id]"))
      .find((button) => button.dataset.playlistId === previous && !button.disabled);
    (choice || dialog.querySelector("[autofocus]")).focus({ preventScroll: true });
  }
}

/** Reconciles the modal with the selected track and waits for its exit transition. */
export function syncPlaylistPicker(region, esc, icon, render) {
  const current = region.firstElementChild;
  const html = renderPlaylistPicker(esc, icon);
  if (!html) {
    pickerHTML = "";
    if (current && !current.inert) dismissPlaylistPicker(current);
    return;
  }
  if (current && !current.inert) {
    if (html !== pickerHTML) updatePlaylistPicker(current, html);
    pickerHTML = html;
    return;
  }
  if (current) removePlaylistPicker(current);

  const dialog = region.ownerDocument.createElement("dialog");
  dialog.className = "playlist-picker";
  dialog.id = "playlist-picker";
  dialog.setAttribute("aria-labelledby", "playlist-picker-title");
  dialog.setAttribute("aria-describedby", "playlist-picker-track");
  dialog.innerHTML = html;
  pickerHTML = html;

  const dismiss = () => {
    if (closePlaylistPicker()) render();
  };
  dialog.addEventListener("cancel", (event) => {
    event.preventDefault();
    dismiss();
  });
  dialog.addEventListener("click", (event) => {
    if (event.target !== dialog) return;
    const bounds = dialog.getBoundingClientRect();
    if (event.clientX < bounds.left || event.clientX > bounds.right ||
        event.clientY < bounds.top || event.clientY > bounds.bottom) {
      dismiss();
    }
  });
  region.append(dialog);
  dialog.showModal();
  // Apply the initial opacity and transform before starting the transition.
  dialog.getBoundingClientRect();
  dialog.dataset.visible = "";
}

/** Handles collection actions that do not start audio playback. */
export function handleLibraryAction(target, age = "all") {
  const { action, playlistId, trackId, direction } = target.dataset;
  switch (action) {
    case "playlist-order":
      if (Object.hasOwn(PLAYLIST_ORDERS, target.dataset.order)) playlistOrder = target.dataset.order;
      break;
    case "playlist-select":
      selectedPlaylistId = playlistId;
      playlistForm = null;
      break;
    case "playlist-create":
      playlistForm = { mode: "create" };
      break;
    case "playlist-rename":
      playlistForm = { mode: "rename", id: playlistId };
      break;
    case "playlist-cancel-form":
      playlistForm = null;
      break;
    case "playlist-delete": {
      const playlist = getPlaylist(playlistId);
      if (playlist && window.confirm(`删除播放列表“${playlist.name}”？`)) {
        changeLibrary((collection) => {
          collection.playlists = collection.playlists.filter((item) => item.id !== playlistId);
        });
        selectedPlaylistId = null;
        playlistForm = null;
      }
      break;
    }
    case "playlist-remove-work":
    case "playlist-move-work":
    case "playlist-remove-track":
    case "playlist-move-track":
      changeLibrary(() => {
        const playlist = findPlaylist(playlistId);
        if (!playlist) return;
        const isWork = action.endsWith("-work");
        const items = isWork ? playlist.works : playlist.tracks;
        const index = items.findIndex((item) => isWork
          ? item.workno === target.dataset.workno : item.id === Number(trackId));
        if (index < 0) return;
        if (action.startsWith("playlist-remove-")) {
          items.splice(index, 1);
          return;
        }
        const step = Number(direction);
        if (Math.abs(step) !== 1) return;
        let next = index + step;
        while (items[next] && !visibleLibraryWork(items[next], age)) next += step;
        if (items[next]) [items[index], items[next]] = [items[next], items[index]];
      });
      break;
    case "playlist-close-picker":
      closePlaylistPicker();
      break;
    case "playlist-toggle-work":
      if (!pickerWork) break;
      changeLibrary(() => {
        const playlist = findPlaylist(playlistId);
        if (!playlist) return;
        const index = playlist.works.findIndex((work) => work.workno === pickerWork.workno);
        if (index < 0) playlist.works.unshift(pickerWork);
        else playlist.works.splice(index, 1);
      });
      break;
    case "playlist-save-track":
      if (!pickerTrack) break;
      changeLibrary(() => {
        const playlist = findPlaylist(playlistId);
        if (!playlist) return;
        if (!playlist.tracks.some((track) => track.id === pickerTrack.id)) {
          playlist.tracks.push(pickerTrack);
        }
        closePlaylistPicker();
      });
      break;
    default:
      return false;
  }
  return true;
}

/** Saves a create or rename form. Returns false if the form needs correction. */
export function handleLibraryForm(form) {
  const input = form.elements.namedItem("playlist-name");
  const name = input.value.trim();
  const mode = form.dataset.libraryForm;
  const currentId = mode === "rename" ? playlistForm?.id : null;
  const duplicate = library.playlists.some((playlist) =>
    playlist.id !== currentId && playlist.name.toLowerCase() === name.toLowerCase());
  input.setCustomValidity(name ? "" : "请输入播放列表名称");
  if (duplicate) input.setCustomValidity("已存在同名播放列表");
  if (!input.reportValidity()) {
    input.setCustomValidity("");
    return false;
  }

  changeLibrary((collection) => {
    if (mode === "rename") {
      const playlist = findPlaylist(playlistForm?.id);
      if (playlist) playlist.name = name;
      return;
    }
    const id = crypto.getRandomValues(new Uint32Array(2)).join("-");
    const tracks = mode === "create-and-add" && pickerTrack ? [pickerTrack] : [];
    const works = mode === "create-and-add" && pickerWork ? [pickerWork] : [];
    collection.playlists.push({ id, name, tracks, works });
    selectedPlaylistId = id;
  });
  playlistForm = null;
  closePlaylistPicker();
  return true;
}

/** Validate every record before replacing an existing collection. */
export function checkLibrary(value) {
  const validWork = (work) => typeof work?.workno === "string" &&
    /^[RBV]J(?:\d{6}|\d{8})$/.test(work.workno) &&
    ["asmrone", "asmr18", "", undefined].includes(work.live_source) &&
    [0, 1, 2, 3, undefined].includes(work.age_category);
  const validTrack = (track) => validWork(track) && Number.isSafeInteger(track.id) && track.id > 0;
  if (!Array.isArray(value?.favorites) ||
      !value.favorites.every((work) => validWork(work) && typeof work.title === "string") ||
      !Array.isArray(value.playlists) ||
      !value.playlists.every((list) => typeof list?.id === "string" && list.id &&
        typeof list.name === "string" && list.name.trim() && list.name.length <= PLAYLIST_NAME_LIMIT &&
        Array.isArray(list.tracks) && list.tracks.every(validTrack) &&
        (list.works === undefined || (Array.isArray(list.works) && list.works.every(validWork)))) ||
      new Set(value.playlists.map(({ id }) => id)).size !== value.playlists.length) {
    throw new TypeError("收藏或播放列表格式无效");
  }
  return restoreLibrary(JSON.stringify(value));
}
