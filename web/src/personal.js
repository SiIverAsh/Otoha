import { validateCalendarData } from "./calendar-model.js";
import { isTranslationLanguage } from "./detail.js";
import { checkActivity } from "./discovery.js";
import { checkLibrary, isLibraryPersistent } from "./library.js";
import { parsePlayerSettings } from "./player.js";

const BACKUP_FORMAT = "otoha-web-backup";
const REPORT_FORMAT = "otoha-personal-data";
const MAX_BYTES = 32 * 1024 * 1024;
const RELEASE = "https://api.github.com/repos/SiIverAsh/Otoha/releases/latest";

function keys(id) {
  return {
    library: `otoha.library.v1.${id}`,
    calendar: `otoha.calendar.v1.${id}`,
    activity: `otoha.activity.${id}`,
    player: `otoha.player.${id}`,
    translation: `otoha.translation.${id}`,
    theme: "otoha.theme",
    view: "otoha.view",
  };
}

function agePreference(id) {
  const key = "otoha_age_" + id + "=";
  const cookie = document.cookie
    .split("; ")
    .find((part) => part.startsWith(key));
  const age = cookie?.slice(key.length);
  return age === "all" || age === "general" ? age : null;
}

function setAge(id, age) {
  const maxAge = age === null ? 0 : 31536000;
  document.cookie = `otoha_age_${id}=${age ?? ""}; Path=/; Max-Age=${maxAge}; SameSite=Lax`;
}

function readLocal(id) {
  if (!isLibraryPersistent())
    throw new Error("浏览器存储不可用，请先允许本地存储");
  const names = keys(id);
  function read(key, initial) {
    const serialized = localStorage.getItem(key);
    return serialized === null ? initial : JSON.parse(serialized);
  }
  return {
    age: agePreference(id),
    library: checkLibrary(
      read(names.library, { favorites: [], playlists: [] }),
    ),
    calendar: validateCalendarData(
      read(names.calendar, { follows: [], bookmarks: [], updates: [] }),
    ),
    activity: checkActivity(read(names.activity, { clicks: [], searches: [] })),
    player: parsePlayerSettings(
      read(names.player, {
        repeat: "off",
        showSubtitles: true,
        incognito: false,
      }),
    ),
    translation: localStorage.getItem(names.translation) ?? "zh-CN",
    theme: localStorage.getItem(names.theme) ?? "system",
    view: localStorage.getItem(names.view) ?? "grid",
  };
}

/** Check backup schema and allow only the active account's storage fields. */
export function validateBackup(value) {
  if (
    value?.format !== BACKUP_FORMAT ||
    value.formatVersion !== 1 ||
    !Array.isArray(value.history?.sessions) ||
    !Array.isArray(value.history.positions) ||
    !Array.isArray(value.history.progress)
  ) {
    throw new Error("请选择 Otoha Web 导出的完整备份文件");
  }
  const { library, calendar, activity, player, translation, theme, view, age } =
    value.local ?? {};
  if (
    ![null, "general", "all"].includes(age) ||
    !isTranslationLanguage(translation) ||
    !["dark", "light", "system"].includes(theme) ||
    !["grid", "table"].includes(view)
  )
    throw new Error("备份中的偏好设置无效");
  return {
    library: checkLibrary(library),
    calendar: validateCalendarData(calendar),
    activity: checkActivity(activity),
    player: parsePlayerSettings(player),
    translation,
    theme,
    view,
    age,
  };
}

/** Apply browser changes reversibly until the server commits its transaction. */
export async function restoreBackup(id, value, storage, writeHistory) {
  const local = validateBackup(value);
  const previous = new Map();
  try {
    for (const [key, name] of Object.entries(keys(id))) {
      const item = local[key];
      previous.set(name, storage.getItem(name));
      storage.setItem(
        name,
        typeof item === "string" ? item : JSON.stringify(item),
      );
    }
    await writeHistory(value.history);
  } catch (error) {
    for (const [name, raw] of [...previous].reverse()) {
      if (storage.getItem(name) === raw) continue;
      if (raw === null) storage.removeItem(name);
      else storage.setItem(name, raw);
    }
    throw error;
  }
  return local.view;
}

