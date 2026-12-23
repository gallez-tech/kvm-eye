"use strict";
(() => {
  const panel = $("boot"), watch = $("watchBoot"), list = $("bootEvents");
  let watching = false, generation = 0, lastKey = "";
  $("exportReport").href = mediaURL("api/diagnostics/export");

  async function events() {
    const n = ++generation;
    const params = new URLSearchParams({q:$("eventQuery").value, last:$("eventScope").value === "last" ? "1" : "0"});
    try {
      const rows = await api("api/events?" + params);
      if (n !== generation) return;
      const key = params + ":" + rows[0]?.id + ":" + rows.length;
      if (lastKey === key) return;
      lastKey = key;
      list.replaceChildren();
      if (!rows.length) list.textContent = "No matching events.";
      for (const e of rows) {
        const li = document.createElement("li"), time = document.createElement("time");
        time.dateTime = e.at;
        time.textContent = new Date(e.at).toLocaleString();
        time.className = "muted";
        li.append(time, e.detail || e.kind);
        if (e.image) {
          const btn = document.createElement("button");
          btn.textContent = "View frame";
          btn.onclick = () => {
            $("lightbox").querySelector("img").src = mediaURL("api/events/" + e.id);
            $("lightbox").classList.add("on");
          };
          li.append(btn);
        }
        if (e.text) {
          const text = document.createElement("p");
          text.className = "muted";
          text.textContent = e.text;
          li.append(text);
        }
        list.append(li);
      }
    } catch (e) {
      if (generation === n) { lastKey = ""; list.textContent = e.message; }
    }
  }

  let serial = 0;
  async function update(method = "GET") {
    const n = ++serial;
    try {
      const h = await api("api/boot", {method});
      if (n !== serial) return;
      watching = h.watching;
      watch.textContent = watching ? "Stop watching" : "Watch reboot";
      watch.disabled = false;
      const elapsed = h.started ? Math.max(0,Math.round(((h.ended ? Date.parse(h.ended) : Date.now()) - Date.parse(h.started))/1000)) : 0;
      $("bootSummary").textContent = h.session ? " · " + (h.outcome || h.stage) + " · " + elapsed + "s" : "";
      $("bootState").textContent = ["Power " + h.power, "Video " + h.video, "SSH " + h.ssh, "Storage " + h.storage].join(" · ");
      if (panel.open) await events();
    } catch (e) { $("bootState").textContent = e.message; }
  }
  watch.onclick = async () => {
    watch.disabled = true;
    if (!watching) { $("eventScope").value = "last"; $("eventQuery").value = ""; }
    try { await update(watching ? "DELETE" : "POST"); } finally { watch.disabled = false; }
  };
  $("eventSearch").onsubmit = e => { e.preventDefault(); events(); };
  $("eventScope").onchange = events;
  panel.ontoggle = () => { if (panel.open) update(); };
  async function poll() {
    if (retired) return;
    if (!document.hidden && (panel.open || watching || watch.disabled)) await update();
    setTimeout(poll, watching ? 1800 : 5000);
  }
  update().finally(() => setTimeout(poll, 1800));
})();
