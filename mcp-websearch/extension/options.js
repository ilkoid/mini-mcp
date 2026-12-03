// options.js — настройка моста: токен + порт (chrome.storage.local).
// Автоматическая настройка (config.json рядом с манифестом) имеет приоритет:
// если установщик положил файл, ручные значения переопределяются им.
const $ = (id) => document.getElementById(id);
const msg = (text, cls) => {
  const m = $("msg");
  m.textContent = text;
  m.className = cls; // ok | err
};
const EXT_VERSION = (chrome.runtime.getManifest().version || "").trim();

async function readConfigFile() {
  try {
    const resp = await fetch(`${chrome.runtime.getURL("config.json")}?t=${Date.now()}`, {
      cache: "no-store",
    });
    if (!resp.ok) return null;
    const j = await resp.json();
    return j && typeof j === "object" ? j : null;
  } catch {
    return null;
  }
}

async function load() {
  const got = await chrome.storage.local.get(["token", "port"]);
  const file = await readConfigFile();
  const fileToken = ((file && file.token) || "").trim();
  const filePort = Number(file && file.port) || 0;
  $("token").value = fileToken || got.token || "";
  $("port").value = filePort || Number(got.port) || 8765;

  const target = ((file && file.version) || "").trim();
  const state = $("state");
  if (fileToken) {
    state.textContent =
      `Источник настройки: config.json (автоматический).` +
      ` Загруженная версия расширения: ${EXT_VERSION}.` +
      (target && target !== EXT_VERSION ? ` На диске: ${target} — расширение перезагрузится само.` : "");
  } else {
    state.textContent =
      `Источник настройки: ручной (chrome.storage).` +
      ` Загруженная версия расширения: ${EXT_VERSION}.` +
      (target ? ` На диске: ${target} — нужна перезагрузка расширения.` : "");
  }
}

$("save").onclick = async () => {
  const port = Number($("port").value) || 8765;
  await chrome.storage.local.set({ token: $("token").value.trim(), port });
  msg("Сохранено. Фоновый цикл перезапустится сам (storage.onChanged).", "ok");
};

$("test").onclick = async () => {
  msg("Проверяю…", "ok");
  const port = Number($("port").value) || 8765;
  const token = $("token").value.trim();
  try {
    const r = await fetch(`http://127.0.0.1:${port}/health`, {
      headers: { "X-Bridge-Token": token },
    });
    if (r.status === 200) msg("OK — мост отвечает, токен верный.", "ok");
    else if (r.status === 401) msg("HTTP 401 — мост жив, но токен неверный.", "err");
    else msg(`HTTP ${r.status} — это не наш мост (порт занят чужим?).`, "err");
  } catch (e) {
    msg("Мост не поднят. Запусти mcp-websearch (обычная регистрация в\n" +
        "агенте уже поднимает его лениво — вызови любой bridge-инструмент\n" +
        "или `mcp-websearch --selftest-bridge`).\n\n" + e, "err");
  }
};

load();
