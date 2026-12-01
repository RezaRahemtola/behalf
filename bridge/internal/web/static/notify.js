// /notify: subscribes this browser to approval notifications for one
// address, through gnotif (primary, /sw.js at scope /) and the bridge's own
// push (backup, /bp/sw.js at scope /bp/).
import { Gnotif } from "/static/gnotif-0.4.0.js";

const root = document.getElementById("notify");
const cfg = root.dataset;
const form = document.getElementById("form");
const input = document.getElementById("address");
const enableBtn = document.getElementById("enable");
const disableBtn = document.getElementById("disable");
const msg = document.getElementById("msg");
const ADDRESS = /^g1[02-9ac-hj-np-z]{38}$/;
const STORE_KEY = "behalf.notify.address";

function show(id, text, cls) {
  const el = document.querySelector(`#${id} .state`);
  el.textContent = text;
  el.className = `state ${cls || ""}`;
}

function say(text) {
  msg.textContent = text;
}

const supported = "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
const gnotif = cfg.gnotifServer
  ? new Gnotif({ server: cfg.gnotifServer, network: cfg.gnotifNetwork || undefined, serviceWorker: "/sw.js" })
  : null;

function b64urlToBytes(s) {
  const pad = "=".repeat((4 - (s.length % 4)) % 4);
  const bin = atob((s + pad).replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(bin, (c) => c.charCodeAt(0));
}

function sameKey(buf, bytes) {
  if (!buf) return false;
  const a = new Uint8Array(buf);
  return a.length === bytes.length && a.every((v, i) => v === bytes[i]);
}

// Backup channel ---------------------------------------------------------

async function backupRegistration() {
  const reg = await navigator.serviceWorker.register("/bp/sw.js", { scope: "/bp/" });
  if (reg.active) return reg;
  const sw = reg.installing || reg.waiting;
  await new Promise((resolve) => {
    if (!sw || sw.state === "activated") return resolve();
    sw.addEventListener("statechange", () => sw.state === "activated" && resolve());
  });
  return reg;
}

async function post(path, body) {
  const r = await fetch(path, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
    credentials: "same-origin",
  });
  if (!r.ok) throw new Error(`${path}: ${r.status} ${(await r.text()).trim()}`);
}

async function enableBackup(address) {
  const key = b64urlToBytes(cfg.vapid);
  const reg = await backupRegistration();
  let sub = await reg.pushManager.getSubscription();
  if (sub && !sameKey(sub.options.applicationServerKey, key)) {
    await sub.unsubscribe();
    sub = null;
  }
  if (!sub) {
    sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  }
  await post("/bp/subscribe", { address, subscription: sub.toJSON() });
}

async function disableBackup() {
  const reg = await navigator.serviceWorker.getRegistration("/bp/");
  const sub = reg && (await reg.pushManager.getSubscription());
  if (!sub) return;
  await post("/bp/unsubscribe", { endpoint: sub.endpoint });
  await sub.unsubscribe();
}

async function backupEnabled() {
  const reg = await navigator.serviceWorker.getRegistration("/bp/");
  return !!(reg && (await reg.pushManager.getSubscription()) && Notification.permission === "granted");
}

// Primary channel (gnotif) -----------------------------------------------

// approvalTriggers picks r/behalf's two triggers by event and param, never
// by position or a stored id.
async function approvalTriggers() {
  const ts = await gnotif.triggers(cfg.target);
  return ts.filter((t) => t.verified && t.event === "ApprovalRequested" && (t.param === "owner" || t.param === "approver"));
}

async function enableGnotif(address) {
  const ts = await approvalTriggers();
  if (ts.length === 0) throw new Error("the realm has not declared its gnotif triggers yet");
  await gnotif.enable();
  await gnotif.setOptins(ts.map((t) => ({ trigger: t.id, value: address })));
}

// UI -----------------------------------------------------------------------

async function refresh() {
  if (!supported) {
    show("ch-gnotif", "not supported in this browser", "bad");
    show("ch-backup", "not supported in this browser", "bad");
    enableBtn.disabled = disableBtn.disabled = true;
    say("This browser cannot receive web push. On iPhone and iPad, add this page to the Home Screen first.");
    return;
  }
  if (!gnotif) {
    show("ch-gnotif", "not configured on this bridge", "off");
  } else {
    try {
      const on = await gnotif.enabled();
      show("ch-gnotif", on ? "on" : "off", on ? "on" : "off");
    } catch (e) {
      show("ch-gnotif", "unavailable", "bad");
    }
  }
  if (!cfg.vapid) {
    show("ch-backup", "not configured on this bridge", "off");
  } else {
    const on = await backupEnabled().catch(() => false);
    show("ch-backup", on ? "on" : "off", on ? "on" : "off");
  }
}

form.addEventListener("submit", async (e) => {
  e.preventDefault();
  const address = input.value.trim();
  if (!ADDRESS.test(address)) {
    say("Enter a gno.land address: g1 followed by 38 characters.");
    input.focus();
    return;
  }
  try {
    localStorage.setItem(STORE_KEY, address);
  } catch {}
  enableBtn.disabled = true;
  say("Asking for permission…");
  // Ask while the click's user activation lasts; both channels need it.
  if (Notification.permission === "default") await Notification.requestPermission();
  const errors = [];
  if (gnotif) {
    try {
      await enableGnotif(address);
    } catch (err) {
      errors.push(`gnotif: ${err.message || err}`);
    }
  }
  if (cfg.vapid) {
    try {
      if (Notification.permission !== "granted") throw new Error("notification permission denied");
      await enableBackup(address);
    } catch (err) {
      errors.push(`backup: ${err.message || err}`);
    }
  }
  enableBtn.disabled = false;
  await refresh();
  say(errors.length ? errors.join(" · ") : `Notifications are on for ${address}.`);
});

disableBtn.addEventListener("click", async () => {
  disableBtn.disabled = true;
  const errors = [];
  if (gnotif) {
    try {
      await gnotif.disable();
    } catch (err) {
      errors.push(`gnotif: ${err.message || err}`);
    }
  }
  if (cfg.vapid) {
    try {
      await disableBackup();
    } catch (err) {
      errors.push(`backup: ${err.message || err}`);
    }
  }
  disableBtn.disabled = false;
  await refresh();
  say(errors.length ? errors.join(" · ") : "Notifications are off on this device.");
});

try {
  input.value = localStorage.getItem(STORE_KEY) || "";
} catch {}
refresh();
