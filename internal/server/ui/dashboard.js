"use strict";

const $ = id => document.getElementById(id);
const types = {none:"Off", jetkvm:"JetKVM", http:"HTTP", v4l2:"USB", vdo:"VDO.Ninja"};
const states = {
  live:["Live", "live"], camera:["Panel live", "live"], connected:["Connected", "live"],
  no_signal:["No signal", "warn"], offline:["Reconnecting", "warn"], input_only:["Input only", ""],
  error:["Check setup", "bad"], pending:["Checking", ""]
};
const tiles = new Map();
let first = true, refreshing = false, editing = null, step = 0, checking, saving = false;

async function request(path, method = "GET", data, revision, signal) {
  const headers = {"Content-Type":"application/json"};
  if (revision) headers["If-Match"] = '"' + revision + '"';
  const r = await fetch("/api/machines" + path, {method, signal, headers, body:JSON.stringify(data), cache:"no-store"});
  if (r.status === 204) return;
  if (r.status === 401) throw new Error("Sign in again to manage these machines.");
  if (!r.headers.get("content-type")?.includes("application/json")) throw new Error("The dashboard is unavailable. Check your connection.");
  const result = await r.json();
  if (!r.ok) throw new Error(result.error || r.statusText);
  return result;
}

function sources(m) {
  return ["Video " + types[m.video], "Input " + types[m.input], m.camera !== "none" && "Panel " + types[m.camera]].filter(Boolean).join("  ·  ");
}

function preview(tile, state, blob) {
  const [label, tone] = states[state] || states.offline;
  const status = tile.el.querySelector(".state");
  status.textContent = label;
  status.className = "state " + tone;
  const img = tile.el.querySelector("img");
  const placeholder = tile.el.querySelector(".preview span");
  img.hidden = !blob;
  placeholder.hidden = !!blob;
  placeholder.textContent = state === "connected" || state === "input_only" ? "No video configured" :
    state === "error" ? "Edit the connection settings" : state === "offline" ? "Waiting for a picture" : label;
  if (tile.url) URL.revokeObjectURL(tile.url);
  tile.url = blob && URL.createObjectURL(blob);
  if (tile.url) img.src = tile.url;
  else img.removeAttribute("src");
}

async function updatePreview(tile) {
  if (tile.loading || tile.el.hidden || !tile.machine.ready) return;
  tile.loading = true;
  try {
    const r = await fetch(tile.base + "thumbnail.jpg?revision=" + tile.machine.revision,
      {cache:"no-store", signal:AbortSignal.timeout(6000)});
    if (!r.ok) throw new Error();
    const blob = r.status === 200 && r.headers.get("content-type") === "image/jpeg" ? await r.blob() : null;
    if (tile.el.isConnected) preview(tile, r.headers.get("X-KVM-State"), blob);
  } catch {
    if (tile.el.isConnected) preview(tile, "offline");
  } finally { tile.loading = false; }
}

function createTile(machine) {
  const el = $("tile").content.firstElementChild.cloneNode(true);
  const base = "/machines/" + machine.id + "/";
  const tile = {el, base, machine};
  el.querySelector("h2").textContent = machine.name;
  el.querySelector(".sources").textContent = sources(machine);
  for (const link of el.querySelectorAll("a")) {
    if (machine.ready) link.href = base;
    else link.hidden = link.classList.contains("open");
    link.setAttribute("aria-label", "Open " + machine.name);
  }
  if (machine.repair) el.querySelector(".edit").textContent = "Repair";
  el.querySelector(".edit").onclick = () => openWizard(machine);
  const copy = el.querySelector(".copy");
  copy.hidden = !machine.ready;
  copy.onclick = async () => {
    const url = location.origin + base + "mcp";
    try {
      await navigator.clipboard.writeText(url);
      copy.textContent = "Copied";
      setTimeout(() => copy.textContent = "Copy MCP", 1800);
    } catch {
      $("endpoint").value = url;
      $("copy").hidden = false;
      $("endpoint").select();
    }
  };
  preview(tile, machine.ready ? "pending" : "error");
  tiles.set(machine.id, tile);
  return tile;
}

function filter() {
  const query = $("search").value.trim().toLowerCase();
  let visible = 0;
  for (const {el, machine} of tiles.values()) {
    el.hidden = !(machine.name + " " + machine.id).toLowerCase().includes(query);
    if (!el.hidden) visible++;
  }
  $("empty").hidden = visible > 0;
  $("empty").textContent = tiles.size ? "No machines match your search." : "Add a machine to see its live preview and open the console.";
}