function workKey(work) {
  const { workno, live_source: source, live_category: category } = work;
  if (source === "asmrone" || (!source && work.asmrone_id)) {
    return "ASMR_ONE:" + (work.asmrone_id || Number(workno.slice(2)));
  }
  if (category) return "ASMR18:" + category + "/" + workno.toLowerCase();
  return "LOCAL:" + workno;
}

function localDate(unixSeconds) {
  const date = new Date(unixSeconds * 1000);
  const pad = (number) => String(number).padStart(2, "0");
  return [
    date.getFullYear(),
    pad(date.getMonth() + 1),
    pad(date.getDate()),
  ].join("-");
}

const milliseconds = (seconds) => Math.round(seconds * 1000);

/** Export by allowlist so signed media URLs and private preferences stay out. */
export function personalReport(local, server, now) {
  const works = {};
  const byNumber = new Map();
  const { library, calendar } = local;
  const include = (work) => {
    const key = workKey(work);
    byNumber.set(work.workno, key);
    const previous = works[key];
    works[key] = {
      title: work.title || previous?.title || work.workno,
      workNumber: work.workno,
      circle: work.circle_name || previous?.circle || "",
      actors: work.vas?.length ? work.vas : (previous?.actors ?? []),
      tags: work.tags?.length
        ? work.tags.map((tag) => tag.name ?? tag)
        : (previous?.tags ?? []),
      releaseDate: work.release_date || previous?.releaseDate || "",
    };
    return key;
  };
  for (const [workno, work] of Object.entries(server.works))
    include({ workno, ...work });
  const recent = new Set();
  const workProgress = {};
  let listeningTimeMs = 0;
  const dailyListeningMs = {};
  const dailyWorkListeningMs = {};
  for (const session of server.history.sessions) {
    const key = byNumber.get(session.workno);
    if (!key) throw new Error("收听记录缺少作品信息");
    if (!recent.has(key)) {
      workProgress[key] = {
        workKey: key,
        trackId: String(session.track_id),
        trackTitle: session.track_title ?? "",
        directory: (session.queue?.folder_scope ?? "")
          .split(/[\\/]/u)
          .filter(Boolean),
        positionMs: milliseconds(session.position),
        updatedAtMs: milliseconds(session.last),
        durationMs: milliseconds(session.duration ?? 0),
        speed: session.queue?.playback_rate || 1,
      };
    }
    recent.add(key);
    const day = localDate(session.last);
    const ms = milliseconds(session.listened);
    if (!ms) continue;
    listeningTimeMs += ms;
    dailyListeningMs[day] = (dailyListeningMs[day] ?? 0) + ms;
    const byWork = (dailyWorkListeningMs[day] ??= {});
    byWork[key] = (byWork[key] ?? 0) + ms;
  }
  const trackPositions = server.history.positions.map((item) => ({
    workKey: byNumber.get(item.workno),
    trackId: String(item.track_id),
    positionMs: milliseconds(item.position),
    updatedAtMs: milliseconds(item.updated),
  }));
  const workStatus = Object.fromEntries(
    server.history.progress.map((item) => [
      byNumber.get(item.workno),
      item.value,
    ]),
  );
  const playlists = library.playlists.map((playlist) => {
    const workIds = new Set(playlist.works.map(include));
    const tracks = playlist.tracks.map((track) => {
      const key =
        byNumber.get(track.workno) ??
        include({
          workno: track.workno,
          title: track.workTitle,
          vas: track.workVas,
          circle_name: track.workCircle,
          tags: track.workTags,
          live_source: track.live_source,
          live_category: track.live_category,
        });
      workIds.add(key);
      return { workKey: key, trackId: String(track.id), title: track.title };
    });
    return { name: playlist.name, works: [...workIds], tracks };
  });
  return {
    format: REPORT_FORMAT,
    formatVersion: 1,
    exportedAtMs: now,
    favorites: library.favorites.map(include),
    recent: [...recent],
    listeningTimeMs,
    dailyListeningMs,
    dailyWorkListeningMs,
    workProgress,
    trackPositions,
    workStatus,
    playlists,
    follows: calendar.follows.map(({ name, kind, source }) => ({
      name,
      kind: kind === "va" ? "ACTOR" : "CIRCLE",
      source: source === "asmrone" ? "ASMR_ONE" : "ASMR18",
    })),
    calendarBookmarks: calendar.bookmarks.map(({ work, released }) => ({
      title: work.title,
      workNumber: work.workno,
      releaseDate: work.release_date,
      circle: work.circle,
      actors: work.actors,
      month: work.month,
      season: work.season,
      released,
    })),
    works,
  };
}

