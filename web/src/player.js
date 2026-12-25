// Browser integrations share the same audio element and subtitle clock as the
// persistent player. They must never take over the application's audio output.
const REPEAT_MODES = ["off", "one", "all"];
const METER_INTERVAL_MS = 50;
const METER_RANGE_DB = 60;
const METER_SEGMENTS = 18;
const DRAG_THRESHOLD = 5;
const SCREEN_MARGIN = 10;

/** Validate one account's local preferences and discard unrelated fields. */
export function parsePlayerSettings(value) {
  if (
    typeof value?.incognito !== "boolean" ||
    typeof value.showSubtitles !== "boolean" ||
    !REPEAT_MODES.includes(value.repeat)
  ) {
    throw new TypeError("播放器偏好无效");
  }
  const { incognito, showSubtitles, repeat, position } = value;
  const settings = { incognito, showSubtitles, repeat };
  if (position != null) {
    const { x, y } = position;
    if (![x, y].every((n) => Number.isFinite(n) && n >= 0 && n <= 1)) {
      throw new TypeError("悬浮字幕位置无效");
    }
    settings.position = { x, y };
  }
  return settings;
}

/** Convert PCM sample amplitude to the visible segments on a 60 dB scale. */
export function meterLevel(samples, gain) {
  let energy = 0;
  for (const sample of samples) energy += sample * sample;
  if (!energy || !gain) return 0;
  const db = 20 * Math.log10(gain * Math.sqrt(energy / samples.length));
  return Math.round(
    METER_SEGMENTS * Math.max(0, Math.min(1, 1 + db / METER_RANGE_DB)),
  );
}

function levelMeter(audio) {
  let context;
  let stream;
  let timer;
  let element;

  function stop() {
    clearInterval(timer);
    if (stream) {
      for (const track of stream.getTracks()) track.stop();
      stream = null;
    }
    if (context) {
      context
        .close()
        .catch((error) => console.warn("关闭电平表失败", error.name));
      context = null;
    }
    if (element) element.hidden = true;
    element = null;
  }

  function sync(active) {
    const next = active ? document.getElementById("player-meter") : null;
    if (element === next) return;
    stop();
    const capture = audio.captureStream ?? audio.mozCaptureStream;
    if (!next || !capture || !window.AudioContext) return;
    try {
      stream = capture.call(audio);
      if (!stream.getAudioTracks().length) {
        stop();
        return;
      }
      context = new AudioContext();
      const analyser = context.createAnalyser();
      const samples = new Float32Array(analyser.fftSize);
      context.createMediaStreamSource(stream).connect(analyser);
      element = next;
      element.hidden = false;
      timer = setInterval(() => {
        analyser.getFloatTimeDomainData(samples);
        const level = meterLevel(samples, audio.muted ? 0 : audio.volume);
        element.style.setProperty("--level", String(level / METER_SEGMENTS));
      }, METER_INTERVAL_MS);
    } catch (error) {
      stop();
      console.warn("浏览器不支持当前音轨电平检测", error.name);
    }
  }
  return { sync, stop };
}

function bindMediaActions(actions) {
  const session = navigator.mediaSession;
  if (!session) return;
  for (const [name, handler] of Object.entries(actions)) {
    try {
      session.setActionHandler(name, handler);
    } catch (error) {
      // Some browsers implement only play and pause.
      if (error.name !== "NotSupportedError") throw error;
    }
  }
}

/** Keep lock-screen controls relative to a chapter, even in a shared HLS file. */
export function syncMediaPosition(session, player) {
  if (!session?.setPositionState) return;
  const { duration, currentTime, playbackRate } = player;
  if (!Number.isFinite(duration) || duration <= 0) {
    session.setPositionState();
    return;
  }
  session.setPositionState({
    duration,
    playbackRate,
    position: Math.min(duration, Math.max(0, currentTime)),
  });
}