function render(items) {
  const revisions = new Set(items.map(m => m.revision));
  for (const [id, tile] of tiles) {
    if (revisions.has(tile.machine.revision)) continue;
    if (tile.url) URL.revokeObjectURL(tile.url);
    tile.el.remove();
    tiles.delete(id);
  }
  items.forEach((m, i) => {
    const {el} = tiles.get(m.id) || createTile(m);
    const h = m.health;
    el.querySelector(".health").textContent = h ? [
      "Power " + h.power, h.ssh !== "disabled" && "SSH " + h.ssh,
      h.tcp === "open" && h.latency_ms + " ms",
      h.frame && Math.max(0,Math.floor((Date.now()-Date.parse(h.frame))/1000)) + "s since frame",
      h.session && (h.outcome || h.stage),
      h.last_ready && "Last ready " + new Date(h.last_ready).toLocaleString(),
      !["disk","memory"].includes(h.storage) && "Storage " + h.storage
    ].filter(Boolean).join(" · ") : "";
    const c = m.control;
    const owner = c.held ? (c.by === "mcp" ? "Reserved by MCP" : "Reserved by browser") : c.busy ? "In use" : "Shared control";
    el.querySelector("small").textContent = m.id + "  ·  " + owner;
    if ($("grid").children[i] !== el) $("grid").insertBefore(el, $("grid").children[i] || null);
  });
  $("count").textContent = String(items.length);
  $("search").hidden = items.length < 4;
  if ($("search").hidden) $("search").value = "";
  filter();
  for (const tile of tiles.values()) updatePreview(tile);
}

async function refresh() {
  if (refreshing || document.hidden || !$("wizard").hidden) return;
  refreshing = true;
  try {
    const result = await request("", "GET", undefined, null, AbortSignal.timeout(8000));
    if (!$("wizard").hidden) return;
    $("notice").textContent = "";
    $("build").textContent = "v" + result.version + (result.vision ? " · Vision" : " · Portable");
    $("scope").textContent = result.authRequired ? "Token protected" : "Local access";
    $("overview").hidden = false;
    const admin = result.role === "admin";
    $("add").hidden = !admin;
    $("scope").textContent += " · " + result.role;
    render(result.machines);
    for(const tile of tiles.values()) tile.el.querySelector(".edit").hidden=!admin;
    if(!admin) first=false;
    if (first) {
      const id = new URLSearchParams(location.search).get("edit");
      if (id) {
        history.replaceState(null, "", "/");
        const machine = result.machines.find(m => m.id === id);
        if (machine) openWizard(machine, true);
        else $("notice").textContent = "This machine is no longer available.";
      } else if (!result.machines.length) openWizard(null);
    }
    first = false;
  } catch (e) {
    $("notice").textContent = e.message + " Retrying…";
    for (const tile of tiles.values()) preview(tile, "offline");
  } finally { refreshing = false; }
}

const fieldsets = ["profile", "connections", "review"];
const sourceInfo = {
  vdo:["VDO.Ninja", "vdo:STREAM_ID", "Paste a viewer link or stream ID. Requires FFmpeg on the server."],
  http:["JPEG or MJPEG URL", "https://camera/stream.mjpg", "Use an HTTP or HTTPS image or stream."],
  v4l2:["USB device", "/dev/video0", "Use a local MJPEG device or a stable /dev/v4l/by-id path."]
};

function hasJet(m) { return m && (m.video === "jetkvm" || m.input === "jetkvm"); }

function connectionFields(m) {
  function show(id, visible, saved, placeholder) {
    if (editing?.repair) saved = false;
    const input = $(id);
    input.disabled = !visible;
    input.required = visible && !saved;
    input.placeholder = saved ? "Saved · leave blank to keep" : placeholder;
  }
  $("jetFields").hidden = !hasJet(m);
  show("jetkvm",hasJet(m),hasJet(editing),"192.168.1.50");
  $("inputFields").hidden = m.input !== "http";
  show("inputAddress",m.input === "http",editing?.input === "http","https://controller/api/input");
  for (const [id, saved] of [["clearJetToken",hasJet(editing)],["clearInputToken",editing?.input === "http"]]) {
    $(id).parentElement.hidden = !saved;
  }
  for (const field of ["video","camera"]) {
    const label = $(field + "Field");
    const info = sourceInfo[m[field]];
    label.hidden = !info;
    show(field+"Address",!!info,m[field] === editing?.[field],info?.[1] || "");
    if (info) {
      label.querySelector("span").textContent = (field === "video" ? "KVM video · " : "Panel camera · ") + info[0];
      label.querySelector("small").textContent = info[2];
    }
  }
}

