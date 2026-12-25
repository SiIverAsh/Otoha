import {
  closePlaylistPicker,
  getFavorites,
  getPlaylist,
  handleLibraryAction,
  handleLibraryForm,
  isFavorite,
  isLibraryPersistent,
  refreshLibrary,
  refreshMissingRatings,
  renderPlaylists,
  setLibraryUser,
  showPlaylistPicker,
  showWorkPicker,
  favoritePage,
  syncPlaylistForms,
  syncPlaylistPicker,
  toggleFavorite,
  visibleLibraryWork,
} from "./library.js";
import { closeDropdown, enhanceDropdowns } from "./dropdowns.js";

function readPreference(key, fallback) {
  try {
    return localStorage.getItem(`otoha.${key}`) ?? fallback;
  } catch {
    return fallback;
  }
}

function savePreference(key, value) {
  try {
    localStorage.setItem(`otoha.${key}`, value);
  } catch {
    // Keep the preference in this session when browser storage is unavailable.
  }
}

const systemLight = window.matchMedia("(prefers-color-scheme: light)");

const state = {
  tab: "works",
  browseQuery: "",
  favoriteFilter: "",
  theme: readPreference("theme", "system"),
  sidebarCollapsed: readPreference("sidebar", "expanded") === "collapsed",
  sidebarHidden: readPreference("sidebar-hidden", "false") === "true",
  playerCollapsed: readPreference("player-collapsed", "false") === "true",
  task: { running: false, phase: "idle", message: "" },

  selectedWorkno: "",
  detail: null,
  collapsedFolders: {},

  player: {
    workno: "",
    workTitle: "",
    workVas: [],
    track: null,
    queue: [],
    queueIndex: 0,
    folderScope: "",
    queueOpen: false,
    playing: false,
    currentTime: 0,
    duration: 0,
    playbackRate: 1.0,
    repeat: "off",
    playlist: false,
    incognito: false,
    privateQueue: false,
    showSubtitles: true,
    cues: [],
    activeSubtitle: "",
    subtitleFormat: "",
    subtitleStatus: "",
    subtitleRetry: false,
    panel: "queue",
    status: "",
    error: "",
    sleepMenuOpen: false,
    sleepDeadline: 0,
    sleepBoundary: "",
  },
  heartbeatIntervalSec: 30,
};

const SEEK_STEP_SECONDS = 5;
const PLAYBACK_RATES = [0.75, 1, 1.25, 1.5, 2];
const REPEAT_LABELS = { off: "顺序播放", one: "单曲循环", all: "列表循环" };
const PLAYER_REQUEST_TIMEOUT = 30_000;
const QUEUE_CHANGED = "原队列中的音轨有变化，请打开作品重新选择版本";
const HLS_MAX_RECOVERIES = 2;
const HLS_MANIFEST_RETRY_DELAY_MS = 500;
const MEDIA_NETWORK_NO_SOURCE = 3;
const SEGMENT_ROLLOVER_TOLERANCE_SECONDS = 1.5;
const STALLED_BUFFER_MS = 15_000;
const STABLE_PLAYBACK_MS = 30_000;
const RECOVERY_DELAYS_MS = [1_000, 3_000, 8_000];
const SUBTITLE_RETRY_DELAYS_MS = [1_000, 2_000];
const SUBTITLE_MAX_RETRY_MS = 10_000;
const SUBTITLE_RETRY_STATUS = new Set([408, 429, 500, 502, 503, 504]);
const REFRESH_TRIGGER_HTTP_CODES = new Set([401, 403, 404, 410]);
const audio = new Audio();
let hlsPlayer = null;
let hlsRecoveryTimer = null;
let pendingSeek = null;
let playerRequestId = 0;
let trackStopPromise = null;
let sleepTimer = null;
let subtitleTimer = null;
let subtitleRetryTimer = null;
let subtitleTransfer = null;
let browserPlayer = null;
let lastAudibleVolume = audio.volume;
const recovery = {
  wantsPlayback: false,
  attempts: 0,
  inFlight: null,
  waitingForNetwork: false,
  internalPause: false,
  resumeOnHlsReady: false,
  stallTimer: null,
  retryTimer: null,
  stableTimer: null,
};
audio.preload = "auto";

let lastPlayTickMs = 0;
let unsentListenedSec = 0;
let heartbeatTimer = null;
let sseSource = null;
let taskNotification = null;
let drawerMotion = null;
let drawerClosing = false;
let drawerRequestId = 0;
const DRAWER_VISIBLE = { transform: "translateX(0)", opacity: 1 };
const DRAWER_HIDDEN = { transform: "translateX(100%)", opacity: 0 };
const DRAWER_ENTER = { duration: 280, easing: "cubic-bezier(0.22, 1, 0.36, 1)" };
const DRAWER_EXIT = { duration: 340, easing: "cubic-bezier(0.42, 0, 0.28, 1)" };
const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
const notificationDuration = 4000;
const notificationExitDuration = 180;
const searchSuggestionDelay = 220;
const searchSuggestionLimit = 6;
const catalogFacetNames = ["circle", "va", "tag"];
let searchSuggestions = null;

async function api(path, opts = {}) {
  const headers = Object.assign({}, opts.headers || {});
  if (opts.body && typeof opts.body === "object" && !(opts.body instanceof FormData)) {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(opts.body);
  }
  const timeout = globalThis.AbortSignal?.timeout?.(60_000);
  const signal = opts.signal && timeout && AbortSignal.any
    ? AbortSignal.any([opts.signal, timeout]) : opts.signal ?? timeout;
  const resp = await fetch(path, { ...opts, headers, signal });
  let data = {};
  if (resp.status !== 204) {
    try {
      data = await resp.json();
    } catch (error) {
      if (resp.ok) throw new Error("服务器返回了无效的 JSON", { cause: error });
      if (error.name !== "SyntaxError") throw error;
    }
  }
  if (!resp.ok) {
    const err = new Error(data.error || `HTTP ${resp.status}`);
    err.data = data;
    err.status = resp.status;
    err.retryAfter = resp.headers?.get("Retry-After");
    throw err;
  }
  return data;
}