function mediaSession(player, actions) {
  bindMediaActions(actions);
  let lastTrack;
  let lastPrivate;
  function sync() {
    const session = navigator.mediaSession;
    if (!session) return;
    session.playbackState = player.playing ? "playing" : "paused";
    if (!player.track) session.playbackState = "none";
    const hidden = player.privateQueue || player.incognito;
    if (lastTrack === player.track && lastPrivate === hidden) return;
    lastTrack = player.track;
    lastPrivate = hidden;
    if (!window.MediaMetadata || !player.track) {
      session.metadata = null;
      return;
    }
    // Empty metadata can expose the current document title on the lock screen.
    session.metadata = new MediaMetadata(
      hidden
        ? { title: "Otoha · 无痕" }
        : {
            title:
              player.track.title ||
              player.track.rel_path?.split("/").pop() ||
              player.workTitle,
            album: player.workTitle,
            artist: player.workVas.join(" / ") || player.track.workCircle || "",
            artwork: [
              { src: `/api/cover/${encodeURIComponent(player.workno)}` },
            ],
          },
    );
  }
  return sync;
}

function positionSubtitle(button, position) {
  if (!position || button.hidden) return;
  const dx = Math.max(0, innerWidth - button.offsetWidth - SCREEN_MARGIN * 2);
  const dy = Math.max(0, innerHeight - button.offsetHeight - SCREEN_MARGIN * 2);
  Object.assign(button.style, {
    left: `${SCREEN_MARGIN + dx * position.x}px`,
    top: `${SCREEN_MARGIN + dy * position.y}px`,
    bottom: "auto",
    transform: "none",
  });
}

function bindSubtitleDrag(button, player, save) {
  let drag;
  let moved = false;
  button.addEventListener("pointerdown", (event) => {
    if (!event.isPrimary || event.button !== 0) return;
    const box = button.getBoundingClientRect();
    drag = { x: event.clientX, y: event.clientY, left: box.left, top: box.top };
    moved = false;
    button.setPointerCapture(event.pointerId);
  });
  button.addEventListener("pointermove", (event) => {
    if (!event.isPrimary || !drag) return;
    const dx = event.clientX - drag.x;
    const dy = event.clientY - drag.y;
    if (!moved && Math.hypot(dx, dy) < DRAG_THRESHOLD) return;
    moved = true;
    const fraction = (position, size) =>
      Math.max(
        0,
        Math.min(
          1,
          (position - SCREEN_MARGIN) / Math.max(1, size - 2 * SCREEN_MARGIN),
        ),
      );
    player.position = {
      x: fraction(drag.left + dx, innerWidth - button.offsetWidth),
      y: fraction(drag.top + dy, innerHeight - button.offsetHeight),
    };
    positionSubtitle(button, player.position);
  });
  button.addEventListener("lostpointercapture", () => {
    if (moved) save();
    drag = null;
  });
  button.addEventListener("click", (event) => {
    if (moved && event.detail) event.stopPropagation();
    moved = false;
  });
}