const advanced = {
  size:"USB size", fps:"Capture FPS", vdoInterface:"VDO.Ninja interface", ocrLang:"OCR",
  confidence:"Confidence (%)", uploadMiB:"Upload limit (MiB)", activityImages:"Activity screenshots"
};

function fillSettings(settings = {}) {
  for (const id of Object.keys(advanced)) $(id).value = settings[id] || "";
}
$("resetAdvanced").onclick = () => fillSettings();

function draft() {
  const d = {revision:editing?.revision || "", connections:{}};
  for (const field of ["name","id","video","input","camera","history"]) d[field] = $(field).value.trim();
  d.settings = {};
  if ($("archive").value) d.settings.archive = true;
  d.connections.sshHost = $("sshHost").value.trim();
  d.clearSSH = $("clearSSH").checked;
  for (const id of Object.keys(advanced)) {
    const field = $(id);
    const value = field.value.trim();
    if (value) d.settings[id] = field.type === "number" ? Number(value) : value;
  }
  if (hasJet(d)) {
    d.connections.jetkvm = $("jetkvm").value.trim();
    d.connections.jetToken = $("jetToken").value;
    d.clearJetToken = $("clearJetToken").checked;
  }
  if (d.input === "http") {
    d.connections.input = $("inputAddress").value.trim();
    d.connections.inputToken = $("inputToken").value;
    d.clearInputToken = $("clearInputToken").checked;
  }
  for (const field of ["video","camera"]) {
    if (sourceInfo[d[field]]) d.connections[field] = $(field+"Address").value.trim();
  }
  return d;
}

function setStep(n) {
  step = n;
  $("error").textContent = "";
  $("result").hidden = true;
  const m = draft();
  if (n === 1) connectionFields(m);
  if (n === 2) {
    $("reviewName").textContent = m.name;
    $("summary").textContent = sources(m) + "\nHistory · " + $("history").selectedOptions[0].textContent +
      Object.entries(m.settings).map(([id,value]) => "\n" + (id==="archive" ? "Event storage · Disk" : advanced[id] + " · " + value)).join("") +
      "\nMCP · " + location.origin + "/machines/" + m.id + "/mcp";
  }
  fieldsets.forEach((id, i) => {
    $(id).disabled = $(id).hidden = i !== n;
    $("steps").children[i].removeAttribute("aria-current");
    if (i === n) $("steps").children[i].setAttribute("aria-current","step");
  });
  $("back").hidden = n === 0;
  $("next").textContent = n === 2 ? editing ? "Save changes" : "Add machine" : "Continue";
  $(fieldsets[n]).querySelector("input:enabled:not([readonly]),select,button")?.focus();
}

let customID = false;
function openWizard(machine, showSettings = false) {
  editing = machine;
  $("editHint").textContent = machine?.repair ? "Connection details are missing or invalid. Re-enter addresses and credentials to repair this machine." : "Leave saved fields blank to keep them. Changing a controller address clears its saved token.";
  customID = !!machine;
  $("overview").hidden = $("copy").hidden = true;
  $("wizard").reset();
  $("advanced").open = showSettings || !!machine?.settings;
  fillSettings(machine?.settings);
  $("archive").value = machine?.settings?.archive ? "disk" : "";
  $("clearSSH").parentElement.hidden = !machine?.sshConfigured;
  $("sshHost").disabled = false;
  $("sshHost").placeholder = machine?.sshConfigured ? "Saved · leave blank to keep" : "desktop.local";
  $("wizard").hidden = false;
  $("title").textContent = machine ? "Edit machine" : !tiles.size ? "Set up your first machine" : "Add a machine";
  $("remove").hidden = $("editHint").hidden = $("restart").hidden = !machine;
  $("id").readOnly = !!machine;
  $("jetToken").disabled = $("inputToken").disabled = false;
  if (machine) {
    if (machine.history && !Array.from($("history").options).some(o => o.value === machine.history)) {
      $("history").add(new Option(machine.history,machine.history));
    }
    for (const field of ["id","name","video","input","camera","history"]) $(field).value = machine[field] || "";
  }
  pointerHint();
  setStep(0);
}