function esc(s) {
  return String(s ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

function icon(name) {
  const symbol = name === "x" ? "close" : name;
  return `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><use href="#icon-${esc(symbol)}"></use></svg>`;
}

function notify(message, { tone = "info", cancelLabel = "" } = {}) {
  const card = document.createElement("article");
  card.className = `notification notification--${tone}`;
  card.innerHTML = `
    <div class="notification-copy">
      <p class="notification-message" role="${tone === "error" ? "alert" : "status"}"></p>
    </div>
    <button type="button" class="notification-close" aria-label="关闭通知">${icon("close")}</button>
    ${cancelLabel ? `<div class="notification-actions">
      <button type="button" class="danger" data-action="cancel-task">${esc(cancelLabel)}</button>
    </div>` : ""}
  `;
  const messageNode = card.querySelector(".notification-message");
  const closeButton = card.querySelector(".notification-close");
  let timer;
  let isHovered = false;
  let isFocused = false;
  let isDismissed = false;

  function dismiss() {
    if (isDismissed) return;
    isDismissed = true;
    clearTimeout(timer);
    if (reducedMotion.matches) {
      card.remove();
      return;
    }
    card.inert = true;
    card.classList.add("notification--leaving");
    setTimeout(() => card.remove(), notificationExitDuration);
  }

  function scheduleDismissal() {
    clearTimeout(timer);
    if (!isDismissed && !isHovered && !isFocused) {
      timer = setTimeout(dismiss, notificationDuration);
    }
  }

  card.addEventListener("pointerenter", (event) => {
    if (event.pointerType === "touch") return;
    isHovered = true;
    scheduleDismissal();
  });
  card.addEventListener("pointerleave", (event) => {
    if (event.pointerType === "touch") return;
    isHovered = false;
    scheduleDismissal();
  });
  card.addEventListener("focusin", () => {
    isFocused = true;
    scheduleDismissal();
  });
  card.addEventListener("focusout", (event) => {
    if (card.contains(event.relatedTarget)) return;
    isFocused = false;
    scheduleDismissal();
  });
  closeButton.addEventListener("click", dismiss);

  document.getElementById("notifications").prepend(card);
  messageNode.textContent = message;
  scheduleDismissal();
  return {
    dismiss,
    updateMessage(nextMessage) {
      if (!isDismissed && nextMessage !== messageNode.textContent) {
        messageNode.textContent = nextMessage;
      }
    },
    focus() {
      closeButton.focus({ preventScroll: true });
    },
  };
}

function fmtSec(sec) {
  if (!sec || !isFinite(sec) || sec < 0) return "--:--";
  const total = Math.floor(sec);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n) => String(n).padStart(2, "0");
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`;
}

function fmtTimeAgo(unix) {
  if (!unix) return "-";
  const d = new Date(unix * 1000);
  return d.toLocaleString("zh-CN", { hour12: false });
}

function ageBadgeHTML(cat) {
  switch (Number(cat)) {
    case 1:
      return `<span class="badge badge-sfw">全年龄</span>`;
    case 2:
      return `<span class="badge badge-r15">R15</span>`;
    case 3:
      return `<span class="badge badge-r18">R18</span>`;
    default:
      return `<span class="badge badge-unk">未分级</span>`;
  }
}

function accumulateListened() {
  if (!state.player.playing || !lastPlayTickMs) return;
  const now = performance.now();
  // Statistics track real listening time, independent of playback speed.
  const delta = Math.max(0, (now - lastPlayTickMs) / 1000);
  lastPlayTickMs = now;
  if (!state.player.privateQueue && delta < 120) {
    unsentListenedSec += delta;
  }
}

function getTrackDuration() {
  const track = state.player.track;
  const mediaEnd = track?.end_seconds ?? audio.duration;
  return Number.isFinite(mediaEnd) ? Math.max(0, mediaEnd - (track?.start_seconds ?? 0)) : 0;
}

function getTrackPosition() {
  const track = state.player.track;
  const position = Math.max(0, (pendingSeek ?? audio.currentTime) - (track?.start_seconds ?? 0));
  return track?.end_seconds == null ? position : Math.min(position, getTrackDuration());
}

function seekTrack(position) {
  const { track, duration } = state.player;
  const trackPosition = track?.start_seconds != null && duration > 0 ? Math.min(position, duration) : position;
  const mediaPosition = Math.max(0, trackPosition) + (track?.start_seconds ?? 0);
  if (audio.readyState === 0) {
    pendingSeek = mediaPosition;
  } else {
    pendingSeek = null;
    audio.currentTime = mediaPosition;
  }
}

function isBrowserOnline() {
  return typeof navigator === "undefined" || navigator.onLine !== false;
}

function isRemoteTrack(track) {
  return Boolean(track && (track.is_remote || track.stream_url || track.live_source || isHLSStream(track)));
}

function remoteTrackSource(track) {
  if (track?.live_source === "asmr18" || track?.live_source === "asmrone") {
    return track.live_source;
  }
  if (track && isHLSStream(track)) return "asmr18";
  if (track?.is_remote || track?.stream_url) return "asmrone";
  return "";
}

function clearRecoveryTimer(field) {
  if (recovery[field] !== null) {
    clearTimeout(recovery[field]);
    recovery[field] = null;
  }
}

function cancelRecovery({ resetAttempts = true, clearStatus = true } = {}) {
  recovery.inFlight?.abort();
  recovery.inFlight = null;
  clearRecoveryTimer("stallTimer");
  clearRecoveryTimer("retryTimer");
  clearRecoveryTimer("stableTimer");
  recovery.waitingForNetwork = false;
  if (resetAttempts) recovery.attempts = 0;
  if (clearStatus && state.player.status) {
    state.player.status = "";
  }
}

function pauseAudioInternally() {
  recovery.resumeOnHlsReady = false;
  if (audio.paused) return;
  // Browsers dispatch pause asynchronously, after pause() has returned.
  recovery.internalPause = true;
  audio.pause();
}

function waitForNetworkRecovery() {
  recovery.inFlight?.abort();
  recovery.inFlight = null;
  clearRecoveryTimer("stallTimer");
  clearRecoveryTimer("retryTimer");
  clearRecoveryTimer("stableTimer");
  recovery.waitingForNetwork = true;
  state.player.playing = false;
  lastPlayTickMs = 0;
  state.player.error = "";
  state.player.status = "等待网络恢复，随后将自动续播";
  renderPlayerOnly();
}

function startStallWatchdog() {
  if (!recovery.wantsPlayback || !isRemoteTrack(state.player.track)) return;
  if (recovery.inFlight || recovery.retryTimer !== null || recovery.waitingForNetwork) return;
  if (recovery.stallTimer !== null) return;
  const generation = playerRequestId;
  recovery.stallTimer = setTimeout(() => {
    recovery.stallTimer = null;
    if (generation !== playerRequestId || !recovery.wantsPlayback || audio.paused) return;
    schedulePlaybackRecovery("stall");
  }, STALLED_BUFFER_MS);
}

function onPlaybackConfirmed() {
  clearRecoveryTimer("stallTimer");
  if (state.player.status) {
    state.player.status = "";
    syncPlayerDOMFast();
  }
  if (recovery.attempts > 0 && recovery.stableTimer === null) {
    const generation = playerRequestId;
    recovery.stableTimer = setTimeout(() => {
      recovery.stableTimer = null;
      if (generation === playerRequestId && recovery.wantsPlayback && !audio.paused) {
        recovery.attempts = 0;
      }
    }, STABLE_PLAYBACK_MS);
  }
}

function normalizeRelPath(path) {
  return String(path || "").replace(/\\/g, "/");
}

function remapQueueAfterRefresh({ queue, index, position, playlist, refreshed }) {
  const current = queue[index];
  const source = remoteTrackSource(current);
  const tracks = withWorkContext(refreshed.tracks, {
    workno: refreshed.workno ?? current.workno,
    title: refreshed.title ?? current.workTitle,
    vas: refreshed.vas ?? current.workVas,
    circle_name: refreshed.circle_name ?? current.workCircle,
    age_category: refreshed.age_category ?? current.age_category,
    tags: refreshed.tags ?? current.workTags?.map((name) => ({ name })),
    live_source: current.live_source ?? source,
    live_category: current.live_category,
  });
  const sourceId = current.source_track_id ?? current.id;
  const chapters = tracks.filter((track) => track.source_track_id === sourceId);
  const mediaPosition = position + (current.start_seconds ?? 0);
  if (!playlist && source === "asmr18" && (current.source_track_id != null || chapters.length)) {
    // Renewed manifests can split one source into a different number of
    // chapters. Map the absolute time even when an old track ID survived.
    const sameSource = tracks.find((track) => track.id === sourceId);
    let segments = chapters;
    if (!segments.length && sameSource) segments = [sameSource];
    if (!segments.length && new Set(tracks.map((track) => track.source_track_id)).size === 1) {
      segments = tracks;
    }
    const active = segments.findIndex((track) =>
      mediaPosition >= (track.start_seconds ?? 0) &&
      (track.end_seconds == null || mediaPosition < track.end_seconds));
    if (active >= 0) {
      return {
        tracks: segments, index: active,
        position: mediaPosition - (segments[active].start_seconds ?? 0),
      };
    }
    if (!segments.length) return null;
    const replay = segments.findIndex((track) => track.id === current.id);
    return { tracks: segments, index: Math.max(0, replay), position: 0 };
  }

  const byId = new Map(tracks.map((track) => [track.id, track]));
  const byPath = new Map(tracks.map((track) => [normalizeRelPath(track.rel_path), track]));
  const updated = [];
  for (const track of queue) {
    if (track.workno !== current.workno || remoteTrackSource(track) !== source) {
      updated.push(track);
      continue;
    }
    const originalPath = normalizeRelPath(track.rel_path);
    const candidate = byId.get(track.id) ?? (originalPath && byPath.get(originalPath));
    // Audio versions in parallel folders often have identical ordinals.
    if (!candidate || (originalPath && normalizeRelPath(candidate.rel_path) !== originalPath)) return null;
    updated.push(candidate);
  }
  const duration = updated[index].duration;
  const nextPosition = duration > 0 && position >= duration ? 0 : position;
  return { tracks: updated, index, position: Math.max(0, nextPosition) };
}

function schedulePlaybackRecovery(reason, fallbackError = "自动恢复失败，请点击播放重试") {
  const track = state.player.track;
  if (!track || !recovery.wantsPlayback || !isRemoteTrack(track)) {
    pauseAudioInternally();
    state.player.playing = false;
    lastPlayTickMs = 0;
    state.player.status = "";
    state.player.error = fallbackError;
    renderPlayerOnly();
    return;
  }
  if (recovery.inFlight || recovery.retryTimer !== null || recovery.waitingForNetwork) return;
  clearRecoveryTimer("stallTimer");
  clearRecoveryTimer("stableTimer");
  if (!isBrowserOnline()) {
    pauseAudioInternally();
    waitForNetworkRecovery();
    return;
  }
  if (recovery.attempts >= RECOVERY_DELAYS_MS.length) {
    // The next online event can recover a failed queue without a manual tap.
    recovery.waitingForNetwork = true;
    pauseAudioInternally();
    state.player.playing = false;
    lastPlayTickMs = 0;
    state.player.status = "";
    state.player.error = fallbackError;
    renderPlayerOnly();
    return;
  }
  const delay = RECOVERY_DELAYS_MS[recovery.attempts];
  recovery.attempts += 1;
  pauseAudioInternally();
  state.player.playing = false;
  lastPlayTickMs = 0;
  state.player.error = "";
  state.player.status = reason === "stall" ? "缓冲超时，准备自动重试…" : "连接中断，准备自动重试…";
  renderPlayerOnly();
  const generation = playerRequestId;
  recovery.retryTimer = setTimeout(() => {
    recovery.retryTimer = null;
    if (generation !== playerRequestId || !recovery.wantsPlayback) return;
    executePlaybackRecovery(fallbackError).catch(reportRequestError);
  }, delay);
}

async function executePlaybackRecovery(fallbackError = "自动恢复失败，请点击播放重试") {
  const p = state.player;
  if (recovery.inFlight || !recovery.wantsPlayback || !p.track) return;
  if (!isBrowserOnline()) {
    waitForNetworkRecovery();
    return;
  }
  const request = new AbortController();
  recovery.inFlight = request;
  const generation = playerRequestId;
  const source = remoteTrackSource(p.track);
  const path = `/api/works/${encodeURIComponent(p.workno)}/sync-tracks?source=${source}`;
  p.status = "正在刷新播放地址…";
  renderPlayerOnly();

  let refreshed;
  try {
    refreshed = await api(path, {
      method: "POST",
      signal: AbortSignal.any([request.signal, AbortSignal.timeout(PLAYER_REQUEST_TIMEOUT)]),
    });
  } catch (error) {
    if (request.signal.aborted) return;
    console.warn("刷新地址失败，将重试原音轨", error.name);
  } finally {
    if (recovery.inFlight === request) recovery.inFlight = null;
  }
  if (request.signal.aborted || generation !== playerRequestId || !recovery.wantsPlayback) return;
  const position = getTrackPosition();
  let next = { index: p.queueIndex, position, tracks: p.queue };
  if (refreshed?.tracks?.length) {
    next = remapQueueAfterRefresh({
      queue: p.queue, index: p.queueIndex, position, playlist: p.playlist, refreshed,
    });
    if (!next) {
      recovery.wantsPlayback = false;
      p.status = "";
      p.error = QUEUE_CHANGED;
      renderPlayerOnly();
      return;
    }
  }
  await playQueueIndex(next.index, next.position, { tracks: next.tracks }, {
    forceReload: true, preservingRecovery: true, fallbackError,
  });
}

async function resumeTrack() {
  const { track, duration, queueIndex } = state.player;
  if (!track) return;
  const wasRecovering = Boolean(
    state.player.status || recovery.retryTimer !== null || recovery.waitingForNetwork,
  );
  cancelRecovery({ resetAttempts: true, clearStatus: true });
  recovery.wantsPlayback = true;
  if (track.start_seconds != null && duration > 0 && getTrackPosition() >= duration) {
    seekTrack(0);
  }
  const resumeAt = getTrackPosition();
  const needsReload = wasRecovering ||
    Boolean(audio.error) ||
    audio.networkState === MEDIA_NETWORK_NO_SOURCE ||
    (!hlsPlayer && !audio.src);
  if (needsReload) {
    await playQueueIndex(queueIndex, resumeAt, null, { forceReload: true });
    return;
  }
  try {
    await audio.play();
  } catch (err) {
    if (err.name === "AbortError" || err.name === "NotAllowedError") return;
    if (err.name === "NotSupportedError") {
      await playQueueIndex(queueIndex, resumeAt, null, { forceReload: true });
      return;
    }
    throw err;
  }
}

function buildHeartbeatPayload() {
  const p = state.player;
  if (!p.workno || !p.track || p.privateQueue || p.incognito) return null;
  accumulateListened();
  const delta = Number(unsentListenedSec.toFixed(2));
  unsentListenedSec = 0;
  return {
    workno: state.player.workno,
    track_id: state.player.track.id,
    position: Number(getTrackPosition().toFixed(2)),
    listened_delta: delta,
    track_duration: Number(getTrackDuration().toFixed(2)),
    queue: p.folderScope === null && !p.playlist ? null : {
      track_ids: state.player.queue.map((t) => t.id),
      current_index: state.player.queueIndex,
      folder_scope: p.folderScope ?? "",
      playback_rate: p.playbackRate,
      playlist: p.playlist,
    },
  };
}

async function sendHeartbeat(useBeacon = false) {
  const payload = buildHeartbeatPayload();
  if (!payload) return;
  if (useBeacon && navigator.sendBeacon) {
    navigator.sendBeacon("/api/history/heartbeat", JSON.stringify(payload));
    return;
  }
  try {
    const res = await api("/api/history/heartbeat", {
      method: "POST", body: payload, signal: AbortSignal.timeout(5000),
    });
    if (res?.recorded && state.detail?.workno === payload.workno &&
        state.detail.tracks?.some((track) => track.id === payload.track_id)) {
      state.detail.resume = {
        track_id: payload.track_id, position: payload.position,
        queue_ctx: JSON.stringify(payload.queue),
      };
      syncWorkResume();
    }
    if (res && res.auto_advanced && state.detail && state.detail.workno === payload.workno) {
      state.detail.progress = res.progress;
      const progress = document.getElementById("state-progress");
      if (progress && progress.value === progress.querySelector("option[selected]")?.value) {
        progress.value = res.progress;
        progress.querySelector("option[selected]")?.removeAttribute("selected");
        progress.selectedOptions[0]?.setAttribute("selected", "");
      }
    }
  } catch (error) {
    console.warn("保存收听进度失败", error.name);
  }
}

function resetHeartbeatTimer() {
  if (heartbeatTimer) clearInterval(heartbeatTimer);
  const ms = Math.max(5, state.heartbeatIntervalSec || 30) * 1000;
  heartbeatTimer = setInterval(() => {
    if (state.player.playing && state.player.track) {
      sendHeartbeat(false);
    }
  }, ms);
}

audio.addEventListener("play", () => {
  if (audio.paused) return;
  recovery.internalPause = false;
  recovery.wantsPlayback = true;
  state.player.playing = true;
  renderPlayerOnly();
});

audio.addEventListener("playing", () => {
  if (audio.paused) return;
  if (!lastPlayTickMs) lastPlayTickMs = performance.now();
  onPlaybackConfirmed();
  updateActiveSubtitle();
  syncPlayerDOMFast();
});

audio.addEventListener("waiting", () => {
  accumulateListened();
  lastPlayTickMs = 0;
  clearTimeout(subtitleTimer);
  startStallWatchdog();
});

audio.addEventListener("stalled", () => {
  startStallWatchdog();
});

audio.addEventListener("pause", () => {
  const internal = recovery.internalPause;
  recovery.internalPause = false;
  if (!audio.paused) return;
  clearRecoveryTimer("stallTimer");
  clearRecoveryTimer("stableTimer");
  clearTimeout(subtitleTimer);
  if (!internal && !audio.ended) {
    recovery.wantsPlayback = false;
    cancelRecovery({ resetAttempts: true, clearStatus: true });
  }
  if (!state.player.playing) return;
  accumulateListened();
  lastPlayTickMs = 0;
  state.player.playing = false;
  sendHeartbeat(false);
  renderPlayerOnly();
});

audio.addEventListener("seeking", () => {
  accumulateListened();
  lastPlayTickMs = 0;
});

audio.addEventListener("seeked", () => {
  if (state.player.playing && !audio.paused) lastPlayTickMs = performance.now();
  state.player.currentTime = getTrackPosition();
  updateActiveSubtitle();
  sendHeartbeat(false);
  syncPlayerDOMFast();
});

audio.addEventListener("loadedmetadata", () => {
  if (pendingSeek !== null) {
    if (Math.abs(audio.currentTime - pendingSeek) > 0.05) {
      audio.currentTime = pendingSeek;
    }
    pendingSeek = null;
  }
  state.player.currentTime = getTrackPosition();
  state.player.duration = getTrackDuration();
  sendHeartbeat(false);
  syncPlayerDOMFast();
});

audio.addEventListener("timeupdate", async () => {
  if (state.player.sleepDeadline && Date.now() >= state.player.sleepDeadline) {
    finishSleepTimer();
    return;
  }
  state.player.currentTime = getTrackPosition();
  const duration = getTrackDuration();
  if (duration > 0) state.player.duration = duration;
  updateActiveSubtitle();
  syncPlayerDOMFast();
  const end = state.player.track?.end_seconds;
  if (!audio.paused && pendingSeek === null && end != null && audio.currentTime >= end) {
    await advanceAfterTrack();
  }
});

audio.addEventListener("ended", async () => {
  if (audio.ended) await advanceAfterTrack();
});

audio.addEventListener("error", () => {
  if (!state.player.track || hlsPlayer || !audio.src) return;
  if (isRemoteTrack(state.player.track) && recovery.wantsPlayback) {
    schedulePlaybackRecovery("error", "音轨加载失败，请重试");
    return;
  }
  state.player.playing = false;
  lastPlayTickMs = 0;
  state.player.error = "音轨加载失败，请重试";
  renderPlayerOnly();
});

async function advanceAfterTrack() {
  if (trackStopPromise) return;
  const p = state.player;
  const next = p.queue[p.queueIndex + 1];
  const stopAtBoundary = p.sleepBoundary === "track" ||
    (p.sleepBoundary === "work" && next?.workno !== p.workno);
  if (!stopAtBoundary) {
    if (!p.sleepBoundary && p.repeat === "one") return playQueueIndex(p.queueIndex, 0);
    if (next) return playQueueIndex(p.queueIndex + 1, 0);
    if (p.repeat === "all") return playQueueIndex(0, 0);
  }
  p.sleepBoundary = "";
  recovery.wantsPlayback = false;
  cancelRecovery({ resetAttempts: true, clearStatus: true });
  const stopped = stopCurrentTrack();
  renderPlayerOnly();
  await stopped;
}

window.addEventListener("offline", () => {
  if (!recovery.wantsPlayback || !isRemoteTrack(state.player.track)) return;
  if (recovery.retryTimer !== null || recovery.stallTimer !== null || recovery.inFlight) {
    pauseAudioInternally();
    waitForNetworkRecovery();
  }
});

function onNetworkAvailable() {
  if (!isBrowserOnline()) return;
  if (state.player.subtitleRetry && state.player.track && !recovery.waitingForNetwork) {
    void loadSubtitles(state.player.track.id, playerRequestId);
  }
  if (!recovery.waitingForNetwork || !recovery.wantsPlayback || !state.player.track) return;
  recovery.waitingForNetwork = false;
  recovery.attempts = 0;
  executePlaybackRecovery().catch(reportRequestError);
}

window.addEventListener("online", onNetworkAvailable);

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden" && state.player.track) {
    sendHeartbeat(true);
  }
});

window.addEventListener("pagehide", () => {
  if (state.player.track) {
    sendHeartbeat(true);
  }
});

function updateActiveSubtitle() {
  const p = state.player;
  const lines = [];
  let boundary = Infinity;
  clearTimeout(subtitleTimer);
  for (const cue of p.cues) {
    if (cue.start > p.currentTime) {
      boundary = Math.min(boundary, cue.start);
      break;
    }
    if (cue.end > p.currentTime) {
      lines.push(cue.text);
      boundary = Math.min(boundary, cue.end);
    }
  }
  p.activeSubtitle = lines.join("\n");
  // Browser timeupdate events can skip short cues completely at 2×.
  if (p.playing && !audio.paused && Number.isFinite(boundary)) {
    const delay = Math.ceil(1000 * (boundary - p.currentTime) / p.playbackRate);
    subtitleTimer = setTimeout(() => {
      p.currentTime = getTrackPosition();
      updateActiveSubtitle();
      syncPlayerDOMFast();
    }, Math.max(16, delay));
  }
}

function syncPlayerDOMFast() {
  const seekEl = document.getElementById("player-seek");
  const elapsedEl = document.getElementById("player-elapsed");
  const durationEl = document.getElementById("player-duration");
  const subEl = document.getElementById("player-sub");
  if (seekEl && !seekEl.matches(":active")) {
    seekEl.max = String(Math.max(1, Math.floor(state.player.duration || 1)));
    seekEl.value = String(Math.floor(state.player.currentTime || 0));
    seekEl.style.setProperty("--played", `${100 * Number(seekEl.value) / Number(seekEl.max)}%`);
  }
  if (elapsedEl) elapsedEl.textContent = state.player.currentTime ? fmtSec(state.player.currentTime) : "00:00";
  if (durationEl) durationEl.textContent = fmtSec(state.player.duration);
  if (subEl) {
    const text = state.player.error || state.player.status || (state.player.showSubtitles ? state.player.activeSubtitle : "");
    if (subEl.textContent !== text) subEl.textContent = text;
    subEl.hidden = !text;
  }
  browserPlayer?.syncTime();
}

function subtitleRetryDelay(error, attempt) {
  const backoff = SUBTITLE_RETRY_DELAYS_MS[attempt];
  if (!backoff || !isBrowserOnline()) return null;
  if (error.retryAfter == null) return backoff;
  const header = error.retryAfter.trim();
  const wait = /^\d+$/.test(header) ? Number(header) * 1000 : Date.parse(header) - Date.now();
  return wait <= SUBTITLE_MAX_RETRY_MS ? Math.max(backoff, wait) : null;
}

async function loadSubtitles(trackId, requestId, attempt = 0) {
  subtitleTransfer?.abort();
  clearTimeout(subtitleTimer);
  clearTimeout(subtitleRetryTimer);
  const controller = new AbortController();
  subtitleTransfer = controller;
  const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(PLAYER_REQUEST_TIMEOUT)]);
  const p = state.player;
  p.subtitleRetry = false;
  p.subtitleFormat = "";
  p.subtitleStatus = "正在加载字幕…";
  try {
    const res = await api(`/api/subtitle/${trackId}`, { signal });
    if (controller.signal.aborted || requestId !== playerRequestId) return;
    p.cues = res.found && Array.isArray(res.cues)
      ? res.cues.filter((cue) => typeof cue.text === "string" && cue.text.trim() &&
          Number.isFinite(cue.start) && Number.isFinite(cue.end) && cue.end > cue.start)
        .sort((a, b) => a.start - b.start)
      : [];
    p.subtitleFormat = res.format?.toUpperCase() ?? "";
    p.subtitleStatus = res.found ? "" : "这首音轨没有字幕";
    if (res.found && !p.cues.length) p.subtitleStatus = "字幕中没有可显示的时间轴";
  } catch (error) {
    if (controller.signal.aborted || requestId !== playerRequestId) return;
    const transient = SUBTITLE_RETRY_STATUS.has(error.status) ||
      error.name === "TypeError" || error.name === "TimeoutError";
    const delay = transient ? subtitleRetryDelay(error, attempt) : null;
    // A network change must not bypass upstream cooldowns.
    p.subtitleRetry = transient && delay === null && error.retryAfter == null;
    p.subtitleStatus = p.subtitleRetry ? "字幕暂不可用，联网后会重试" : "字幕加载失败，请稍后再试";
    if (delay !== null) {
      p.subtitleStatus = "字幕暂不可用，稍后重试…";
      subtitleRetryTimer = setTimeout(() => {
        if (requestId === playerRequestId && !controller.signal.aborted) {
          void loadSubtitles(trackId, requestId, attempt + 1);
        }
      }, delay);
    }
  }
  updateActiveSubtitle();
  if (p.queueOpen) renderPlayerOnly();
  syncPlayerDOMFast();
}

function stopCurrentTrack() {
  if (trackStopPromise) return trackStopPromise;
  const heartbeat = sendHeartbeat(false);
  state.player.playing = false;
  lastPlayTickMs = 0;
  pauseAudioInternally();
  trackStopPromise = heartbeat.finally(() => {
    trackStopPromise = null;
  });
  return trackStopPromise;
}

function clearPlaybackSource() {
  if (hlsRecoveryTimer !== null) {
    clearTimeout(hlsRecoveryTimer);
    hlsRecoveryTimer = null;
  }
  if (hlsPlayer) {
    hlsPlayer.destroy();
    hlsPlayer = null;
  }
  audio.removeAttribute("src");
  audio.load();
}

function isHLSStream(track) {
  return track.streamIsHLS === true || /\.m3u8(?:$|[?#])/i.test(track.stream_url || "");
}

function buildHlsConfig(startPosition) {
  return {
    startPosition: startPosition > 0 ? startPosition : -1,
    lowLatencyMode: false,
    maxBufferLength: 90,
    maxMaxBufferLength: 300,
    backBufferLength: 90,
    maxBufferHole: 0.5,
    nudgeMaxRetry: 6,
    manifestLoadPolicy: {
      default: {
        maxTimeToFirstByteMs: 35_000,
        maxLoadTimeMs: 45_000,
        timeoutRetry: { maxNumRetry: 4, retryDelayMs: 500, maxRetryDelayMs: 4000 },
        errorRetry: { maxNumRetry: 4, retryDelayMs: 1000, maxRetryDelayMs: 8000 },
      },
    },
    playlistLoadPolicy: {
      default: {
        maxTimeToFirstByteMs: 35_000,
        maxLoadTimeMs: 45_000,
        timeoutRetry: { maxNumRetry: 4, retryDelayMs: 500, maxRetryDelayMs: 4000 },
        errorRetry: { maxNumRetry: 4, retryDelayMs: 1000, maxRetryDelayMs: 8000 },
      },
    },
    fragLoadPolicy: {
      default: {
        maxTimeToFirstByteMs: 35_000,
        maxLoadTimeMs: 120_000,
        timeoutRetry: { maxNumRetry: 6, retryDelayMs: 500, maxRetryDelayMs: 4000 },
        errorRetry: { maxNumRetry: 6, retryDelayMs: 500, maxRetryDelayMs: 8000 },
      },
    },
  };
}

function canReusePlaybackSource(prevTrack, nextTrack) {
  if (!prevTrack || !nextTrack || state.player.error || state.player.status) return false;
  if (prevTrack.source_track_id == null || prevTrack.source_track_id !== nextTrack.source_track_id) {
    return false;
  }
  if (audio.error || audio.networkState === MEDIA_NETWORK_NO_SOURCE) return false;
  return audio.readyState > 0 && Boolean(hlsPlayer || audio.src);
}

function revokePlayerRecording() {
  if (state.player.track) state.player.privateQueue = true;
  unsentListenedSec = 0;
  lastPlayTickMs = 0;
  browserPlayer?.sync();
}

function syncPlaybackAge(age) {
  const p = state.player;
  if (!p.track) return;
  if (!visibleLibraryWork(p.track, age)) {
    document.getElementById("player-preview")?.close();
    void resetPlayer({ keepPreferences: true }).catch(reportRequestError);
    return;
  }
  p.queue = p.queue.filter((track) => visibleLibraryWork(track, age));
  p.queueIndex = p.queue.indexOf(p.track);
}

async function resetPlayer({ keepPreferences = false } = {}) {
  ++playerRequestId;
  subtitleTransfer?.abort();
  clearTimeout(subtitleTimer);
  clearTimeout(subtitleRetryTimer);
  browserPlayer?.closeOverlay();
  recovery.wantsPlayback = false;
  cancelRecovery({ resetAttempts: true, clearStatus: true });
  const stopped = stopCurrentTrack();
  clearPlaybackSource();
  pendingSeek = null;
  closePlayerOverlay(false);
  setSleepTimer(0);
  Object.assign(state.player, {
    workno: "",
    workTitle: "",
    workVas: [],
    track: null,
    queue: [],
    queueIndex: 0,
    folderScope: "",
    queueOpen: false,
    currentTime: 0,
    duration: 0,
    incognito: keepPreferences && state.player.incognito,
    privateQueue: false,
    playlist: false,
    playbackRate: 1,
    panel: "queue",
    subtitleStatus: "",
    subtitleFormat: "",
    subtitleRetry: false,
    cues: [],
    activeSubtitle: "",
    status: "",
    error: "",
  });
  browserPlayer?.sync();
  await stopped;
}

function applyQueueSelection(p, track, nextQueue, preservingRecovery) {
  if (p.panel === "chapters" && !track.chapters?.length) p.panel = "queue";
  if (preservingRecovery) return;
  if (p.sleepBoundary === "track" && p.track?.id !== track.id) p.sleepBoundary = "";
  if (p.sleepBoundary === "work" && p.workno !== track.workno) p.sleepBoundary = "";
  if (!nextQueue) return;
  p.folderScope = nextQueue.folderScope;
  p.playlist = Boolean(nextQueue.playlist);
  // Only a new, explicit queue selection can resume recording.
  p.privateQueue = p.incognito;
  unsentListenedSec = 0;
  if (nextQueue.playbackRate !== undefined) p.playbackRate = nextQueue.playbackRate;
}

async function playQueueIndex(
  idx,
  resumeSec = null,
  nextQueue = null,
  { forceReload = false, preservingRecovery = false, fallbackError = "音轨加载失败，请重试" } = {},
) {
  const p = state.player;
  const tracks = nextQueue?.tracks ?? p.queue;
  const tr = tracks[idx];
  if (!tr) return;
  const requestId = ++playerRequestId;
  if (preservingRecovery) {
    cancelRecovery({ resetAttempts: false, clearStatus: false });
  } else {
    cancelRecovery({ resetAttempts: true, clearStatus: true });
  }
  recovery.wantsPlayback = true;

  const duration = tr.duration ?? 0;
  let startAt = Math.max(0, resumeSec ?? tr.play_position ?? 0);
  if (tr.start_seconds != null && duration > 0 && startAt >= duration) startAt = 0;
  const mediaStart = startAt + (tr.start_seconds ?? 0);

  if (!forceReload && canReusePlaybackSource(p.track, tr)) {
    // Capture outgoing segment history synchronously before updating track state.
    sendHeartbeat(false);
    const advancing = !nextQueue && idx === p.queueIndex + 1;
    applyQueueSelection(p, tr, nextQueue, preservingRecovery);
    Object.assign(p, {
      workno: tr.workno,
      workTitle: tr.workTitle,
      workVas: tr.workVas,
      queue: tracks,
      queueIndex: idx,
      track: tr,
      duration,
      error: "",
      cues: [],
      activeSubtitle: "",
    });
    const isContinuousRollover = advancing && !audio.paused && !audio.ended && resumeSec === 0 &&
      audio.currentTime >= mediaStart &&
      audio.currentTime - mediaStart < SEGMENT_ROLLOVER_TOLERANCE_SECONDS;
    if (!isContinuousRollover) {
      pendingSeek = null;
      audio.currentTime = mediaStart;
    }
    p.currentTime = getTrackPosition();
    const resolvedDuration = getTrackDuration();
    if (resolvedDuration > 0) p.duration = resolvedDuration;
    if (!audio.paused) lastPlayTickMs = performance.now();
    audio.playbackRate = p.playbackRate;
    loadSubtitles(tr.id, requestId);
    render();
    if (audio.paused) {
      try {
        await audio.play();
      } catch (err) {
        if (requestId !== playerRequestId || err.name === "AbortError" || err.name === "NotAllowedError" || p.error) return;
        p.error = "音轨加载失败，请重试";
        renderPlayerOnly();
      }
    }
    return;
  }

  await stopCurrentTrack();
  if (requestId !== playerRequestId) return;
  if (state.browseQuery && !visibleLibraryWork(tr, playbackAge())) {
    recovery.wantsPlayback = false;
    throw new Error("音轨不符合当前分级");
  }

  clearPlaybackSource();
  applyQueueSelection(p, tr, nextQueue, preservingRecovery);
  Object.assign(p, {
    workno: tr.workno,
    workTitle: tr.workTitle,
    workVas: tr.workVas,
    queue: tracks,
    queueIndex: idx,
    track: tr,
    currentTime: startAt,
    duration,
    error: "",
    cues: [],
    activeSubtitle: "",
  });
  pendingSeek = mediaStart > 0 ? mediaStart : null;
  const streamURL = `/api/stream/${tr.id}`;
  if (isHLSStream(tr) && !audio.canPlayType("application/vnd.apple.mpegurl")) {
    if (!window.Hls?.isSupported()) {
      p.error = "当前浏览器不支持 HLS 播放";
      render();
      return;
    }
    hlsPlayer = new window.Hls(buildHlsConfig(mediaStart));
    // Split chapters share an HLS instance but have different request IDs.
    const stream = hlsPlayer;
    hlsPlayer.loadSource(streamURL);
    hlsPlayer.attachMedia(audio);
    let networkRecoveries = 0;
    let mediaRecoveries = 0;
    const resumeAfterRecovery = () => {
      if (!recovery.resumeOnHlsReady || hlsPlayer !== stream) return;
      recovery.resumeOnHlsReady = false;
      if (audio.paused) {
        audio.play().catch((error) => {
          if (hlsPlayer !== stream || error.name === "AbortError") return;
          if (error.name === "NotAllowedError") {
            p.error = "浏览器已暂停自动续播，请点击播放";
            renderPlayerOnly();
            return;
          }
          schedulePlaybackRecovery("error");
        });
      }
    };
    if (window.Hls.Events?.FRAG_BUFFERED) {
      hlsPlayer.on(window.Hls.Events.FRAG_BUFFERED, () => {
        if (hlsPlayer === stream) networkRecoveries = 0;
      });
    }
    if (window.Hls.Events?.MANIFEST_PARSED) {
      hlsPlayer.on(window.Hls.Events.MANIFEST_PARSED, resumeAfterRecovery);
    }
    if (window.Hls.Events?.MEDIA_ATTACHED) {
      hlsPlayer.on(window.Hls.Events.MEDIA_ATTACHED, resumeAfterRecovery);
    }
    hlsPlayer.on(window.Hls.Events.ERROR, (_event, data) => {
      if (!data.fatal || hlsPlayer !== stream) return;
      const errorTypes = window.Hls.ErrorTypes;
      const errorDetails = window.Hls.ErrorDetails;
      const responseCode = Number(data.response?.code || 0);
      const isManifestError = data.details === (errorDetails?.MANIFEST_LOAD_ERROR ?? "manifestLoadError") ||
        data.details === (errorDetails?.MANIFEST_LOAD_TIMEOUT ?? "manifestLoadTimeOut");
      const needsUpstreamRefresh = REFRESH_TRIGGER_HTTP_CODES.has(responseCode);
      if (data.type === errorTypes?.NETWORK_ERROR && !needsUpstreamRefresh && networkRecoveries < HLS_MAX_RECOVERIES) {
        networkRecoveries += 1;
        if (isManifestError && typeof hlsPlayer?.loadSource === "function") {
          recovery.resumeOnHlsReady = recovery.wantsPlayback;
          if (hlsRecoveryTimer !== null) clearTimeout(hlsRecoveryTimer);
          hlsRecoveryTimer = setTimeout(() => {
            hlsRecoveryTimer = null;
            if (hlsPlayer === stream) {
              hlsPlayer.loadSource(streamURL);
            }
          }, HLS_MANIFEST_RETRY_DELAY_MS);
          return;
        }
        if (typeof hlsPlayer?.startLoad === "function") {
          hlsPlayer.startLoad();
          return;
        }
      }
      if (data.type === errorTypes?.MEDIA_ERROR && mediaRecoveries < HLS_MAX_RECOVERIES && typeof hlsPlayer?.recoverMediaError === "function") {
        mediaRecoveries += 1;
        recovery.resumeOnHlsReady = !audio.paused || p.playing;
        hlsPlayer.recoverMediaError();
        return;
      }
      schedulePlaybackRecovery("error", "播放源加载失败，请检查代理设置或重新采集该作品");
    });
  } else {
    audio.src = streamURL;
  }
  audio.playbackRate = p.playbackRate;
  loadSubtitles(tr.id, requestId);
  render();

  try {
    await audio.play();
  } catch (err) {
    if (requestId !== playerRequestId || err.name === "AbortError" || err.name === "NotAllowedError" || p.error) return;
    if (isRemoteTrack(tr) && recovery.wantsPlayback) {
      schedulePlaybackRecovery("error", fallbackError);
      return;
    }
    p.error = fallbackError;
    renderPlayerOnly();
  }
}

async function playSavedQueue(tracks, index, { playlist = false } = {}) {
  await playQueueIndex(index, 0, { tracks, folderScope: null, playlist });
}

function pausePlayback() {
  recovery.wantsPlayback = false;
  recovery.resumeOnHlsReady = false;
  cancelRecovery();
  audio.pause();
  renderPlayerOnly();
}

async function initPlayer(layout) {
  const { createBrowserPlayer } = await import("./player.js");
  const p = state.player;
  // Some mobile browsers switch transports without an offline event.
  const connection = navigator.connection;
  let transport = connection?.type;
  connection?.addEventListener("change", () => {
    if (transport === connection.type) return;
    transport = connection.type;
    if (transport !== "none") onNetworkAvailable();
  });
  const skip = (delta) => {
    const position = getTrackPosition() + delta;
    seekTrack(p.duration > 0 ? Math.min(position, p.duration) : position);
  };
  browserPlayer = createBrowserPlayer({
    player: p, audio, notify, render, userID: layout.dataset.userId,
    actions: {
      play: () => resumeTrack().catch(reportRequestError),
      pause: pausePlayback,
      stop: pausePlayback,
      nexttrack: () => playQueueIndex(p.queueIndex + 1, 0).catch(reportRequestError),
      previoustrack: () => playQueueIndex(p.queueIndex - 1, 0).catch(reportRequestError),
      seekto: ({ seekTime }) => seekTrack(seekTime),
      seekforward: ({ seekOffset }) => skip(seekOffset ?? SEEK_STEP_SECONDS),
      seekbackward: ({ seekOffset }) => skip(-(seekOffset ?? SEEK_STEP_SECONDS)),
    },
  });
}

async function loadResumePlayer(region, age) {
  try {
    const history = await api(`/api/history/recent?limit=1&age=${encodeURIComponent(age)}`, {
      signal: AbortSignal.timeout(PLAYER_REQUEST_TIMEOUT),
    });
    if (!region.isConnected || region.dataset.age !== age) return;
    const entry = history.items?.[0];
    if (!entry) return;
    const speed = historyRate(historyQueue(entry));
    const position = entry.position ? fmtSec(entry.position) : "00:00";
    region.innerHTML = `<button type="button" class="player-resume" data-action="resume-recent"
        data-entry="${esc(JSON.stringify(entry))}">
      <img src="/api/cover/${encodeURIComponent(entry.workno)}" alt="" width="54" height="54">
      <span><strong>接着听 · ${esc(entry.work_title)}</strong>
        <small>${esc(entry.track_name)} · ${position} · ${speed}×</small></span>
      ${icon("play")}
    </button>`;
  } catch (error) {
    if (!region.isConnected || region.dataset.age !== age) return;
    console.warn("读取最近播放失败", error.name);
    region.innerHTML = '<button type="button" data-action="reload-resume">重新加载接着听</button>';
  }
}

function syncPlayerPage() {
  browserPlayer?.sync();
  const region = document.getElementById("resume-player");
  if (!region) return;
  const age = playbackAge();
  if (region.dataset.age === age) return;
  region.dataset.age = age;
  region.replaceChildren();
  void loadResumePlayer(region, age);
}

let discovery;

function startApp() {
  initializeWorkspace().catch(reportRequestError);
}

async function initializeWorkspace() {
  applyTheme();
  const layout = document.querySelector(".layout");
  if (!layout) return;
  systemLight.addEventListener("change", applyTheme);
  const userId = Number(layout.dataset.userId);
  setLibraryUser({ id: userId });
  await initPlayer(layout);
  state.heartbeatIntervalSec = Number(layout.dataset.heartbeatInterval);
  resetHeartbeatTimer();
  syncPage();
  connectTaskSSE();

  const ctx = {
    state, userId, api, esc, icon, notify, render, renderWorkGrid, getFavorites,
    openWorkDrawer, requestPage, copyDisplayedText, startPlayFromTree, revokePlayerRecording,
  };
  const modules = [
    refreshMissingRatings(api).then((changed) => { if (changed) render(); }),
    import("./calendar.js").then(({ initCalendar }) => initCalendar(ctx)),
    import("./detail.js").then(({ initDetail }) => initDetail(ctx)),
    import("./discovery.js").then(({ initDiscovery }) => {
      discovery = initDiscovery(ctx);
    }),
    import("./personal.js").then(({ initPersonal }) => initPersonal(ctx)),
  ];
  for (const result of await Promise.allSettled(modules)) {
    if (result.status === "rejected") reportRequestError(result.reason);
  }

  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  if (timezone && !document.cookie.split("; ").includes(`otoha_timezone=${timezone}`)) {
    document.cookie = `otoha_timezone=${timezone}; Path=/; SameSite=Lax`;
    if (state.tab === "history") refreshPage().catch(reportRequestError);
  }

  // Older versions stored the view preference only in localStorage.
  if (!document.cookie.split("; ").some((cookie) => cookie.startsWith("otoha_view="))) {
    const view = readPreference("view", "grid");
    if (view === "table") {
      document.cookie = "otoha_view=table; Path=/; Max-Age=31536000; SameSite=Lax";
      if (state.tab === "works" && !new URL(location.href).searchParams.has("view")) {
        refreshPage().catch(reportRequestError);
      }
    }
  }
}

function connectTaskSSE() {
  if (sseSource) sseSource.close();
  sseSource = new EventSource("/api/tasks/events");
  let isInitial = true;
  sseSource.onmessage = (ev) => {
    let snap;
    try {
      snap = JSON.parse(ev.data);
    } catch (error) {
      if (error.name !== "SyntaxError") throw error;
      console.warn("无法解析后台任务状态", error.name);
      return;
    }
    const previous = state.task;
    state.task = snap;
    updateTaskNotification(snap, previous, isInitial);
    isInitial = false;
    syncTaskIndicator();
    if (state.tab === "settings" &&
        (JSON.stringify(snap.asmr_sync) !== JSON.stringify(previous.asmr_sync) ||
         JSON.stringify(snap.asmr18_preview) !== JSON.stringify(previous.asmr18_preview))) {
      window.htmx.ajax("GET", "/ui/settings/task", {
        source: "#asmrone-checkpoint",
        target: "#asmrone-checkpoint",
        swap: "innerHTML",
      }).catch((error) => { if (error) reportRequestError(error); });
    }
    if (previous.running && !snap.running && state.tab === "works") {
      refreshPage().catch(reportRequestError);
    }
  };
}

function showTaskNotification(snapshot) {
  taskNotification?.dismiss();
  const tone = snapshot.phase === "error" ? "error" : snapshot.phase === "done" ? "success" : "info";
  const cancelLabel = snapshot.running
    ? (snapshot.phase === "syncing_asmrone" ? "暂停并保存断点" : "中断任务")
    : "";
  taskNotification = notify(snapshot.message, { tone, cancelLabel });
}

function updateTaskNotification(snapshot, previous, isInitial) {
  const sameTask = snapshot.started_at === previous.started_at;
  if (snapshot.running) {
    if (previous.running && sameTask) {
      taskNotification?.updateMessage(snapshot.message);
    } else {
      showTaskNotification(snapshot);
    }
    return;
  }

  const isTerminal = ["done", "cancelled", "error"].includes(snapshot.phase);
  const isNewStatus = previous.running || !sameTask ||
    snapshot.phase !== previous.phase || snapshot.message !== previous.message;
  const shouldAnnounce = !isInitial || previous.running || snapshot.phase === "error";
  if (isTerminal && isNewStatus && shouldAnnounce) {
    showTaskNotification(snapshot);
  }
}

function reportRequestError(error) {
  notify(error?.message || "请求未完成", { tone: "error" });
}

function bindSearchSuggestions(form) {
  const input = form.querySelector("#search-input");
  const list = form.querySelector("#search-suggestions");
  let timer;
  let request;
  let isComposing = false;
  let activeIndex = -1;

  function close() {
    clearTimeout(timer);
    timer = undefined;
    request?.abort();
    request = undefined;
    activeIndex = -1;
    list.replaceChildren();
    list.hidden = true;
    input.setAttribute("aria-expanded", "false");
    input.removeAttribute("aria-activedescendant");
  }

  function createOption({ title, workno, live_source: liveSource, live_category: liveCategory }, index) {
    const option = document.createElement("button");
    option.type = "button";
    option.tabIndex = -1;
    option.className = "search-suggestion";
    option.id = `search-suggestion-${index}`;
    option.setAttribute("role", "option");
    option.setAttribute("aria-selected", "false");
    const titleText = document.createElement("span");
    titleText.className = "search-suggestion-title";
    titleText.textContent = title;
    const worknoText = document.createElement("span");
    worknoText.className = "search-suggestion-workno";
    worknoText.textContent = workno;
    option.append(titleText, worknoText);
    // Keep focus on the input until click, including in browsers that do not focus buttons.
    option.addEventListener("mousedown", (event) => event.preventDefault());
    option.addEventListener("click", () => {
      input.focus({ preventScroll: true });
      close();
      openWorkDrawer(workno, { liveSource, liveCategory }).catch(reportRequestError);
    });
    return option;
  }

  async function load(keyword) {
    timer = undefined;
    const controller = new AbortController();
    request = controller;
    const params = new URLSearchParams(new FormData(form));
    params.set("q", keyword);
    params.set("page", "1");
    params.set("page_size", String(searchSuggestionLimit));
    try {
      const endpoint = form.dataset.searchEndpoint ?? "/api/search";
      const { items } = await api(`${endpoint}?${params}`, { signal: controller.signal });
      if (request !== controller || !items?.length) return;
      list.replaceChildren(...items.map(createOption));
      list.hidden = false;
      input.setAttribute("aria-expanded", "true");
    } catch (error) {
      if (request === controller) reportRequestError(error);
    } finally {
      if (request === controller) request = undefined;
    }
  }

  function schedule() {
    close();
    const keyword = input.value.trim();
    if (keyword) timer = setTimeout(() => load(keyword), searchSuggestionDelay);
  }

  input.addEventListener("input", (event) => {
    if (!isComposing && !event.isComposing) schedule();
  });
  input.addEventListener("compositionstart", () => {
    isComposing = true;
    close();
  });
  input.addEventListener("compositionend", () => {
    isComposing = false;
    schedule();
  });
  input.addEventListener("keydown", (event) => {
    if (isComposing || event.isComposing) return;
    if (event.key === "Escape" && (timer !== undefined || request || !list.hidden)) {
      event.preventDefault();
      close();
      return;
    }
    if (list.hidden) return;
    if (event.key === "Enter" && activeIndex >= 0) {
      event.preventDefault();
      list.children[activeIndex].click();
      return;
    }
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    event.preventDefault();
    list.children[activeIndex]?.setAttribute("aria-selected", "false");
    const count = list.children.length;
    if (event.key === "ArrowDown") {
      activeIndex = (activeIndex + 1) % count;
    } else {
      activeIndex = activeIndex <= 0 ? count - 1 : activeIndex - 1;
    }
    const option = list.children[activeIndex];
    option.setAttribute("aria-selected", "true");
    input.setAttribute("aria-activedescendant", option.id);
    option.scrollIntoView({ block: "nearest" });
  });
  form.addEventListener("focusout", (event) => {
    if (!form.contains(event.relatedTarget)) close();
  });
  form.addEventListener("submit", close);
  return { form, close };
}

function currentPageURL() {
  return location.pathname + location.search;
}

async function requestPage(url, { navigate = false, keepDrawer = false, catalog = "" } = {}) {
  await window.htmx.ajax("GET", url, {
    source: "#page-content",
    target: "#page-content",
    swap: "innerHTML",
    headers: {
      "X-Otoha-Catalog": catalog,
      "X-Otoha-Navigate": navigate ? "1" : "0",
      "X-Otoha-Keep-Drawer": keepDrawer ? "1" : "0",
    },
  }).catch((error) => {
    if (error) throw error;
    // HTMX rejects without a value when a newer navigation aborts the request.
  });
}

function refreshPage() {
  return requestPage(currentPageURL());
}

function refreshWorks() {
  if (state.tab === "works") return refreshPage();
}

let swappedDrawerRequest = 0;
let drawerResponseStatus;

async function openWorkDrawer(workno, { edit = false, preserveInput = false, liveSource, liveCategory, cached = false, trackID, age } = {}) {
  const requestId = ++drawerRequestId;
  drawerResponseStatus = undefined;
  const query = new URLSearchParams();
  const ageMode = age ?? new URLSearchParams(state.browseQuery).get("age");
  if (ageMode) query.set("age", ageMode);
  if (edit) query.set("edit", "1");
  if (liveSource) query.set("live_source", liveSource);
  if (liveCategory) query.set("live_category", liveCategory);
  if (!liveSource && Number.isSafeInteger(trackID) && trackID > 0) query.set("track_id", trackID);
  const url = `/ui/works/${encodeURIComponent(workno)}${query.size ? "?" + query : ""}`;
  const failureMessage = liveSource ? "无法从所选音源获取作品或音轨" : "无法打开作品详情";
  await window.htmx.ajax(liveSource && !cached ? "POST" : "GET", url, {
    source: "#drawer-region",
    target: "#drawer-region",
    swap: "innerHTML",
    headers: {
      "X-Otoha-Drawer": String(requestId),
      "X-Otoha-Preserve-Input": preserveInput ? "1" : "0",
    },
  }).catch((error) => {
    if (requestId !== drawerRequestId) return;
    if (!liveSource) throw error ?? new Error("无法连接到作品详情");
    throw new Error(failureMessage, { cause: error });
  });
  if (requestId !== drawerRequestId) return null;
  if (swappedDrawerRequest !== requestId) {
    const error = new Error(failureMessage);
    error.status = drawerResponseStatus;
    throw error;
  }
  return state.detail;
}

function reopenWorkDrawer(options = {}) {
  const work = state.detail;
  return openWorkDrawer(work.workno, {
    ...options,
    liveSource: work.live_source,
    liveCategory: work.live_category,
    cached: true,
  });
}

function isCurrentWorkDrawer(workno, requestId) {
  return !drawerClosing && drawerRequestId === requestId && state.detail?.workno === workno;
}

function finishClosingDrawer() {
  drawerClosing = false;
  state.selectedWorkno = "";
  state.detail = null;
  document.querySelector(".drawer")?.remove();
  document.querySelector(".work-card.selected, .works-table tr.selected")?.classList.remove("selected");
}

function closeWorkDrawer() {
  ++drawerRequestId;
  if (!state.detail || drawerClosing) return;
  document.querySelector('.drawer [data-attachment-preview][open] video')?.pause();
  const drawer = document.querySelector(".drawer");
  if (!drawer || reducedMotion.matches) {
    cancelDrawerMotion();
    finishClosingDrawer();
    return;
  }
  const from = drawerMotion ? readDrawerPose(drawer) : DRAWER_VISIBLE;
  drawerClosing = true;
  startDrawerMotion(drawer, from);
}

function readDrawerPose(drawer) {
  const style = getComputedStyle(drawer);
  return { transform: style.transform, opacity: style.opacity };
}

function cancelDrawerMotion() {
  drawerMotion?.animation.cancel();
  drawerMotion = null;
}

function startDrawerMotion(drawer, from, elapsed = 0) {
  cancelDrawerMotion();
  const closing = drawerClosing;
  drawer.inert = closing;
  const to = closing ? DRAWER_HIDDEN : DRAWER_VISIBLE;
  const timing = closing ? DRAWER_EXIT : DRAWER_ENTER;
  const animation = drawer.animate([from, to], { ...timing, fill: "both" });
  animation.currentTime = elapsed;
  drawerMotion = { animation, from, closing };
  animation.finished.then(() => {
    if (drawerMotion?.animation !== animation) return;
    cancelDrawerMotion();
    if (closing) finishClosingDrawer();
  }, () => {}); // Replaced renders cancel the old animation after saving its time.
}

function captureDrawerState(drawer) {
  if (!drawer) return null;
  return {
    workno: drawer.dataset.workno,
    scrollTop: drawer.scrollTop,
    editorOpen: isDrawerEditorOpen(),
    motion: drawerMotion && {
      from: drawerMotion.from,
      elapsed: drawerMotion.animation.currentTime ?? 0,
      interruptedPose: drawerMotion.closing !== drawerClosing ? readDrawerPose(drawer) : null,
    },
  };
}

function syncDrawerMotion(previous) {
  const drawer = document.querySelector(".drawer");
  if (!drawer) return;
  if (previous?.workno === drawer.dataset.workno) {
    drawer.scrollTop = previous.scrollTop;
  }
  if (reducedMotion.matches) {
    if (drawerClosing) finishClosingDrawer();
    return;
  }
  if (previous?.motion) {
    const { from, elapsed, interruptedPose } = previous.motion;
    if (interruptedPose) startDrawerMotion(drawer, interruptedPose);
    else startDrawerMotion(drawer, from, elapsed);
  } else if (!previous) {
    startDrawerMotion(drawer, DRAWER_HIDDEN);
  }
}

const settingsDisclosureMotion = new WeakMap();

function toggleSettingsDisclosure(summary) {
  const section = summary.parentElement;
  const content = summary.nextElementSibling;
  const opening = !section.open || section.hasAttribute("data-closing");
  const previous = settingsDisclosureMotion.get(section);
  const from = section.getBoundingClientRect().height;
  settingsDisclosureMotion.delete(section);
  previous?.cancel();

  const finish = () => {
    section.open = opening;
    section.removeAttribute("data-disclosing");
    section.removeAttribute("data-closing");
    summary.removeAttribute("aria-expanded");
    content.inert = false;
  };
  section.open = opening;
  const to = section.getBoundingClientRect().height;
  if (reducedMotion.matches || from === to) {
    finish();
    return;
  }

  section.open = true;
  section.setAttribute("data-disclosing", "");
  section.toggleAttribute("data-closing", !opening);
  summary.setAttribute("aria-expanded", String(opening));
  content.inert = !opening;
  const animation = section.animate(
    [{ height: `${from}px` }, { height: `${to}px` }],
    { duration: 240, easing: DRAWER_ENTER.easing, fill: "both" },
  );
  settingsDisclosureMotion.set(section, animation);
  const settle = () => {
    if (settingsDisclosureMotion.get(section) !== animation) return;
    settingsDisclosureMotion.delete(section);
    finish();
    animation.cancel();
  };
  animation.finished.then(settle, settle);
}

reducedMotion.addEventListener("change", () => {
  if (!reducedMotion.matches) return;
  drawerMotion?.animation.finish();
  for (const section of document.querySelectorAll(".settings-page details[data-disclosing]")) {
    settingsDisclosureMotion.get(section)?.finish();
  }
});

document.addEventListener("toggle", ({ target }) => {
  if (!(target instanceof HTMLDetailsElement)) return;
  if (target.matches("[data-work-attachments]")) {
    if (!target.open) target.querySelector("[data-attachment-preview][open] video")?.pause();
    return;
  }
  if (!target.matches("[data-attachment-preview]")) return;
  if (!target.open) {
    target.querySelector("video")?.pause();
    return;
  }
  const media = target.querySelector("template[data-attachment-media]");
  if (media) media.replaceWith(media.content.cloneNode(true));
}, true);

document.addEventListener("keydown", (e) => {
  if (e.defaultPrevented || e.isComposing) return;
  if (e.key === "Escape") {
    if (document.getElementById("player-preview")?.open) return;
    if (closePlaylistPicker()) {
      e.preventDefault();
      render();
      return;
    }
    if (document.getElementById("playlist-picker")?.open) {
      e.preventDefault();
      return;
    }
    if (closeDropdown(true)) {
      e.preventDefault();
      return;
    }
    const tools = document.querySelector(".drawer-tools[open]");
    if (tools) {
      e.preventDefault();
      tools.open = false;
      tools.querySelector("summary").focus();
      return;
    }
    if (closePlayerOverlay()) {
      e.preventDefault();
      return;
    }
    if (state.detail) {
      e.preventDefault();
      closeWorkDrawer();
    }
  }
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
    const search = document.getElementById("search-input");
    if (search) {
      e.preventDefault();
      search.focus();
    }
  }
});

function historyQueue(entry) {
  if (!entry.queue_ctx) return {};
  try {
    return JSON.parse(entry.queue_ctx) ?? {};
  } catch (error) {
    console.warn("历史队列损坏，将仅恢复当前音轨", error.name);
    return {};
  }
}

function historyRate(snapshot) {
  return PLAYBACK_RATES.includes(snapshot.playback_rate) ? snapshot.playback_rate : 1;
}

function workResumeTrack() {
  const detail = state.detail;
  if (!detail?.resume || detail.resume.position <= 0) return null;
  return detail.tracks?.find((track) => track.id === detail.resume.track_id);
}

function syncWorkResume() {
  const region = document.getElementById("resume-work");
  if (!region) return;
  const track = workResumeTrack();
  if (!track) {
    region.replaceChildren();
    return;
  }
  const entry = state.detail.resume;
  const speed = historyRate(historyQueue(entry));
  region.innerHTML = `<button type="button" class="player-resume" data-action="resume-work">
    ${icon("play")}
    <span><strong>继续上次收听</strong><small>${esc(playerTrackName(track))}</small></span>
    <small>${fmtSec(entry.position)} · ${speed}×</small>
  </button>`;
}

function playbackAge() {
  return new URLSearchParams(state.browseQuery).get("age") ?? "general";
}

async function playRestoredQueue(queue, index, position) {
  const track = queue.tracks[index];
  const source = remoteTrackSource(track);
  if (!source) return playQueueIndex(index, position, queue);
  const generation = playerRequestId;
  const age = playbackAge();
  const path = `/api/works/${encodeURIComponent(track.workno)}/sync-tracks?source=${source}`;
  const refreshed = await api(path, {
    method: "POST", signal: AbortSignal.timeout(PLAYER_REQUEST_TIMEOUT),
  });
  if (generation !== playerRequestId || age !== playbackAge()) return;
  if (!refreshed.tracks?.length) throw new Error("当前音源没有可恢复的音轨");
  const restored = remapQueueAfterRefresh({
    queue: queue.tracks, index, position, playlist: queue.playlist, refreshed,
  });
  if (!restored) throw new Error(QUEUE_CHANGED);
  await playQueueIndex(restored.index, restored.position, { ...queue, tracks: restored.tracks });
}

async function resumeFromHistory(entry) {
  const saved = historyQueue(entry);
  const playbackRate = historyRate(saved);
  if (saved.playlist && Number.isSafeInteger(entry.id)) {
    const requestId = playerRequestId;
    const age = playbackAge();
    const { tracks } = await api(`/api/history/${entry.id}/queue?age=${encodeURIComponent(age)}`, {
      signal: AbortSignal.timeout(PLAYER_REQUEST_TIMEOUT),
    });
    if (requestId !== playerRequestId || playbackAge() !== age) return;
    const idx = tracks.findIndex((track) => track.id === entry.track_id);
    if (idx < 0) throw new Error("上次的音轨已移除或不符合当前分级");
    await playRestoredQueue({
      tracks, folderScope: null, playlist: true, playbackRate,
    }, idx, entry.position);
    return;
  }
  const det = await openWorkDrawer(entry.workno, { trackID: entry.track_id });
  if (!det) return;

  const tracks = det.tracks || [];
  const trackById = new Map(tracks.map((track) => [track.id, track]));
  const segmentsBySource = new Map();
  for (const track of tracks) {
    if (track.source_track_id == null) continue;
    if (!segmentsBySource.has(track.source_track_id)) segmentsBySource.set(track.source_track_id, []);
    segmentsBySource.get(track.source_track_id).push(track);
  }
  const legacySegment = segmentsBySource.get(entry.track_id)?.find((track) =>
    entry.position >= track.start_seconds && (track.end_seconds == null || entry.position < track.end_seconds));
  const trackId = legacySegment?.id ?? entry.track_id;
  const resumePosition = entry.position - (legacySegment?.start_seconds ?? 0);
  let queue = [];
  let folderScope = "";

  if (Array.isArray(saved.track_ids)) {
    queue = saved.track_ids.flatMap((id) => {
      const track = trackById.get(id);
      return track ? [track] : segmentsBySource.get(id) ?? [];
    });
    folderScope = saved.folder_scope ?? "";
  }
  let idx = queue.findIndex((track) => track.id === trackId);
  if (idx < 0) {
    queue = tracks;
    folderScope = "";
    idx = queue.findIndex((track) => track.id === trackId);
  }
  if (queue.length > 0) {
    await playRestoredQueue({
      tracks: withWorkContext(queue, det),
      folderScope,
      playbackRate,
    }, Math.max(0, idx), idx < 0 ? 0 : resumePosition);
  } else {
    render();
  }
}

function withWorkContext(tracks, work) {
  const tags = (work.tags ?? []).map(({ name }) => name);
  return tracks.map((track) => ({
    ...track,
    workno: work.workno,
    workTitle: work.title,
    workVas: work.vas || [],
    workCircle: work.circle_name,
    workTags: tags,
    age_category: work.age_category,
    live_source: work.live_source,
    live_category: work.live_category,
  }));
}

async function startPlayFromTree(trackId, parentFolderRel, position, playbackRate) {
  if (!state.detail || !state.detail.tracks) return;
  const all = state.detail.tracks;
  const scoped = all.filter((t) => {
    const slash = t.rel_path.replace(/\\/g, "/");
    const lastSlash = slash.lastIndexOf("/");
    const dir = lastSlash >= 0 ? slash.slice(0, lastSlash) : "";
    return dir === parentFolderRel;
  });
  const queue = scoped.length > 0 ? scoped : all;
  const idx = queue.findIndex((t) => t.id === trackId);
  if (idx < 0) return;
  await playQueueIndex(idx, position ?? (queue[idx].play_position > 2 ? queue[idx].play_position : 0), {
    tracks: withWorkContext(queue, state.detail),
    folderScope: parentFolderRel,
    playbackRate,
  });
}

function renderPageHeading(title, count = null, actions = "") {
  return `
    <div class="page-heading">
      <div><h1>${title}</h1>${count === null ? "" : `<span class="page-count">${count.toLocaleString("zh-CN")} 部作品</span>`}</div>
      ${actions ? `<div class="page-actions">${actions}</div>` : ""}
    </div>`;
}

function renderEmptyState(glyph, title, hint, action = "") {
  return `<div class="empty-state">${icon(glyph)}<h2>${title}</h2><p>${hint}</p>${action}</div>`;
}

function renderFavoriteButton(workno, className = "icon-button", work) {
  const saved = isFavorite(workno);
  const label = saved ? "取消收藏" : "收藏作品";
  return `<button class="${className}${saved ? " active" : ""}" data-action="toggle-favorite"
    data-workno="${esc(workno)}" ${work ? `data-work="${esc(JSON.stringify(work))}"` : ""} aria-label="${label}" aria-pressed="${saved}" title="${label}">${icon("heart")}</button>`;
}

const DLSITE_ORIGIN = "https://www.dlsite.com";
const DLSITE_WORKNO = /^[RBV]J(?:\d{6}|\d{8})$/;
const DLSITE_PRODUCT_PATH = /^\/[a-z][a-z-]*\/work\/(?:=|%3d)\/product_id\/([RBV]J(?:\d{6}|\d{8}))(?:\.html)?\/?$/i;

function dlsiteWorkURL(work) {
  const candidates = [work.workno, work.original_workno]
    .filter((value) => typeof value === "string")
    .map((value) => value.trim().toUpperCase());
  const workno = candidates.find((value) => DLSITE_WORKNO.test(value));
  if (typeof work.source_url === "string" && URL.canParse(work.source_url)) {
    const source = new URL(work.source_url);
    const product = source.pathname.match(DLSITE_PRODUCT_PATH)?.[1].toUpperCase();
    if (source.protocol === "https:" && !source.username && !source.password && !source.port &&
        (source.hostname === "www.dlsite.com" || source.hostname === "dlsite.com") &&
        product && (!workno || product === workno)) return source.href;
  }

  if (workno) {
    const general = work.age_category === 1;
    const sectionByPrefix = { RJ: general ? "home" : "maniax", BJ: "books", VJ: general ? "soft" : "pro" };
    return `${DLSITE_ORIGIN}/${sectionByPrefix[workno.slice(0, 2)]}/work/=/product_id/${workno}.html`;
  }
  const title = typeof work.title === "string" ? work.title.trim() : "";
  const keyword = title || candidates.find(Boolean);
  return keyword ? `${DLSITE_ORIGIN}/home/fsr/=/keyword/${encodeURIComponent(keyword)}` : DLSITE_ORIGIN;
}

function renderDLsiteLink(work, className, text = "") {
  const label = `在 DLsite 查看 ${work.title || work.workno || "作品"}`;
  return `<a class="dlsite-link ${className}" href="${esc(dlsiteWorkURL(work))}" target="_blank"
    rel="noopener noreferrer" aria-label="${esc(label)}" title="${esc(label)}">${text ? `<span>${esc(text)}</span>` : ""}${icon("external")}</a>`;
}

function liveWorkAttributes(work) {
  const source = work?.live_source;
  if (source !== "asmrone" && source !== "asmr18") return "";
  return ` data-live-source="${source}"${work.live_category ? ` data-live-category="${esc(work.live_category)}"` : ""}`;
}

function favoriteCoverURL(work) {
  if (work.live_source && typeof work.cover_url === "string" && URL.canParse(work.cover_url)) {
    const cover = new URL(work.cover_url);
    if (cover.protocol === "https:" && !cover.username && !cover.password) return cover.href;
  }
  return `/api/cover/${encodeURIComponent(work.workno)}`;
}

function renderWorkGrid(works) {
  return `<div class="card-grid">
    ${works.map((work) => {
      const workno = esc(work.workno);
      const creators = [...new Set([work.circle_name, ...(work.vas || [])].filter(Boolean))].join(" · ");
      const tags = (work.tags || []).slice(0, 2);
      return `<article data-work-card="${workno}" class="work-card${state.selectedWorkno === work.workno ? " selected" : ""}">
        <button class="work-card-open" data-action="open-work" data-workno="${workno}"${liveWorkAttributes(work)} aria-label="查看 ${esc(work.title)}">
          <span class="work-cover">
            ${icon("headphones")}
            <img src="${esc(favoriteCoverURL(work))}" loading="lazy" decoding="async" referrerpolicy="no-referrer" alt="" />
            <span class="cover-overlay"><span class="cover-play">${icon("chevron-right")}</span></span>
          </span>
          <span class="work-card-body">
            <span class="work-card-kicker"><span class="mono">${workno}</span>${ageBadgeHTML(work.age_category)}
              ${work.has_subtitle ? `<span class="badge badge-sfw">字幕</span>` : ""}
            </span>
            <span class="work-card-title" title="${esc(work.title)}">${esc(work.title)}</span>
            ${creators ? `<span class="work-card-meta" title="${esc(creators)}">${esc(creators)}</span>` : ""}
            ${tags.length ? `<span class="work-card-tags">${tags.map((tag) => `<span class="tag-pill">${esc(tag.name)}</span>`).join("")}</span>` : ""}
          </span>
        </button>
        ${renderFavoriteButton(work.workno, "icon-button card-favorite", work)}
        ${renderDLsiteLink(work, "card-dlsite")}
        ${work.live_source ? `<button type="button" class="card-credits icon-button"
          data-action="work-credits" data-workno="${workno}"${liveWorkAttributes(work)}
          aria-label="查看创作者和系列" title="查看创作者和系列">${icon("users")}</button>` : ""}
      </article>`;
    }).join("")}
  </div>`;
}

function renderFavoritesTab() {
  const params = new URLSearchParams(location.search);
  const order = params.get("release_order");
  const { works, total, page, count } = favoritePage(
    getFavorites(), playbackAge(), order, Number(params.get("page")), state.favoriteFilter,
  );
  const controls = `
    <a class="button-link" href="/calendar?section=follows&amp;age=${esc(playbackAge())}" hx-boost="true" hx-target="#page-content">关注</a>
    <a class="button-link" href="/calendar?section=bookmarks&amp;age=${esc(playbackAge())}" hx-boost="true" hx-target="#page-content">预告收藏</a>
    <select id="favorite-order" aria-label="收藏排序">
      <option value="">最近收藏</option>
      <option value="desc" ${order === "desc" ? "selected" : ""}>最新发售</option>
      <option value="asc" ${order === "asc" ? "selected" : ""}>最早发售</option>
    </select>`;
  const pager = count > 1 ? `<nav class="pagination" aria-label="收藏页码">
    <button data-favorite-page="${page - 1}" ${page === 1 ? "disabled" : ""}>上一页</button>
    <form id="favorite-jump"><input aria-label="跳转页码" type="number" required min="1" max="${count}" value="${page}" name="page"/> / ${count}
      <button>跳转</button></form>
    <button data-favorite-page="${page + 1}" ${page === count ? "disabled" : ""}>下一页</button>
  </nav>` : "";
  const filter = state.favoriteFilter;
  const heading = renderPageHeading("我的收藏", total, controls);
  if (!filter && !total) {
    if (getFavorites().length) {
      return heading + renderEmptyState("heart", "当前分级下没有收藏", "可以在个人偏好中更改分级设置。");
    }
    return heading + renderEmptyState("heart", "还没有收藏", "点击作品卡片或播放器上的心形图标即可收藏。",
      `<a class="primary button-link" href="/${esc(state.browseQuery)}" hx-boost="true" hx-target="#page-content" hx-swap="innerHTML">浏览作品</a>`);
  }
  const search = `<form id="favorite-filter" class="local-filter">
    <input type="search" name="keyword" aria-label="筛选收藏" value="${esc(filter)}"
      placeholder="筛选标题、编号、社团、声优或标签"/>
    <button type="submit">筛选</button>
    ${filter ? '<button type="button" data-action="clear-favorite-filter">清空</button>' : ""}
  </form>`;
  const results = works.length ? renderWorkGrid(works) + pager
    : renderEmptyState("search", "没有符合条件的收藏", "换个关键词或清空筛选。");
  return heading + search + results;
}

function renderPlayerButton(action, glyph, label, attrs = "", className = "") {
  return `<button type="button" class="icon-button ${className}" data-action="${action}" aria-label="${label}" title="${label}" ${attrs}>${icon(glyph)}</button>`;
}

function playerTrackName(track) {
  return track.title || track.rel_path?.split(/[\\/]/).pop() || "";
}

function renderTrackCopyButton(track, control) {
  const name = track && playerTrackName(track);
  return name
    ? renderPlayerButton("copy-text", "copy", `复制音轨名称 ${esc(name)}`,
      `data-copy-text="${esc(name)}" data-copy-control="${control}"`)
    : "";
}

async function copyDisplayedText(text) {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      window.prompt("浏览器未允许自动复制，请手动复制以下内容。", text);
      return;
    }
    notify("已复制", { tone: "success" });
    return;
  }
  window.prompt("当前浏览器无法自动复制，请手动复制以下内容。", text);
}

function renderPlayerInfo(p) {
  if (!p.track) return '<p class="queue-empty">尚未选择音轨</p>';
  const track = p.track;
  const source = remoteTrackSource(track);
  const sourceName = { asmrone: "ASMR.one", asmr18: "ASMR18" }[source] ?? "本地";
  const format = track.rel_path?.match(/\.(mp3|wav|flac|m4a|aac|ogg|opus|webm|wma|alac|aiff)$/i);
  const duration = p.queue.every(({ duration }) => duration > 0)
    ? p.queue.reduce((total, track) => total + track.duration, 0) : 0;
  const fields = [
    ["音源", `${sourceName} · ${p.workno}`],
    ["版本", normalizeRelPath(track.rel_path).split("/").slice(0, -1).join(" / ")],
    ["格式", isHLSStream(track) ? "HLS" : format?.[1].toUpperCase()],
    ["时长", p.duration > 0 ? fmtSec(p.duration) : ""],
    ["队列", `${p.queueIndex + 1} / ${p.queue.length}${duration ? " · " + fmtSec(duration) : ""}`],
    ["字幕", p.subtitleFormat],
    ["分级", ["未分级", "全年龄", "R15", "R18"][track.age_category]],
  ];
  const facet = (kind, label) =>
    `<button type="button" data-action="filter-${kind}" data-val="${esc(label)}">${esc(label)}</button>`;
  return `<section class="player-now">
    <button type="button" data-action="player-art" class="player-record" aria-label="预览封面">
      <img src="/api/cover/${encodeURIComponent(p.workno)}" alt="" class="${p.playing ? "spinning" : ""}">
    </button>
    <div id="player-meter" aria-hidden="true" hidden></div>
    <h3>${esc(playerTrackName(track))}</h3>
    <p>${esc(p.workTitle)}</p>
    <div class="player-meta-links">
      ${track.workCircle ? facet("circle", track.workCircle) : ""}
      ${p.workVas.map((label) => facet("va", label)).join("")}
      ${(track.workTags ?? []).map((label) => facet("tag", label)).join("")}
    </div>
    <dl>${fields.filter(([, value]) => value).map(([label, value]) =>
      `<dt>${label}</dt><dd>${esc(value)}</dd>`).join("")}</dl>
    <div class="player-meta-links">
      <button type="button" data-action="player-library-add">添加音轨到列表</button>
      <button type="button" data-action="player-work-add">添加作品到列表</button>
    </div>
  </section>`;
}

function renderPlayerTimeline(p) {
  if (p.panel === "chapters") {
    return (p.track?.chapters ?? []).map(({ start, title }) =>
      `<button type="button" class="player-line" data-action="player-chapter" data-start="${Number(start)}">
        <time>${start ? fmtSec(start) : "00:00"}</time><span>${esc(title)}</span>
      </button>`).join("");
  }
  return `<div class="player-subtitle-tools">
      <button type="button" data-action="toggle-player-subtitles" aria-pressed="${p.showSubtitles}">页内悬浮</button>
      <button type="button" data-action="player-pip">跨应用字幕</button>
    </div>
    ${p.subtitleStatus ? `<p class="queue-empty">${esc(p.subtitleStatus)}</p>` : ""}
    ${p.cues.map((cue, index) =>
      `<button type="button" class="player-line" data-action="player-cue" data-index="${index}">
        <time>${cue.start ? fmtSec(cue.start) : "00:00"}</time><span>${esc(cue.text)}</span>
      </button>`).join("")}`;
}

function renderQueueItems(p) {
  if (p.panel === "info") return renderPlayerInfo(p);
  if (p.panel !== "queue") return renderPlayerTimeline(p);
  if (!p.queue.length) return '<p class="queue-empty">队列为空</p>';
  return p.queue.map((track, index) => `
    <div class="queue-track-row">
      <button type="button" class="queue-track ${index === p.queueIndex ? "active" : ""}" data-action="player-queue-track" data-index="${index}" ${index === p.queueIndex ? 'aria-current="true"' : ""}>
        <span class="queue-track-index">${index === p.queueIndex && p.playing ? icon("play") : index + 1}</span>
        <span class="queue-track-meta">
          <strong>${esc(playerTrackName(track))}</strong>
          <span>${esc(track.workTitle)}</span>
        </span>
        <span class="queue-duration">${fmtSec(track.duration)}</span>
      </button>
      ${renderTrackCopyButton(track, `queue-${index}`)}
    </div>
  `).join("");
}

function renderQueueDrawer() {
  const p = state.player;
  const panels = { queue: "队列", info: "正在播放", subtitles: "字幕" };
  if (p.track?.chapters?.length) panels.chapters = "章节";
  const visibility = `aria-hidden="${!p.queueOpen}"${p.queueOpen ? "" : " inert"}`;
  return `
    <button type="button" id="queue-scrim" class="queue-scrim" tabindex="-1" aria-label="关闭播放队列"
      data-action="toggle-queue" data-overlay="scrim" ${visibility}></button>
    <aside class="queue-drawer" id="player-queue" aria-labelledby="queue-title" ${visibility}>
      <header class="queue-header">
        <div><h2 id="queue-title">${panels[p.panel]}</h2>
          <span>${p.queue.length} 首音轨${p.privateQueue ? " · 无痕" : ""}</span>
        </div>
        ${renderPlayerButton("toggle-queue", "close", "关闭队列", 'id="queue-close"')}
      </header>
      <nav class="player-panels" aria-label="播放选项">
        ${Object.entries(panels).map(([panel, label]) =>
          `<button type="button" data-action="player-panel" data-panel="${panel}" aria-pressed="${p.panel === panel}">${label}</button>`).join("")}
      </nav>
      <div class="queue-items">${renderQueueItems(p)}</div>
      ${p.error && isRemoteTrack(p.track) ? '<button type="button" data-action="player-refresh">刷新地址并重试</button>' : ""}
      ${p.subtitleRetry ? '<button type="button" data-action="retry-subtitles">重试字幕</button>' : ""}
      <div class="queue-preferences">
        <select id="player-rate" aria-label="播放速度">
          ${PLAYBACK_RATES.map((rate) => `<option value="${rate}" ${p.playbackRate === rate ? "selected" : ""}>${rate}×</option>`).join("")}
        </select>
        <select id="player-repeat" aria-label="循环模式">
          ${Object.entries(REPEAT_LABELS).map(([key, label]) =>
            `<option value="${key}" ${p.repeat === key ? "selected" : ""}>${label}</option>`).join("")}
        </select>
        <button type="button" class="${p.incognito ? "active" : ""}" data-action="toggle-incognito" aria-pressed="${p.incognito}" title="无痕收听时不记录历史或进度">无痕收听</button>
      </div>
    </aside>
  `;
}

function renderSleepChoices() {
  const { sleepDeadline: deadline, sleepBoundary, track } = state.player;
  const time = deadline ? new Date(deadline).toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
  }) : "";
  const boundaries = { track: "播完当前音轨停止", work: "播完当前作品停止" };
  const label = deadline ? `将在 ${time} 暂停` : "睡眠定时";
  return `
    <strong>${boundaries[sleepBoundary] ?? label}</strong>
    ${[5, 15, 30, 60].map((minutes) => `<button type="button" data-action="set-sleep-timer" data-minutes="${minutes}">${minutes} 分钟</button>`).join("")}
    ${Object.entries(boundaries).map(([key, text]) =>
      `<button type="button" data-action="set-sleep-timer" data-boundary="${key}" ${track ? "" : "disabled"}>${text}</button>`).join("")}
    ${deadline || sleepBoundary ? '<button type="button" data-action="set-sleep-timer" data-minutes="0">取消定时</button>' : ""}
  `;
}

function setSleepMenuOpen(open, restoreFocus = true) {
  if (state.player.sleepMenuOpen === open) return;
  state.player.sleepMenuOpen = open;
  const menu = document.getElementById("player-timer-menu");
  const trigger = document.getElementById("player-timer-trigger");
  trigger?.setAttribute("aria-expanded", String(open));
  if (!open && restoreFocus) trigger?.focus({ preventScroll: true });
  if (!menu) return;
  if (open) menu.innerHTML = renderSleepChoices();
  menu.inert = !open;
  menu.setAttribute("aria-hidden", String(!open));
}

function setSleepTimer(minutes, boundary = "") {
  const p = state.player;
  clearTimeout(sleepTimer);
  sleepTimer = null;
  p.sleepDeadline = 0;
  p.sleepBoundary = boundary;
  if (minutes === 0) return;
  const delay = minutes * 60_000;
  p.sleepDeadline = Date.now() + delay;
  sleepTimer = setTimeout(finishSleepTimer, delay);
}

function finishSleepTimer() {
  setSleepTimer(0);
  pausePlayback();
}

function setQueueOpen(open, restoreFocus = true) {
  if (state.player.queueOpen === open) return;
  const drawer = document.getElementById("player-queue");
  const scrim = document.getElementById("queue-scrim");
  const trigger = document.querySelector('#player-bar [data-action="toggle-queue"]');
  if (!open && drawer?.querySelector('.dropdown-trigger[aria-expanded="true"]')) {
    closeDropdown(false, { immediate: true });
  }

  state.player.queueOpen = open;
  trigger?.setAttribute("aria-expanded", String(open));
  if (!open && restoreFocus) trigger?.focus({ preventScroll: true });
  for (const surface of [drawer, scrim]) {
    if (!surface) continue;
    surface.inert = !open;
    surface.setAttribute("aria-hidden", String(!open));
  }
  if (open) document.getElementById("queue-close")?.focus({ preventScroll: true });
  browserPlayer?.sync();
}

function selectPlayerPanel(panel) {
  if (state.playerCollapsed) togglePlayerCollapse();
  setSleepMenuOpen(false, false);
  state.player.panel = panel;
  const list = document.querySelector("#player-queue .queue-items");
  if (list) list.scrollTop = 0;
  renderPlayerOnly();
  if (!state.player.queueOpen) setQueueOpen(true);
  document.querySelector('#player-queue [data-panel][aria-pressed="true"]')?.focus();
}

function previewPlayerCover(workno) {
  const dialog = document.createElement("dialog");
  dialog.id = "player-preview";
  dialog.setAttribute("aria-label", "作品封面");
  dialog.innerHTML = `<button type="button" aria-label="关闭预览">
    <img alt="作品封面" src="/api/cover/${encodeURIComponent(workno)}">
  </button>`;
  dialog.addEventListener("click", () => dialog.close());
  dialog.addEventListener("close", () => dialog.remove(), { once: true });
  document.body.append(dialog);
  dialog.showModal();
}

function closePlayerOverlay(restoreFocus = true) {
  if (state.player.queueOpen) {
    setQueueOpen(false, restoreFocus);
    return true;
  }
  if (!state.player.sleepMenuOpen) return false;
  setSleepMenuOpen(false, restoreFocus);
  return true;
}

function togglePlayerCollapse() {
  const collapsed = !state.playerCollapsed;
  state.playerCollapsed = collapsed;
  savePreference("player-collapsed", String(collapsed));
  if (collapsed) closePlayerOverlay(false);

  const bar = document.getElementById("player-bar");
  const dock = document.getElementById("player-dock");
  bar.closest(".layout").classList.toggle("player-collapsed", collapsed);
  const visible = collapsed ? dock : bar;
  const hidden = collapsed ? bar : dock;
  visible.inert = false;
  visible.setAttribute("aria-hidden", "false");
  const toggle = document.getElementById(collapsed ? "player-expand" : "player-collapse");
  toggle.focus({ preventScroll: true });
  hidden.inert = true;
  hidden.setAttribute("aria-hidden", "true");
}

function renderPlayerHTML() {
  const p = state.player;
  const canPause = p.playing || (recovery.wantsPlayback && p.status);
  const collapsed = state.playerCollapsed;
  const title = p.track ? playerTrackName(p.track) : "尚未播放";
  const dockTitle = p.track ? p.workTitle || p.workno || title : title;
  const cover = p.workno
    ? `<img src="/api/cover/${encodeURIComponent(p.workno)}" alt="" />`
    : icon("headphones");
  const trackAttr = p.track ? ` data-track-id="${esc(p.track.id)}"` : "";
  const liveAttrs = p.track?.live_source === "asmr18" && !p.track.live_category
    ? "" : liveWorkAttributes(p.track);
  const workDetailsAttrs = p.workno
    ? `data-action="open-work" data-workno="${esc(p.workno)}"${liveAttrs}${trackAttr} data-live-cached="1" aria-controls="drawer-region" title="查看作品详情"`
    : "disabled";
  const credit = p.workVas.join(" / ") || p.workTitle;
  const subtitle = p.error || p.status || (p.showSubtitles ? p.activeSubtitle : "");
  const favorite = Boolean(p.workno && isFavorite(p.workno));
  const muted = audio.muted || audio.volume === 0;
  const maxSeek = Math.max(1, Math.floor(p.duration));
  const seekValue = Math.min(maxSeek, Math.floor(p.currentTime));
  return `
    <div class="player-shell">
      <footer class="player-bar" id="player-bar" aria-label="播放器" aria-hidden="${collapsed}" ${collapsed ? "inert" : ""}>
        <div class="player-info">
          <button type="button" class="player-work-details" ${workDetailsAttrs}>
            <span class="player-cover">${cover}</span>
            <span class="player-track-meta">
              <span class="player-track-title" title="${esc(title)}"><span>${esc(title)}</span></span>
              ${credit ? `<span class="player-work-sub" title="${esc(credit)}">${esc(credit)}</span>` : ""}
            </span>
          </button>
          ${renderTrackCopyButton(p.track, "bar")}
          ${renderPlayerButton("toggle-favorite", "heart", favorite ? "移出收藏" : "收藏作品",
            `data-workno="${esc(p.workno)}" aria-pressed="${favorite}" ${p.workno ? "" : "disabled"}`)}
        </div>

        <div class="player-center">
          <div class="player-controls">
            ${renderPlayerButton("player-prev", "previous", "上一首", p.queueIndex <= 0 ? "disabled" : "")}
            ${renderPlayerButton("player-toggle", canPause ? "pause" : "play", canPause ? "暂停" : "播放", p.track ? "" : "disabled", "player-play")}
            ${renderPlayerButton("player-next", "next", "下一首", p.queueIndex + 1 >= p.queue.length ? "disabled" : "")}
          </div>
          <div class="player-seek-row">
            <button type="button" class="icon-button player-seek-step" data-action="player-seek-back"
              aria-label="倒退 ${SEEK_STEP_SECONDS} 秒" title="倒退 ${SEEK_STEP_SECONDS} 秒" ${p.track ? "" : "disabled"}>−${SEEK_STEP_SECONDS}</button>
            <span id="player-elapsed" class="player-elapsed mono">${p.currentTime ? fmtSec(p.currentTime) : "00:00"}</span>
            <input id="player-seek" type="range" min="0" max="${maxSeek}" value="${seekValue}" aria-label="播放进度" style="--played:${100 * seekValue / maxSeek}%" ${p.track ? "" : "disabled"} />
            <span id="player-duration" class="player-duration mono">${fmtSec(p.duration)}</span>
            <button type="button" class="icon-button player-seek-step" data-action="player-seek-forward"
              aria-label="快进 ${SEEK_STEP_SECONDS} 秒" title="快进 ${SEEK_STEP_SECONDS} 秒" ${p.track ? "" : "disabled"}>+${SEEK_STEP_SECONDS}</button>
          </div>
        </div>

        <div class="player-tools">
          ${p.incognito || p.privateQueue ? '<span class="player-private">无痕</span>' : ""}
          ${renderPlayerButton("player-panel", "captions", "字幕时间轴", 'data-panel="subtitles"')}
          ${renderPlayerButton("toggle-sleep-menu", "timer", "睡眠定时", `id="player-timer-trigger" aria-expanded="${p.sleepMenuOpen}" aria-controls="player-timer-menu"`, p.sleepDeadline || p.sleepBoundary ? "active" : "")}
          ${renderPlayerButton("toggle-queue", "queue", "播放队列", `aria-expanded="${p.queueOpen}" aria-controls="player-queue"`)}
          <div class="player-volume">
            ${renderPlayerButton("toggle-mute", muted ? "volume-off" : "volume", muted ? "取消静音" : "静音", `aria-pressed="${muted}"`)}
            <input id="player-volume" type="range" min="0" max="100" step="1" value="${Math.round(audio.volume * 100)}" aria-label="音量" style="--played:${muted ? 0 : audio.volume * 100}%" />
          </div>
          ${renderPlayerButton("toggle-player-collapse", "chevron-down", "收起播放栏",
            'id="player-collapse" aria-controls="player-bar" aria-expanded="true"', "player-collapse")}
        </div>
        <div class="player-timer-menu" id="player-timer-menu" aria-label="睡眠定时"
          aria-hidden="${!p.sleepMenuOpen}" ${p.sleepMenuOpen ? "" : "inert"}>
          ${renderSleepChoices()}
        </div>
      </footer>
      <aside id="player-dock" class="player-dock" aria-label="迷你播放器"
        aria-hidden="${!collapsed}" ${collapsed ? "" : "inert"}>
        <button type="button" class="player-work-details" ${workDetailsAttrs}>
          <span class="player-cover">${cover}</span>
          <span class="player-dock-meta">
            <span class="player-dock-title" title="${esc(dockTitle)}">${esc(dockTitle)}</span>
            ${p.track && title !== dockTitle ? `<span class="player-dock-track" title="${esc(title)}">${esc(title)}</span>` : ""}
          </span>
        </button>
        ${renderTrackCopyButton(p.track, "dock")}
        ${renderPlayerButton("player-toggle", canPause ? "pause" : "play", canPause ? "暂停" : "播放",
          `id="player-dock-toggle" ${p.track ? "" : "disabled"}`, "player-dock-toggle")}
        ${renderPlayerButton("toggle-player-collapse", "chevron-up", "展开播放栏",
          'id="player-expand" aria-controls="player-bar" aria-expanded="false"', "player-dock-expand")}
      </aside>
      <button type="button" id="player-sub" class="subtitle-line" data-action="player-caption"
        title="点击查看时间轴，拖动调整位置" aria-live="polite" ${subtitle ? "" : "hidden"}>${esc(subtitle)}</button>
      ${renderQueueDrawer()}
    </div>
  `;
}

function renderPlayerOnly() {
  const existing = document.querySelector(".player-shell");
  if (!existing) return;
  if (existing.querySelector('.dropdown-trigger[aria-expanded="true"]')) {
    closeDropdown(true, { immediate: true });
  }
  const focusedButton = captureButtonFocus(existing);
  const focusedField = existing.contains(document.activeElement) ? document.activeElement.id : "";
  const queueScrollTop = existing.querySelector(".queue-items")?.scrollTop;
  const template = document.createElement("template");
  template.innerHTML = renderPlayerHTML();
  const player = template.content.firstElementChild;
  // Keep animated surfaces mounted while refreshing their controls and content.
  for (const selector of [".player-info", ".player-center", ".player-tools", "#player-sub"]) {
    existing.querySelector(selector).replaceWith(player.querySelector(selector));
  }
  for (const selector of ["#player-dock", "#player-queue"]) {
    existing.querySelector(selector).replaceChildren(...player.querySelector(selector).childNodes);
  }
  if (state.player.sleepMenuOpen) {
    existing.querySelector("#player-timer-menu").replaceChildren(...player.querySelector("#player-timer-menu").childNodes);
  }
  bindPlayerInputs();
  enhanceDropdowns(existing, icon("chevron-down"));
  const queue = existing.querySelector(".queue-items");
  if (queue && queueScrollTop !== undefined) queue.scrollTop = queueScrollTop;
  browserPlayer?.sync();
  restoreButtonFocus(existing, focusedButton);
  if (focusedField) document.getElementById(focusedField)?.focus({ preventScroll: true });
}

function captureButtonFocus(scope) {
  const button = document.activeElement;
  if (!scope?.contains(button) || !button.matches("button:focus-visible")) return null;
  return { data: { ...button.dataset }, form: button.form?.id || "" };
}

function restoreButtonFocus(scope, focusedButton) {
  if (!scope || !focusedButton) return;
  const button = [...scope.querySelectorAll("button:enabled")].find((candidate) =>
    !candidate.closest("[inert]") && (candidate.form?.id || "") === focusedButton.form &&
    Object.keys(candidate.dataset).length === Object.keys(focusedButton.data).length &&
    Object.entries(focusedButton.data).every(([key, value]) => candidate.dataset[key] === value)
  );
  button?.focus({ preventScroll: true });
}

function sidebarCollapseLabel() {
  return state.sidebarCollapsed ? "展开导航文字" : "折叠为图标栏";
}

function sidebarVisibilityLabel() {
  return state.sidebarHidden ? "展开侧边栏" : "收起侧边栏";
}

function updateSidebarToggle(button, expanded, label) {
  button.setAttribute("aria-expanded", String(expanded));
  button.setAttribute("aria-label", label);
  button.title = label;
}

function syncSidebarPresentation() {
  const sidebar = document.getElementById("library-sidebar");
  if (!sidebar) return;
  const visibilityToggle = document.querySelector(".sidebar-visibility-toggle");
  if (state.sidebarHidden && sidebar.contains(document.activeElement)) {
    visibilityToggle.focus({ preventScroll: true });
  }
  sidebar.closest(".layout").classList.toggle("sidebar-collapsed", state.sidebarCollapsed);
  sidebar.setAttribute("aria-hidden", String(state.sidebarHidden));
  sidebar.toggleAttribute("inert", state.sidebarHidden);
  updateSidebarToggle(sidebar.querySelector(".sidebar-toggle"), !state.sidebarCollapsed, sidebarCollapseLabel());
  updateSidebarToggle(visibilityToggle, !state.sidebarHidden, sidebarVisibilityLabel());
}

function captureDrawerInputs(drawer) {
  if (!drawer || drawer.dataset.workno !== state.detail?.workno || drawerClosing) return [];
  const inputs = [];
  const editor = document.getElementById("drawer-metadata-editor");
  for (const field of drawer.querySelectorAll("input[id], select[id], textarea[id]")) {
    if (editor?.inert && editor.contains(field)) continue;
    const initial = field.tagName === "SELECT"
      ? (field.querySelector("option[selected]") ?? field.options[0]).value
      : field.defaultValue;
    const focused = document.activeElement === field;
    if (field.value === initial && !focused) continue;
    inputs.push({
      id: field.id,
      value: field.value,
      initial,
      focused,
      selectionStart: field.selectionStart,
      selectionEnd: field.selectionEnd,
    });
  }
  return inputs;
}

function restoreDrawerInputs(inputs) {
  for (const input of inputs) {
    const field = document.getElementById(input.id);
    if (!field) continue;
    // Keep the draft if the redraw did not supply a new saved value.
    if (field.value === input.initial) field.value = input.value;
    if (input.focused) {
      field.focus({ preventScroll: true });
      if (Number.isInteger(input.selectionStart)) {
        field.setSelectionRange(input.selectionStart, input.selectionEnd);
      }
    }
  }
}

function applyTheme() {
  const isDark = state.theme === "system" ? !systemLight.matches : state.theme === "dark";
  document.documentElement.dataset.theme = isDark ? "dark" : "light";
  const preference = document.getElementById("personal-theme");
  if (preference && preference.value !== state.theme) {
    preference.value = state.theme;
    preference.dispatchEvent(new Event("change"));
  }
  const toggle = document.querySelector(".theme-toggle");
  if (!toggle) return;
  const label = isDark ? "切换到浅色主题" : "切换到深色主题";
  toggle.setAttribute("aria-label", label);
  toggle.title = label;
  toggle.querySelector("use").setAttribute("href", isDark ? "#icon-sun" : "#icon-moon");
}

function syncTaskIndicator() {
  const status = document.querySelector('[data-action="show-task-status"]');
  if (status) status.hidden = !state.task.running && state.task.phase !== "error";

  const summary = document.getElementById("source-sync-summary");
  if (!summary) return;
  const results = state.task.source_sync;
  summary.hidden = !results?.last_attempt_at;
  if (summary.hidden) return;

  const outcomes = { done: "成功", error: "失败", cancelled: "已取消" };
  const sources = [
    ["ASMR.one", results.asmrone],
    ["ASMR18", results.asmr18],
  ];
  const message = sources.map(([name, result]) => {
    if (!result?.outcome) return `${name} 等待首次同步结果`;
    const lastSuccess = result.last_success_at
      ? `上次成功 ${fmtTimeAgo(result.last_success_at)}`
      : "尚未成功";
    return `${name} ${outcomes[result.outcome]} · 新增 ${result.works} 部 / ${result.tracks} 条音轨 · ${lastSuccess}`;
  }).join("。");
  if (summary.textContent !== message) summary.textContent = message;
}

function syncPage() {
  const page = document.querySelector("[data-page-tab]");
  if (page) syncNavigation(page);
  const searchForm = document.getElementById("search-form");
  if (searchForm !== searchSuggestions?.form) {
    searchSuggestions?.close();
    searchSuggestions = searchForm ? bindSearchSuggestions(searchForm) : null;
  }
  for (const time of document.querySelectorAll("[data-history-time]")) {
    time.textContent = fmtTimeAgo(Number(time.dataset.historyTime));
  }
  render();
  enhanceDropdowns(document.getElementById("app"), icon("chevron-down"));
}

function syncNavigation(page) {
  const oldAge = playbackAge();
  state.tab = page.dataset.pageTab;
  if (state.tab !== "favorites") state.favoriteFilter = "";
  state.browseQuery = page.dataset.browseQuery;
  const age = playbackAge();
  if (age !== oldAge) {
    syncPlaybackAge(age);
    if (state.detail && !visibleLibraryWork(state.detail, age)) closeWorkDrawer();
  }
  document.querySelector(".main-pane").dataset.page = state.tab;
  if (state.tab === "works" && new URLSearchParams(location.search).has("view")) {
    const view = page.dataset.view;
    savePreference("view", view);
    document.cookie = `otoha_view=${view}; Path=/; Max-Age=31536000; SameSite=Lax`;
  }
  for (const link of document.querySelectorAll("[data-nav-path]")) {
    link.href = link.dataset.navPath === "/"
      ? page.dataset.homeUrl
      : link.dataset.navPath + page.dataset.browseQuery;
    if (link.dataset.navTab === state.tab) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }

}

let libraryHTML;
let libraryRegion;
let libraryExit;

function renderBrowserLibrary() {
  const region = document.getElementById("browser-library");
  if (!region) {
    libraryRegion = null;
    libraryHTML = null;
    libraryExit = null;
    return;
  }
  const warning = isLibraryPersistent() ? "" : '<p class="banner-warn" role="status">浏览器存储不可用。收藏和播放列表仅保留在本次会话中。</p>';
  const html = warning + (state.tab === "favorites"
    ? renderFavoritesTab()
    : renderPageHeading("播放列表") + renderPlaylists(esc, icon, playbackAge()));
  if (region === libraryRegion) {
    syncPlaylistForms(region);
    if (html === libraryHTML) return;
    // A save can change the list as it closes its form. Keep the exit in place.
    const exit = Array.from(region.querySelectorAll('.playlist-form-disclosure[aria-hidden="true"]'))
      .flatMap((panel) => panel.getAnimations())
      .find((motion) => motion.transitionProperty === "grid-template-rows" && motion.playState !== "finished");
    if (exit) {
      if (exit !== libraryExit) {
        libraryExit = exit;
        exit.finished.then(renderBrowserLibrary, renderBrowserLibrary);
      }
      return;
    }
  }
  const focus = region.contains(document.activeElement) ? document.activeElement.id : "";
  region.innerHTML = html;
  window.htmx.process(region);
  libraryRegion = region;
  libraryHTML = html;
  libraryExit = null;
  syncPlaylistForms(region);
  if (focus) document.getElementById(focus)?.focus({ preventScroll: true });
}

function syncFavorites() {
  for (const button of document.querySelectorAll('[data-action="toggle-favorite"]')) {
    const saved = isFavorite(button.dataset.workno);
    const label = saved ? "取消收藏" : "收藏作品";
    button.classList.toggle("active", saved);
    button.setAttribute("aria-pressed", String(saved));
    button.setAttribute("aria-label", label);
    button.title = label;
  }
}

function syncWorkSelection() {
  for (const card of document.querySelectorAll(".work-card, .works-table tbody tr")) {
    const workno = card.dataset.workCard ?? card.querySelector('[data-action="open-work"]')?.dataset.workno;
    card.classList.toggle("selected", Boolean(workno && workno === state.selectedWorkno));
  }
  for (const track of document.querySelectorAll(".drawer button[data-action='play-track']")) {
    const playing = Number(track.dataset.trackId) === state.player.track?.id;
    track.closest(".tree-track").classList.toggle("playing", playing);
    const marker = track.querySelector("[data-playing-marker]");
    if (marker) marker.hidden = !playing;
  }
}

function syncFolders() {
  for (const label of document.querySelectorAll(".drawer [data-folder-key]")) {
    const collapsed = Boolean(state.collapsedFolders[label.dataset.folderKey]);
    label.setAttribute("aria-expanded", String(!collapsed));
    const content = label.nextElementSibling;
    content.inert = collapsed;
    content.setAttribute("aria-hidden", String(collapsed));
  }
}

function isDrawerEditorOpen() {
  return document.getElementById("drawer-metadata-editor")?.inert === false;
}

function render() {
  const player = document.getElementById("player-region");
  if (!player) return;
  if (player.firstElementChild) renderPlayerOnly();
  else {
    player.closest(".layout").classList.toggle("player-collapsed", state.playerCollapsed);
    player.innerHTML = renderPlayerHTML();
    bindPlayerInputs();
    enhanceDropdowns(player, icon("chevron-down"));
  }
  syncPlayerPage();
  discovery?.sync();
  applyTheme();
  syncSidebarPresentation();
  syncTaskIndicator();
  renderBrowserLibrary();
  syncPlaylistPicker(document.getElementById("playlist-picker-region"), esc, icon, render);
  syncFavorites();
  syncWorkSelection();
  syncFolders();
}

let drawerTransition;
let pageTransition;
let asmr18Draft;

function rememberASMR18Draft() {
  const urls = document.getElementById("asmr18-urls");
  if (!urls) return;
  const category = document.getElementById("asmr18-category");
  const workers = document.getElementById("asmr18-workers");
  const interval = document.getElementById("asmr18-interval");
  const probe = document.getElementById("asmr18-probe");
  const refresh = document.getElementById("asmr18-refresh");
  asmr18Draft = {
    urls: urls.value,
    category: category.value,
    workers: workers.value,
    interval: interval.value,
    probe: probe.checked,
    refresh: refresh.checked,
  };
}

function restoreASMR18Draft() {
  const urls = document.getElementById("asmr18-urls");
  if (!urls || !asmr18Draft) return;
  urls.value = asmr18Draft.urls;
  document.getElementById("asmr18-category").value = asmr18Draft.category;
  document.getElementById("asmr18-workers").value = asmr18Draft.workers;
  document.getElementById("asmr18-interval").value = asmr18Draft.interval;
  document.getElementById("asmr18-probe").checked = asmr18Draft.probe;
  document.getElementById("asmr18-refresh").checked = asmr18Draft.refresh;
}

function asmr18Options() {
  const workers = document.getElementById("asmr18-workers");
  const interval = document.getElementById("asmr18-interval");
  for (const field of [workers, interval]) {
    if (!field.checkValidity()) {
      field.reportValidity();
      throw new Error("请检查 ASMR18 采集参数");
    }
  }
  return {
    workers: workers.valueAsNumber || Number(workers.defaultValue),
    interval_sec: Number.isNaN(interval.valueAsNumber) ? Number(interval.defaultValue) : interval.valueAsNumber,
    probe_duration: document.getElementById("asmr18-probe").checked,
  };
}

function refreshSettings() {
  if (state.tab === "settings") return refreshPage();
}

function beforeDrawerSwap(detail) {
  const requestId = Number(detail.requestConfig.headers["X-Otoha-Drawer"]);
  if (requestId !== drawerRequestId) {
    detail.shouldSwap = false;
    return;
  }
  drawerResponseStatus = detail.xhr.status;
  if (!detail.shouldSwap) return;
  const drawer = detail.target.querySelector(".drawer");
  document.querySelector('.drawer [data-attachment-preview][open] video')?.pause();
  drawerClosing = false;
  drawerTransition = {
    requestId,
    pose: captureDrawerState(drawer),
    inputs: detail.requestConfig.headers["X-Otoha-Preserve-Input"] === "1" ? captureDrawerInputs(drawer) : [],
    focusedButton: drawer ? captureButtonFocus(drawer) : null,
  };
  cancelDrawerMotion();
  closeDropdown(true, { immediate: true });
}

function afterDrawerSwap(target) {
  const drawer = target.querySelector(".drawer");
  if (!drawer || !drawerTransition) return;
  const { requestId, pose, inputs, focusedButton } = drawerTransition;
  drawerTransition = null;
  swappedDrawerRequest = requestId;
  state.detail = JSON.parse(drawer.dataset.detail);
  state.selectedWorkno = state.detail.workno;
  syncWorkResume();
  syncDrawerMotion(pose);
  const editor = document.getElementById("drawer-metadata-editor");
  const hadOpenEditor = pose?.workno === drawer.dataset.workno && pose.editorOpen;
  if (editor && !editor.inert && !hadOpenEditor && !reducedMotion.matches) {
    editor.setAttribute("aria-hidden", "true");
    editor.getBoundingClientRect();
    editor.setAttribute("aria-hidden", "false");
  }
  if (pose?.workno === drawer.dataset.workno) {
    restoreDrawerInputs(inputs);
    restoreButtonFocus(drawer, focusedButton);
  }
  syncFavorites();
  syncWorkSelection();
  syncFolders();
  enhanceDropdowns(drawer, icon("chevron-down"));
}

document.addEventListener("htmx:configRequest", ({ detail }) => {
  // HTMX captures boosted links at startup. The persistent sidebar's
  // href changes with the catalog, including the active playback rating.
  if (detail.elt.dataset.navPath) {
    detail.path = detail.elt.getAttribute("href");
    return;
  }
  if (detail.elt.id !== "catalog-filters") return;
  const control = detail.triggeringEvent?.target?.name;
  const { parameters } = detail;
  if (control === "source") {
    for (const name of [...catalogFacetNames, "extra_tag", "series", "series_name", "series_section", "category", "facet_label", "storage_id", "subtitle_only"]) {
      delete parameters[name];
    }
  } else if (catalogFacetNames.includes(control)) {
    if (control === "tag") delete parameters.extra_tag;
    delete parameters.facet_label;
  }
});

document.addEventListener("htmx:beforeSwap", ({ detail }) => {
  if (detail.target.classList.contains("login-wrap") && detail.xhr.status === 422) {
    detail.shouldSwap = true;
    detail.isError = false;
    return;
  }
  if (detail.target.id === "drawer-region") {
    beforeDrawerSwap(detail);
    return;
  }
  if (detail.target.id !== "page-content" || !detail.shouldSwap) return;
  searchSuggestions?.close();
  const { elt, headers, verb } = detail.requestConfig;
  if (verb === "delete" && /^\/ui\/history(?:\?|$)/.test(elt?.getAttribute("hx-delete"))) {
    revokePlayerRecording();
    if (elt.hasAttribute("data-clear-history")) discovery?.clearHistory();
  }
  const navigate = headers["X-Otoha-Navigate"] === "1" ||
    (elt !== detail.target && verb === "get");
  const search = document.getElementById("search-input");
  const resetsSearch = elt?.closest("[data-nav-path], #search-form, [data-clear-work-filters]");
  const preserveSearch = !navigate || (!resetsSearch && search?.value !== search?.defaultValue);
  pageTransition = {
    navigate,
    keepDrawer: headers["X-Otoha-Keep-Drawer"] === "1",
    home: elt?.closest('[data-nav-path="/"]'),
    searchDraft: preserveSearch ? search?.value : undefined,
    openSections: [...detail.target.querySelectorAll(".settings-page details[id][open]:not([data-closing])")]
      .map(({ id }) => id),
    previousTab: state.tab,
  };
  rememberASMR18Draft();
  closeDropdown(true, { immediate: true });
});

document.addEventListener("htmx:afterSwap", ({ detail }) => {
  const { target } = detail;
  if (target.id === "drawer-region") {
    afterDrawerSwap(target);
    return;
  }
  if (target.id !== "page-content") return;

  const transition = pageTransition;
  pageTransition = null;
  const newTab = target.querySelector("[data-page-tab]")?.dataset.pageTab ?? state.tab;
  if (transition?.navigate) {
    document.querySelector(".main-pane").scrollTop = 0;
    if (!transition.keepDrawer && (transition.home || transition.previousTab !== newTab)) closeWorkDrawer();
    if (transition.previousTab !== newTab) closePlaylistPicker();
  }
  restoreASMR18Draft();
  for (const id of transition?.openSections ?? []) {
    const section = document.getElementById(id);
    if (section) section.open = true;
  }
  const search = document.getElementById("search-input");
  if (search && transition?.searchDraft !== undefined && search.defaultValue !== transition.searchDraft) {
    search.value = transition.searchDraft;
  }
  syncPage();
});

document.addEventListener("htmx:historyRestore", () => {
  closeWorkDrawer();
  closePlaylistPicker();
  restoreASMR18Draft();
  syncPage();
});

document.addEventListener("htmx:responseError", ({ detail }) => {
  if (detail.target.id === "drawer-region") return;
  reportRequestError(new Error(`请求失败（HTTP ${detail.xhr.status}）`));
});

function bindPlayerInputs() {
  browserPlayer?.bindSubtitle(document.getElementById("player-sub"));
  document.getElementById("player-repeat")?.addEventListener("change", (e) => {
    state.player.repeat = e.target.value;
    browserPlayer?.save();
  });
  document.getElementById("player-seek")?.addEventListener("input", (e) => {
    const seek = e.target;
    seek.style.setProperty("--played", `${100 * Number(seek.value) / Number(seek.max)}%`);
    document.getElementById("player-elapsed").textContent = Number(seek.value) ? fmtSec(Number(seek.value)) : "00:00";
  });
  document.getElementById("player-seek")?.addEventListener("change", (e) => {
    seekTrack(Number(e.target.value));
  });
  document.getElementById("player-rate")?.addEventListener("change", (e) => {
    accumulateListened();
    state.player.playbackRate = Number(e.target.value);
    audio.playbackRate = state.player.playbackRate;
    updateActiveSubtitle();
    syncPlayerDOMFast();
    void sendHeartbeat();
  });
  document.getElementById("player-volume")?.addEventListener("input", (e) => {
    audio.volume = Number(e.target.value) / 100;
    audio.muted = false;
    if (audio.volume > 0) lastAudibleVolume = audio.volume;
    syncVolumeControl();
  });
}

function syncVolumeControl() {
  const volumeButton = document.querySelector('[data-action="toggle-mute"]');
  const volumeSlider = document.getElementById("player-volume");
  const muted = audio.muted || audio.volume === 0;
  const label = muted ? "取消静音" : "静音";
  if (volumeButton.getAttribute("aria-label") !== label) {
    volumeButton.setAttribute("aria-label", label);
    volumeButton.setAttribute("aria-pressed", String(muted));
    volumeButton.title = label;
    volumeButton.innerHTML = icon(muted ? "volume-off" : "volume");
  }
  volumeSlider.value = String(Math.round(audio.volume * 100));
  volumeSlider.style.setProperty("--played", `${muted ? 0 : audio.volume * 100}%`);
}

document.addEventListener("change", async (event) => {
  if (event.target.id.startsWith("asmr18-")) rememberASMR18Draft();
  if (event.target.id !== "import-meta-file") return;
  const file = event.target.files?.[0];
  if (!file) return;
  try {
    const result = await api("/api/import/metadata", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: await file.text(),
    });
    notify(`已导入 ${result.imported} 部作品元数据`, { tone: "success" });
    await refreshPage();
  } catch (error) {
    reportRequestError(error);
  } finally {
    event.target.value = "";
  }
});

function focusLibraryForm() {
  document.querySelector("[data-library-autofocus]")?.focus({ preventScroll: true });
}

document.addEventListener("submit", (event) => {
  const form = event.target;
  if (!form.matches("[data-library-form]")) return;
  event.preventDefault();
  if (handleLibraryForm(form)) {
    render();
    focusLibraryForm();
  }
});

window.addEventListener("storage", (event) => {
  if (refreshLibrary(event.key)) render();
});

function isWorkDrawerBackground(target) {
  return Boolean(target.closest(".workspace, .sidebar")) &&
    !target.closest(".drawer, .dropdown, .search-box, button, a, input, select, textarea, label, summary, [contenteditable]");
}

const pendingFavoriteDetails = new Set();

document.addEventListener("click", async (e) => {
  const tools = document.querySelector(".drawer-tools[open]");
  if (tools && !e.target.closest(".drawer-tools summary")) tools.open = false;
  if (!e.target.closest("#search-form")) searchSuggestions?.close();
  if (e.target.closest("a.dlsite-link")) return;
  const summary = e.target.closest(".settings-page details > summary");
  if (summary) {
    e.preventDefault();
    toggleSettingsDisclosure(summary);
    return;
  }
  const target = e.target.closest("[data-action]");
  if (!target) {
    if (state.detail && isWorkDrawerBackground(e.target)) closeWorkDrawer();
    return;
  }
  const act = target.dataset.action;

  try {
    if (handleLibraryAction(target, playbackAge())) {
      render();
      focusLibraryForm();
      return;
    }
    switch (act) {
      case "copy-text":
        await copyDisplayedText(target.dataset.copyText);
        break;
      case "toggle-sidebar":
        state.sidebarCollapsed = !state.sidebarCollapsed;
        savePreference("sidebar", state.sidebarCollapsed ? "collapsed" : "expanded");
        syncSidebarPresentation();
        break;
      case "toggle-sidebar-visibility":
        state.sidebarHidden = !state.sidebarHidden;
        savePreference("sidebar-hidden", String(state.sidebarHidden));
        syncSidebarPresentation();
        break;
      case "toggle-theme":
        state.theme = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
        savePreference("theme", state.theme);
        render();
        break;
      case "open-work":
        await openWorkDrawer(target.dataset.workno, {
          liveSource: target.dataset.liveSource,
          liveCategory: target.dataset.liveCategory,
          cached: target.dataset.liveCached === "1",
          trackID: Number(target.dataset.trackId),
        });
        break;
      case "close-drawer":
        closeWorkDrawer();
        break;
      case "filter-circle":
      case "filter-va":
      case "filter-tag": {
        e.preventDefault();
        if (target.closest("#player-queue")) setQueueOpen(false);
        const facet = act.slice("filter-".length);
        const keepDrawer = Boolean(target.closest(".drawer"));
        const query = state.tab === "works"
          ? new URLSearchParams(location.search)
          : new URLSearchParams(state.browseQuery);
        const detailSource = keepDrawer ? state.detail?.live_source : undefined;
        const activeSource = query.get("source") ?? new URLSearchParams(state.browseQuery).get("source");
        const source = detailSource ?? activeSource;
        const changingSource = detailSource && detailSource !== activeSource;
        if (facet === "tag") query.delete("extra_tag");
        const currentValue = query.get(facet);
        const option = document.getElementById(act)?.selectedOptions?.[0];
        const toggled = !changingSource && (currentValue === target.dataset.val ||
          (option?.value === currentValue && option.textContent === target.dataset.val));
        if (source) query.set("source", source);
        if (changingSource) {
          for (const name of [...catalogFacetNames, "extra_tag", "series", "series_name", "series_section", "q", "category", "facet_label", "storage_id", "subtitle_only"]) {
            query.delete(name);
          }
        }
        if (detailSource === "asmr18" && state.detail.live_category) {
          query.set("category", state.detail.live_category);
        }
        if (toggled) query.delete(facet);
        else {
          query.set(facet, target.dataset.val);
          if (source === "asmr18" || detailSource === "asmrone") query.set("facet_label", "1");
        }
        query.delete("page");
        await requestPage(`/?${query}`, { navigate: true, keepDrawer });
        break;
      }
      case "toggle-favorite": {
        const workno = target.dataset.workno;
        if (!workno || pendingFavoriteDetails.has(workno)) break;
        let work = target.dataset.work
          ? JSON.parse(target.dataset.work)
          : getFavorites().find((favorite) => favorite.workno === workno);
        if (!work && state.detail?.workno === workno) work = state.detail;
        if (!work) {
          pendingFavoriteDetails.add(workno);
          work = await api(`/api/works/${encodeURIComponent(workno)}?skip_remote_tracks=1`)
            .finally(() => pendingFavoriteDetails.delete(workno));
          if (work?.workno !== workno) throw new Error("无法读取要收藏的作品");
          if (isFavorite(workno)) break;
        }
        toggleFavorite(work);
        render();
        break;
      }
      case "playlist-add-work":
        if (state.detail) {
          showWorkPicker(state.detail);
          render();
        }
        break;
      case "playlist-add-track": {
        const work = state.detail;
        const track = work?.tracks?.find(({ id }) => id === Number(target.dataset.trackId));
        if (track) {
          const [entry] = withWorkContext([track], work);
          showPlaylistPicker(entry);
          render();
        }
        break;
      }
      case "playlist-play": {
        const playlist = getPlaylist(target.dataset.playlistId, playbackAge());
        if (playlist?.tracks.length) {
          const index = target.dataset.trackId
            ? playlist.tracks.findIndex(({ id }) => id === Number(target.dataset.trackId))
            : Number(target.dataset.index);
          if (index >= 0) await playSavedQueue(playlist.tracks, index, { playlist: true });
        }
        break;
      }
      case "toggle-folder": {
        const k = target.dataset.folderKey;
        state.collapsedFolders[k] = !state.collapsedFolders[k];
        render();
        break;
      }
      case "play-track":
        await startPlayFromTree(Number(target.dataset.trackId), target.dataset.folderRel || "");
        break;
      case "player-toggle":
        if (!state.player.track) return;
        if (recovery.wantsPlayback && state.player.status) pausePlayback();
        else if (state.player.error) await playQueueIndex(state.player.queueIndex, state.player.currentTime, null, { forceReload: true });
        else if (audio.paused) await resumeTrack();
        else pausePlayback();
        break;
      case "toggle-player-collapse":
        togglePlayerCollapse();
        break;
      case "player-prev":
        await playQueueIndex(state.player.queueIndex - 1, 0);
        break;
      case "player-next":
        await playQueueIndex(state.player.queueIndex + 1, 0);
        break;
      case "player-seek-back":
      case "player-seek-forward": {
        const offset = act === "player-seek-back" ? -SEEK_STEP_SECONDS : SEEK_STEP_SECONDS;
        const position = getTrackPosition() + offset;
        const { duration } = state.player;
        seekTrack(duration > 0 ? Math.min(position, duration) : position);
        break;
      }
      case "player-queue-track": {
        const index = Number(target.dataset.index);
        if (index !== state.player.queueIndex) await playQueueIndex(index, 0);
        else if (audio.paused) {
          if (state.player.error) await playQueueIndex(index, state.player.currentTime, null, { forceReload: true });
          else await resumeTrack();
        }
        break;
      }
      case "toggle-queue":
        if (state.player.sleepMenuOpen) closePlayerOverlay(false);
        setQueueOpen(!state.player.queueOpen);
        break;
      case "player-panel":
        selectPlayerPanel(target.dataset.panel);
        break;
      case "player-caption":
        selectPlayerPanel(state.player.error ? "info" : "subtitles");
        break;
      case "player-pip":
        await browserPlayer.toggleOverlay();
        break;
      case "reset-subtitle":
        delete state.player.position;
        browserPlayer.save();
        renderPlayerOnly();
        break;
      case "player-art":
        previewPlayerCover(state.player.workno);
        break;
      case "player-library-add":
        showPlaylistPicker(state.player.track);
        render();
        break;
      case "player-work-add": {
        const track = state.player.track;
        const work = await api(`/api/works/${encodeURIComponent(track.workno)}?skip_remote_tracks=1`, {
          signal: AbortSignal.timeout(PLAYER_REQUEST_TIMEOUT),
        });
        if (track !== state.player.track || !visibleLibraryWork(work, playbackAge())) return;
        showWorkPicker({ ...work, live_source: track.live_source, live_category: track.live_category });
        render();
        break;
      }
      case "player-refresh":
        cancelRecovery();
        recovery.wantsPlayback = true;
        await executePlaybackRecovery();
        break;
      case "reload-resume":
        await loadResumePlayer(document.getElementById("resume-player"), playbackAge());
        break;
      case "resume-work": {
        const track = workResumeTrack();
        if (!track) break;
        const entry = state.detail.resume;
        const directory = normalizeRelPath(track.rel_path).split("/").slice(0, -1).join("/");
        await startPlayFromTree(track.id, directory, entry.position, historyRate(historyQueue(entry)));
        break;
      }
      case "toggle-player-subtitles":
        browserPlayer.toggleInlineCaptions();
        renderPlayerOnly();
        break;
      case "player-cue": {
        const cue = state.player.cues[Number(target.dataset.index)];
        if (!cue) break;
        seekTrack(cue.start);
        if (audio.paused) await resumeTrack();
        break;
      }
      case "player-chapter":
        seekTrack(Number(target.dataset.start));
        break;
      case "retry-subtitles":
        void loadSubtitles(state.player.track.id, playerRequestId);
        renderPlayerOnly();
        break;
      case "toggle-sleep-menu":
        setQueueOpen(false, false);
        setSleepMenuOpen(!state.player.sleepMenuOpen);
        break;
      case "set-sleep-timer":
        setSleepMenuOpen(false);
        setSleepTimer(Number(target.dataset.minutes ?? 0), target.dataset.boundary);
        renderPlayerOnly();
        break;
      case "toggle-mute": {
        const muted = audio.muted || audio.volume === 0;
        if (muted && audio.volume === 0) audio.volume = lastAudibleVolume;
        audio.muted = !muted;
        syncVolumeControl();
        break;
      }
      case "toggle-incognito": {
        const heartbeat = sendHeartbeat(false);
        state.player.incognito = !state.player.incognito;
        revokePlayerRecording();
        browserPlayer?.save();
        render();
        await heartbeat;
        break;
      }
      case "save-state": {
        if (!state.detail) return;
        const { workno } = state.detail;
        const requestId = drawerRequestId;
        const progress = document.getElementById("state-progress").value;
        const rating = Number(document.getElementById("state-rating").value) || 0;
        const review = document.getElementById("state-review").value;
        await api(`/api/works/${encodeURIComponent(workno)}/state`, {
          method: "POST",
          body: { progress, rating, review },
        });
        if (isCurrentWorkDrawer(workno, requestId)) {
          await reopenWorkDrawer({ edit: isDrawerEditorOpen(), preserveInput: true });
        }
        await refreshWorks();
        break;
      }
      case "save-user-tags": {
        if (!state.detail) return;
        const { workno } = state.detail;
        const requestId = drawerRequestId;
        const raw = document.getElementById("user-tags-input").value;
        const tags = raw
          .split(/[,，]/)
          .map((s) => s.trim())
          .filter(Boolean);
        await api(`/api/works/${encodeURIComponent(workno)}/tags`, {
          method: "POST",
          body: { tags },
        });
        if (isCurrentWorkDrawer(workno, requestId)) {
          await reopenWorkDrawer({ edit: isDrawerEditorOpen(), preserveInput: true });
        }
        await refreshWorks();
        break;
      }
      case "toggle-edit-meta":
        if (state.detail) {
          const editor = document.getElementById("drawer-metadata-editor");
          if (editor.inert) {
            await reopenWorkDrawer({ edit: true, preserveInput: true });
          } else {
            editor.inert = true;
            editor.setAttribute("aria-hidden", "true");
            target.setAttribute("aria-expanded", "false");
            target.textContent = "编辑资料";
          }
        }
        break;
      case "save-meta": {
        if (!state.detail) return;
        const { workno } = state.detail;
        const requestId = drawerRequestId;
        const splitCSV = (id) =>
          document
            .getElementById(id)
            .value.split(/[,，]/)
            .map((s) => s.trim())
            .filter(Boolean);
        await api(`/api/works/${encodeURIComponent(workno)}/metadata`, {
          method: "PUT",
          body: {
            title: document.getElementById("meta-title").value,
            circle_name: document.getElementById("meta-circle").value,
            release_date: document.getElementById("meta-date").value,
            age_category: Number(document.getElementById("meta-age").value),
            vas: splitCSV("meta-vas"),
            tags: splitCSV("meta-tags"),
          },
        });
        if (isCurrentWorkDrawer(workno, requestId)) await reopenWorkDrawer();
        await refreshWorks();
        break;
      }
      case "scrape-work":
      case "sync-work-tracks": {
        if (!state.detail) return;
        const { workno } = state.detail;
        const requestId = drawerRequestId;
        const syncingTracks = act === "sync-work-tracks";
        const source = state.detail.live_source ||
          (syncingTracks && state.tab === "works" ? new URLSearchParams(state.browseQuery).get("source") : null);
        const sourceQuery = source === "asmr18" || source === "asmrone" ? `?source=${source}` : "";
        const operation = syncingTracks ? `sync-tracks${sourceQuery}` : "scrape";
        const result = await api(`/api/works/${encodeURIComponent(workno)}/${operation}`, { method: "POST" });
        if (syncingTracks && result?.sync_message) notify(result.sync_message);
        if (isCurrentWorkDrawer(workno, requestId)) await reopenWorkDrawer();
        await refreshWorks();
        break;
      }
      case "jump-edition": {
        const workno = target.dataset.workno;
        if (state.detail?.live_source) {
          await openWorkDrawer(workno, {
            liveSource: state.detail.live_source,
            liveCategory: state.detail.live_category,
          });
          break;
        }
        const requestId = drawerRequestId + 1;
        try {
          await openWorkDrawer(workno);
        } catch (error) {
          if (error.status !== 404) throw error;
          await api(`/api/works/${encodeURIComponent(workno)}/scrape`, { method: "POST" });
          if (drawerRequestId === requestId) await openWorkDrawer(workno);
          await refreshWorks();
        }
        break;
      }
      case "sync-sources-incremental": {
        const { started } = await api("/api/sources/sync-incremental", { method: "POST" });
        if (!started) notify("已有后台任务正在运行。");
        break;
      }
      case "asmr18-preview":
      case "asmr18-import": {
        const urls = document.getElementById("asmr18-urls").value.split(/\s+/).filter(Boolean);
        if (!urls.length) throw new Error("请先填写 ASMR18 作品页面地址");
        await api("/api/asmr18/sync", {
          method: "POST",
          body: { ...asmr18Options(), urls, max_works: 0, dry_run: act === "asmr18-preview", refresh: true },
        });
        break;
      }
      case "asmr18-latest":
        await api("/api/asmr18/sync", {
          method: "POST",
          body: {
            ...asmr18Options(),
            category: document.getElementById("asmr18-category").value,
            max_pages: 1,
            max_works: 24,
            refresh: document.getElementById("asmr18-refresh").checked,
          },
        });
        break;
      case "sync-asmrone-full":
        await api("/api/asmrone/sync", {
          method: "POST",
          body: { page_size: 100, order: "id", sort: "asc", max_pages: 0 },
        });
        break;
      case "sync-asmrone-latest":
        await api("/api/asmrone/sync", {
          method: "POST",
          body: { page_size: 100, order: "create_date", sort: "desc", max_pages: 2, reset_checkpoint: true },
        });
        break;
      case "resume-recent":
      case "resume-history": {
        const entry = JSON.parse(target.dataset.entry);
        if (act === "resume-history") {
          await requestPage("/" + state.browseQuery, { navigate: true, keepDrawer: true });
        }
        await resumeFromHistory(entry);
        break;
      }
      case "add-storage": {
        const name = document.getElementById("new-st-name").value.trim();
        const root = document.getElementById("new-st-root").value.trim();
        await api("/api/storages", { method: "POST", body: { kind: "local", name, root } });
        await refreshSettings();
        break;
      }
      case "delete-storage":
        await api(`/api/storages/${target.dataset.id}`, { method: "DELETE" });
        await refreshSettings();
        break;
      case "scan-storage":
        await api("/api/scan", { method: "POST", body: { storage_id: Number(target.dataset.id), scrape_metadata: false } });
        break;
      case "scan-all":
        await api("/api/scan", { method: "POST", body: { storage_id: 0, scrape_metadata: target.dataset.scrape === "1" } });
        break;
      case "show-task-status":
        showTaskNotification(state.task);
        if (target.matches(":focus-visible")) taskNotification.focus();
        break;
      case "cancel-task":
        await api("/api/tasks/cancel", { method: "POST" });
        break;
      case "reindex-bleve": {
        const res = await api("/api/search/reindex", { method: "POST" });
        notify(`索引重建完成，共索引 ${res.indexed} 部作品`, { tone: "success" });
        await refreshWorks();
        break;
      }
      case "save-settings": {
        const body = {
          default_hide_nsfw: document.getElementById("cfg-hide-nsfw").checked,
          history_enabled: document.getElementById("cfg-history-enabled").checked,
          history_max_days: Number(document.getElementById("cfg-hist-days").value),
          history_max_entries: Number(document.getElementById("cfg-hist-entries").value),
          heartbeat_interval_sec: Number(document.getElementById("cfg-hb-sec").value),
          scraper_locale: document.getElementById("cfg-locale").value,
          scraper_proxy: document.getElementById("cfg-proxy").value.trim(),
          scraper_interval_sec: Number(document.getElementById("cfg-interval").value),
          asmrone_enabled: document.getElementById("cfg-asmrone").checked,
          scan_max_depth: Number(document.getElementById("cfg-depth").value),
          webdav_enabled: document.getElementById("cfg-webdav").checked,
          auth_enabled: document.getElementById("cfg-auth").checked,
        };
        const saved = await api("/api/settings", { method: "PUT", body });
        if (saved.auth_enabled !== Boolean(document.querySelector('[data-action="logout"]'))) {
          location.reload();
          break;
        }
        state.heartbeatIntervalSec = saved.heartbeat_interval_sec;
        resetHeartbeatTimer();
        notify("设置已保存", { tone: "success" });
        await refreshSettings();
        break;
      }
      case "create-user": {
        const username = document.getElementById("new-user-name").value.trim();
        const password = document.getElementById("new-user-pwd").value;
        const is_admin = document.getElementById("new-user-admin").checked;
        await api("/api/users", { method: "POST", body: { username, password, is_admin } });
        await refreshSettings();
        break;
      }
      case "logout":
        await resetPlayer();
        await api("/api/auth/logout", { method: "POST" });
        sseSource?.close();
        location.assign("/");
        break;
    }
  } catch (err) {
    notify(err.message, { tone: "error" });
  }
});

startApp();