function download(payload) {
  const blob = new Blob([JSON.stringify(payload, null, 2)], {
    type: "application/json",
  });
  if (payload.format === BACKUP_FORMAT && blob.size > MAX_BYTES)
    throw new Error("备份已超过 32 MiB");
  const link = document.createElement("a");
  link.download =
    payload.format + "-" + localDate(payload.exportedAtMs / 1000) + ".json";
  link.href = URL.createObjectURL(blob);
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

/** Compare stable release numbers, ignoring the Git tag prefix. */
export function newerRelease(current, candidate) {
  const parse = (value) => {
    if (!/^v?\d+\.\d+\.\d+$/.test(value))
      throw new Error("无法识别版本号，请查看发行页");
    return value.replace(/^v/, "").split(".").map(Number);
  };
  const installed = parse(current);
  const next = parse(candidate);
  for (const [index, number] of next.entries()) {
    if (number !== installed[index]) return number > installed[index];
  }
  return false;
}

async function checkVersion(version) {
  const response = await fetch(RELEASE, {
    signal: AbortSignal.timeout(10_000),
    credentials: "omit",
    referrerPolicy: "no-referrer",
  });
  if (!response.ok) throw new Error("无法检查更新，请查看发行页");
  const release = await response.json();
  const result = document.getElementById("update-result");
  if (result)
    result.textContent = newerRelease(version, release.tag_name)
      ? `发现新版本 ${release.tag_name}，请下载对应平台的发行包。`
      : `当前版本 ${version} 已是最新版本。`;
}

function reportDialog(report) {
  const dialog = document.createElement("dialog");
  dialog.className = "recovery-dialog";
  dialog.setAttribute("aria-labelledby", "recovery-title");
  dialog.innerHTML = `<h2 id="recovery-title">上次运行出现异常</h2>
    <p>记录仅保存在当前浏览器，不会自动上传。</p>
    <pre></pre>
    <form method="dialog" class="settings-actions">
      <button type="button" data-action="copy-diagnostics">复制诊断信息</button>
      <button type="button" data-action="retry-diagnostics">清除并重试</button>
      <button class="primary" autofocus>继续使用</button>
    </form>`;
  dialog.querySelector("pre").textContent = report;
  dialog.addEventListener("close", () => dialog.remove(), { once: true });
  document.body.append(dialog);
  dialog.showModal();
}

/** Keep one source location without recording exception messages or URLs. */
export function diagnosticLocation(source, origin, line, column) {
  if (!URL.canParse(source)) return null;
  const url = new URL(source);
  if (url.origin !== origin || !/^\/assets\/[\w-]+\.js$/.test(url.pathname))
    return null;
  return `${url.pathname}:${line}:${column}`;
}

/** Wire personal data and maintenance controls across HTMX swaps. */
export function initPersonal(ctx) {
  const { api, notify, userId, state, copyDisplayedText } = ctx;
  const version = document.querySelector("[data-page-tab]").dataset.version;
  const diagnostics = "otoha.diagnostics." + userId;
  const failed = (error) => notify(error.message, { tone: "error" });
  const diagnosticReport = () =>
    [
      `Otoha Web ${version}`,
      navigator.userAgent,
      localStorage.getItem(diagnostics) ?? "未记录异常",
    ].join("\n");
  function showVersion() {
    const output = document.getElementById("update-result");
    if (output) output.textContent = "Otoha Web " + version;
    const age = document.getElementById("personal-age");
    if (age)
      age.checked = new URLSearchParams(state.browseQuery).get("age") === "all";
  }
  showVersion();
  document.addEventListener("htmx:afterSwap", showVersion);
  try {
    if (!state.player.incognito && localStorage.getItem(diagnostics))
      reportDialog(diagnosticReport());
  } catch (error) {
    console.warn("无法读取本地诊断记录", error.name);
  }
  window.addEventListener("error", (event) => {
    if (state.player.incognito) return;
    const source = diagnosticLocation(
      event.filename,
      location.origin,
      event.lineno,
      event.colno,
    );
    if (!source) return;
    try {
      localStorage.setItem(diagnostics, source);
    } catch (error) {
      console.warn("无法写入本地诊断记录", error.name);
    }
  });
  document.addEventListener("change", async ({ target }) => {
    if (target.id === "personal-theme") {
      state.theme = target.value;
      try {
        localStorage.setItem("otoha.theme", state.theme);
      } catch (error) {
        console.warn("外观设置仅在本次会话生效", error.name);
      }
      ctx.render();
      return;
    }
    if (target.id === "personal-age") {
      const age = target.checked ? "all" : "general";
      setAge(userId, age);
      const params = new URLSearchParams(state.browseQuery);
      params.set("age", age);
      await ctx
        .requestPage("/settings?" + params, { navigate: true })
        .catch(failed);
      return;
    }
    if (target.id !== "personal-file" || !target.files.length) return;
    const [file] = target.files;
    target.value = "";
    try {
      if (file.size > MAX_BYTES) throw new Error("请选择 32 MiB 以内的备份");
      const backup = JSON.parse(await file.text());
      validateBackup(backup);
      if (
        !confirm(
          "用这份备份覆盖当前账号的收听记录、本机收藏、列表、关注和偏好？",
        )
      )
        return;
      const view = await restoreBackup(userId, backup, localStorage, (body) =>
        api("/api/personal", { method: "PUT", body }),
      );
      ctx.revokePlayerRecording();
      document.cookie = `otoha_view=${view}; Path=/; Max-Age=31536000; SameSite=Lax`;
      setAge(userId, backup.local.age);
      const url = new URL(location.href);
      url.searchParams.delete("age");
      url.searchParams.delete("view");
      location.replace(url);
    } catch (error) {
      failed(error);
    }
  });
  document.addEventListener("click", async ({ target }) => {
    const button = target.closest("button[data-action]");
    if (!button || button.disabled) return;
    const action = button.dataset.action;
    if (
      ![
        "export-personal",
        "backup-personal",
        "check-version",
        "copy-diagnostics",
        "retry-diagnostics",
        "clear-diagnostics",
        "save-mirror",
        "clear-covers",
      ].includes(action)
    )
      return;
    button.disabled = true;
    try {
      switch (action) {
        case "backup-personal":
        case "export-personal": {
          const local = readLocal(userId);
          const server = await api("/api/personal", {
            signal: AbortSignal.timeout(30_000),
          });
          const exportedAtMs = Date.now();
          download(
            action === "export-personal"
              ? personalReport(local, server, exportedAtMs)
              : {
                  format: BACKUP_FORMAT,
                  formatVersion: 1,
                  exportedAtMs,
                  local,
                  history: server.history,
                },
          );
          break;
        }
        case "check-version":
          await checkVersion(version);
          break;
        case "copy-diagnostics":
          await copyDisplayedText(diagnosticReport());
          break;
        case "retry-diagnostics":
          localStorage.removeItem(diagnostics);
          location.reload();
          break;
        case "clear-diagnostics":
          localStorage.removeItem(diagnostics);
          notify("诊断记录已清除");
          break;
        case "save-mirror": {
          const url = document.getElementById("mirror-address").value.trim();
          await api("/api/preferences/mirror", {
            method: "PUT",
            body: { url },
          });
          location.reload();
          break;
        }
        case "clear-covers": {
          if (!confirm("清理服务端缓存的封面？后续浏览时将重新获取。")) break;
          const result = await api("/api/cache/covers", { method: "DELETE" });
          notify(`已清理 ${result.count} 张封面`);
          break;
        }
      }
    } catch (error) {
      failed(error);
    } finally {
      button.disabled = false;
    }
  });
}