function closeWizard() {
  checking?.abort();
  $("wizard").reset();
  $("wizard").hidden = true;
  $("overview").hidden = false;
  $("add").focus();
  refresh();
}

function pointerHint() {
  $("pointerHint").hidden = $("input").value !== "jetkvm" || $("video").value === "jetkvm";
}

function busy() {
  for (const id of ["next","back","remove"]) $(id).disabled = saving || !!checking;
  $("test").disabled = $("cancel").disabled = saving;
  $("test").textContent = checking ? "Stop test" : "Test connections";
}

async function save(remove) {
  if (saving || checking) return;
  if (!remove && editing?.settings?.archive) {
    const d = draft();
    const changed = !d.settings.archive || d.clearSSH || ["video","input","camera"].some(k => d[k] !== editing[k]) ||
      ["video","input","camera","jetkvm","sshHost"].some(k => d.connections[k]);
    if (changed && !confirm("Disabling storage or changing the machine’s addresses deletes its previous event archive. Continue?")) return;
  }
  saving = true;
  busy();
  $("error").textContent = "";
  try {
    await request(editing ? "/" + editing.id : "", remove ? "DELETE" : editing ? "PUT" : "POST", remove ? undefined : draft(), editing?.revision);
    $("search").value = "";
    closeWizard();
  } catch (e) { $("error").textContent = e.message; }
  finally { saving = false; busy(); }
}

$("wizard").onsubmit = e => {
  e.preventDefault();
  if (step === 0 && ["video","camera","input"].every(id => $(id).value === "none")) {
    $("error").textContent = "Choose at least one video, input or camera source.";
    return;
  }
  if (step < 2) setStep(step+1);
  else save(false);
};
$("test").onclick = async () => {
  if (checking) { checking.abort(); return; }
  checking = new AbortController();
  busy();
  const result = $("result");
  result.hidden = false;
  result.className = "";
  result.textContent = "Connecting… This can take up to 30 seconds.";
  try {
    const d = await request("/test","POST",draft(),null,checking.signal);
    const rows = [];
    if (d.jetkvm !== "disabled") rows.push("JetKVM · " + d.jetkvm);
    for (const [name, feed] of [["Video",d.video],["Panel",d.camera]]) {
      if (feed) rows.push(name + " · " + feed.state.replaceAll("_"," ") + (feed.width ? " · " + feed.width + " × " + feed.height : ""));
    }
    if (d.input === "http") rows.push("HTTP input · " + d.inputStatus + ". No commands were sent.");
    rows.push(...(d.hints || []));
    result.textContent = rows.join("\n");
    result.className = d.ok ? "good" : "warn";
  } catch (e) {
    result.textContent = e.name === "AbortError" ? "Test stopped." : e.message;
    result.className = "warn";
  } finally { checking = null; busy(); }
};
$("remove").onclick = () => {
  if (confirm("Remove " + editing.name + " and its saved connections and event archive? Active clients will disconnect.")) save(true);
};
$("name").oninput = () => {
  if (!customID) $("id").value = $("name").value.normalize("NFKD").toLowerCase().replace(/[\u0300-\u036f]/g,"")
    .replace(/[^a-z0-9]+/g,"-").slice(0,48).replace(/^-|-$/g,"");
};
$("id").oninput = () => customID = true;
$("video").onchange = () => { $("videoAddress").value = ""; pointerHint(); };
$("camera").onchange = () => $("cameraAddress").value = "";
$("input").onchange = pointerHint;
$("clearSSH").onchange = e => $("sshHost").disabled = e.target.checked;
$("clearJetToken").onchange = e => $("jetToken").disabled = e.target.checked;
$("clearInputToken").onchange = e => $("inputToken").disabled = e.target.checked;
$("cancel").onclick = closeWizard;
$("back").onclick = () => setStep(step-1);
$("add").onclick = () => openWizard(null);
$("search").oninput = filter;
$("dismiss").onclick = () => $("copy").hidden = true;
document.addEventListener("visibilitychange",refresh);
setInterval(refresh,5000);
refresh();