function subtitleOverlay(player, refresh) {
  let floating;
  let video;
  let draw;
  let lastText;

  function sync() {
    if (!draw) return;
    const text = player.playing
      ? player.activeSubtitle || player.subtitleStatus
      : "已暂停";
    if (text !== lastText) {
      lastText = text;
      draw(text);
    }
  }

  function release() {
    if (video) {
      video.pause();
      for (const track of video.srcObject.getTracks()) track.stop();
      video.srcObject = null;
    }
    floating = video = draw = lastText = null;
    refresh();
  }

  function close() {
    if (floating) floating.close();
    if (video && document.pictureInPictureElement === video) {
      document
        .exitPictureInPicture()
        .catch((error) => console.warn("结束字幕画中画失败", error.name));
    }
  }

  async function open() {
    if (floating || video) {
      close();
      return;
    }
    if (window.documentPictureInPicture) {
      floating = await window.documentPictureInPicture.requestWindow({
        width: 480,
        height: 118,
      });
      const body = floating.document.body;
      body.style.cssText =
        "margin:0;background:#111;color:white;display:grid;place-items:center;" +
        "min-height:100vh;font:500 20px/1.5 system-ui;text-align:center;white-space:pre-wrap;overflow-wrap:anywhere";
      const line = floating.document.createElement("div");
      line.style.padding = "8px 16px";
      body.append(line);
      draw = (text) => {
        line.textContent = text;
      };
      floating.addEventListener("pagehide", release, { once: true });
    } else {
      // Safari and some Chromium versions only expose video PiP. The canvas
      // stream contains text pixels alone, never the source audio or artwork.
      const canvas = document.createElement("canvas");
      if (!document.pictureInPictureEnabled || !canvas.captureStream) {
        throw new Error(
          "此浏览器不支持跨应用字幕，请用 HTTPS 或 localhost 打开支持画中画的浏览器。",
        );
      }
      canvas.width = 960;
      canvas.height = 240;
      const ctx = canvas.getContext("2d");
      ctx.font = "500 36px system-ui";
      ctx.textAlign = "center";
      draw = (text) => {
        ctx.fillStyle = "#111";
        ctx.fillRect(0, 0, canvas.width, canvas.height);
        ctx.fillStyle = "#fff";
        const lines = text
          .split("\n")
          .flatMap((line) => line.match(/.{1,24}/gu) || []);
        const height = Math.min(52, canvas.height / Math.max(1, lines.length));
        const top = (canvas.height - height * lines.length) / 2;
        ctx.font = `500 ${Math.min(36, height * 0.8)}px system-ui`;
        lines.forEach((line, index) => {
          ctx.fillText(
            line,
            canvas.width / 2,
            top + (index + 0.8) * height,
            canvas.width - 32,
          );
        });
      };
      video = document.createElement("video");
      video.muted = true;
      video.playsInline = true;
      video.srcObject = canvas.captureStream(5);
      sync();
      try {
        await video.play();
        await video.requestPictureInPicture();
      } catch (error) {
        release();
        throw error;
      }
      video.addEventListener("leavepictureinpicture", release, { once: true });
    }
    sync();
    refresh();
  }
  return { open, sync, close, active: () => Boolean(floating || video) };
}

function updateTimeline(player) {
  if (!player.queueOpen || !["chapters", "subtitles"].includes(player.panel))
    return;
  const list = document.querySelector("#player-queue .queue-items");
  if (!list) return;
  const current = player.currentTime;
  const chapters = player.panel === "chapters";
  const items = chapters ? player.track?.chapters : player.cues;
  if (!items?.length) return;
  const active = new Set();
  for (let i = 0; i < items.length; i++) {
    const item = items[i];
    if (item.start > current) break;
    if (chapters && (items[i + 1]?.start ?? Infinity) > current) active.add(i);
    if (!chapters && current < item.end) active.add(i);
  }
  const key = [...active].join(",");
  if (list.dataset.active === key) return;
  list.dataset.active = key;
  const buttons = list.querySelectorAll(".player-line");
  buttons.forEach((button, i) => {
    if (active.has(i)) button.setAttribute("aria-current", "true");
    else button.removeAttribute("aria-current");
  });
  const first = buttons[active.values().next().value];
  if (first && !list.matches(":hover, :focus-within")) {
    first.scrollIntoView({ block: "center", behavior: "instant" });
  }
}

function updateTitleOverflow() {
  const title = document.querySelector(".player-track-title");
  if (!title) return;
  const overflow = title.scrollWidth - title.clientWidth;
  title.classList.toggle("is-overflowing", overflow > 0);
  if (overflow > 0) {
    title.style.setProperty("--offset", `-${overflow}px`);
    title.style.setProperty("--duration", `${Math.max(5, overflow / 30)}s`);
  }
}

