// Settings › Network's No proxy row (Auto / Off / Custom CIDR list).
// app.js imports this when Settings draws Network, so it weighs nothing on the core.
const noProxyState = { custom: false };
const DEFAULT_NO_PROXY = "10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, 100.64.0.0/10, fc00::/7, fe80::/10, *.local";

window.renderNoProxy = function (s, keep) {
  const raw = (s.noProxy || "").trim();
  const cur = !raw ? "auto" : raw.toLowerCase() === "none" ? "off" : "custom";
  const mode = noProxyState.custom ? "custom" : cur;
  $("#noProxySub").textContent = cur === "auto"
    ? t("Local networks and system exceptions bypass the proxy; localhost always goes direct")
    : cur === "off"
      ? t("Only localhost goes direct; private and local network addresses go through the proxy")
      : t("Bypassing {list}; localhost always goes direct", { list: raw });
  const box = $("#noProxySegs");
  box.replaceChildren();
  const row = el("div", "proxy-controls");
  box.append(row);
  let picking = false;
  let saveOnLeave = null;
  const pick = (id) => {
    noProxyState.custom = id === "custom";
    if (id === "auto") savePrefs({ ...keep, noProxy: "" });
    else if (id === "off") savePrefs({ ...keep, noProxy: "none" });
    else renderNoProxy(s, keep);
  };
  if (mode === "custom") {
    const initial = cur === "custom" ? raw : (s.noProxyCustom || DEFAULT_NO_PROXY);
    const i = input(initial, "192.168.0.0/16, *.local, internal.example");
    i.className = "proxy";
    i.setAttribute("aria-label", t("Bypass list"));
    let saving = false;
    const save = () => {
      const v = i.value.trim();
      if (!v || saving) return;
      if (v === raw) { noProxyState.custom = false; renderNoProxy(s, keep); return; }
      saving = true;
      noProxyState.custom = false;
      savePrefs({ ...keep, noProxy: v });
    };
    saveOnLeave = (e) => {
      if (box.contains(e.relatedTarget)) return;
      queueMicrotask(() => { if (i.isConnected && !picking) save(); });
    };
    i.onkeydown = (e) => { e.stopPropagation(); if (e.key === "Enter") save(); else if (e.key === "Escape") { noProxyState.custom = false; renderNoProxy(s, keep); } };
    i.onfocus = () => { picking = false; };
    i.onblur = saveOnLeave;
    const apply = el("button", "text", t("Save"));
    apply.onclick = save;
    apply.onblur = saveOnLeave;
    row.append(i, apply);
    if (noProxyState.custom) queueMicrotask(() => i.focus());
  }
  const modes = segs([["auto", t("Auto")], ["off", t("Off")], ["custom", t("Custom")]], mode, pick);
  modes.onpointerdown = () => { picking = true; };
  for (const button of modes.querySelectorAll("button")) button.onblur = saveOnLeave;
  row.append(modes);
};