function updateTimerLabel(player) {
  const trigger = document.getElementById("player-timer-trigger");
  if (!trigger) return;
  let label = "睡眠定时";
  if (player.sleepBoundary === "work") label = "播完当前作品停止";
  if (player.sleepBoundary === "track") label = "播完当前音轨停止";
  if (player.sleepDeadline) {
    const seconds = Math.ceil(
      Math.max(0, player.sleepDeadline - Date.now()) / 1000,
    );
    label = `睡眠定时 · ${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
  }
  if (trigger.title !== label) {
    trigger.title = label;
    trigger.setAttribute("aria-label", label);
  }
}

/** Attach browser controls after login. No media request is made at startup. */
export function createBrowserPlayer({
  player,
  audio,
  actions,
  userID,
  notify,
  render,
}) {
  const key = `otoha.player.${userID}`;
  const meter = levelMeter(audio);
  const syncSession = mediaSession(player, actions);

  function apply(settings) {
    Object.assign(player, settings);
    if (player.incognito && player.track) player.privateQueue = true;
  }

  function load() {
    try {
      const raw = localStorage.getItem(key);
      if (raw !== null) apply(parsePlayerSettings(JSON.parse(raw)));
    } catch (error) {
      apply({ incognito: true });
      notify("无法读取播放器偏好，已开启无痕收听", { tone: "error" });
      console.warn("读取播放器偏好失败", error.name);
    }
  }

  function save() {
    try {
      localStorage.setItem(key, JSON.stringify(parsePlayerSettings(player)));
    } catch (error) {
      notify("当前播放器偏好仅对本页生效", { tone: "error" });
      console.warn("保存播放器偏好失败", error.name);
    }
  }

  function syncSettings() {
    const settings = document.getElementById("player-settings");
    if (!settings) return;
    if (!settings.firstElementChild) {
      settings.innerHTML = `<div class="settings-actions">
        <button type="button" data-action="toggle-incognito">无痕收听</button>
        <button type="button" data-action="toggle-player-subtitles">页内悬浮字幕</button>
        <button type="button" data-action="player-pip">跨应用字幕</button>
        <button type="button" data-action="reset-subtitle">重置字幕位置</button>
      </div>
      <p class="settings-note">无痕时暂停记录历史、进度、时长和标签访问。关闭后重新选曲才会恢复记录。</p>
      <p class="settings-note">拖动字幕可调整位置，点击打开时间轴。跨应用字幕需要浏览器支持画中画。</p>`;
    }
    settings
      .querySelector('[data-action="toggle-incognito"]')
      .setAttribute("aria-pressed", String(player.incognito));
  }

  function syncOverlayButtons() {
    syncSettings();
    document
      .getElementById("player-sub")
      ?.classList.toggle("caption-in-pip", overlay.active());
    for (const button of document.querySelectorAll(
      '[data-action="toggle-player-subtitles"]',
    )) {
      button.setAttribute(
        "aria-pressed",
        String(player.showSubtitles && !overlay.active()),
      );
    }
    for (const button of document.querySelectorAll(
      '[data-action="player-pip"]',
    )) {
      button.setAttribute("aria-pressed", String(overlay.active()));
      button.textContent = overlay.active() ? "关闭跨应用字幕" : "跨应用字幕";
    }
  }
  const overlay = subtitleOverlay(player, syncOverlayButtons);

  function toggleInlineCaptions() {
    player.showSubtitles = overlay.active() || !player.showSubtitles;
    overlay.close();
    save();
  }

  function syncTime() {
    const button = document.getElementById("player-sub");
    if (button) positionSubtitle(button, player.position);
    updateTimeline(player);
    updateTimerLabel(player);
    syncMediaPosition(navigator.mediaSession, player);
    overlay.sync();
  }

  function syncMeter() {
    meter.sync(
      player.queueOpen &&
        player.panel === "info" &&
        player.playing &&
        !document.hidden,
    );
  }

  function sync() {
    syncMeter();
    syncSession();
    syncOverlayButtons();
    updateTitleOverflow();
    syncTime();
  }

  load();
  window.addEventListener("storage", (event) => {
    if (event.key !== key) return;
    load();
    render();
  });
  window.addEventListener("resize", () => {
    updateTitleOverflow();
    syncTime();
  });
  document.addEventListener("visibilitychange", syncMeter);
  audio.addEventListener("playing", syncMeter);
  audio.addEventListener("emptied", meter.stop);
  return {
    save,
    sync,
    syncTime,
    toggleInlineCaptions,
    closeOverlay: overlay.close,
    toggleOverlay: overlay.open,
    bindSubtitle: (button) => bindSubtitleDrag(button, player, save),
  };
}
