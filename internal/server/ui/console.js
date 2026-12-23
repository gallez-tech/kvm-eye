// The reservation token lives only in this page. Other clients can inspect
// ownership and the expiration time without learning it.
(() => {
  let generation = 0, role = "viewer", stopped = false, approvalID = "";
  $("fullscreen").onclick = async () => {
    try { if (document.fullscreenElement) await document.exitFullscreen(); else await document.documentElement.requestFullscreen(); }
    catch (e) { toast(e.message,true); }
  };
  document.addEventListener("fullscreenchange",()=> $("fullscreen").textContent=document.fullscreenElement?"Exit fullscreen":"Fullscreen");
  async function safety(action) {
    try { await api("api/safety",{json:{action,id:approvalID}}); await refreshControl(); }
    catch(e){toast(e.message,true);}
  }
  $("safety").onclick=()=>safety(stopped?"resume":"stop");
  $("approve").onclick=()=>safety("approve");
  $("deny").onclick=()=>safety("deny");
  function access(a){
    role=a.role; stopped=a.stopped;
    $("jetOptions").hidden=role!=="admin" || lastStatus?.videoSource!=="jetkvm";
    if(stopped || role!=="admin") jetRequest?.abort();
    $("safety").hidden=role!=="admin";
    $("safety").textContent=stopped?"Resume input":"Stop all input";
    $("access").textContent=a.name+" · "+role+(stopped?" · Input stopped":"");
    if(role!=="admin") $("machineSettings").hidden=true;
    if(stopped && capturing) setCapture(false);
    $("watchBoot").hidden=role==="viewer";
    const p=a.pending;
    if (approvalID && !p.id && role==="operator") toast("Power request cleared, denied or expired.");
    approvalID=p.id;
    $("approve").hidden=$("deny").hidden=role!=="admin";
    $("approval").hidden=!p.id;
    $("request").textContent=p.id?p.user+" requests "+p.action+" · "+(p.approved?"approved once":"awaiting approval"):"";
    $("approve").disabled=!!p.approved;
  }
  function showControl(s) {
    const blocked = stopped || role==="viewer" || (s.held && !s.yours);
    if (!s.yours) controlToken = "";
    $("controlState").className = "chip " + (blocked ? "warn" : s.yours ? "ok" : "");
    $("controlState").textContent = stopped ? "Input stopped" : role==="viewer" ? "View only" : s.yours ? "This tab" : blocked ? (s.by === "mcp" ? "MCP session" : "Another browser") : "Shared";
    $("controlDetail").textContent = [
      s.held && "Until " + new Date(s.expires_at).toLocaleTimeString(),
      s.busy && "Operation in progress",
      blocked && "View only"
    ].filter(Boolean).join(" · ");
    $("reserveControl").hidden = blocked;
    $("reserveControl").disabled = !!(s.busy && !s.held);
    $("reserveControl").textContent = s.yours ? "Renew" : "Reserve";
    $("releaseControl").hidden = !s.yours;
    $("takeControl").hidden = stopped || role!=="admin" || (!blocked && !(s.busy && !s.held));
    if (blocked && capturing) setCapture(false);
    const editable = [
      $("verifyControls"),
      ...["captureBtn", "atxRow"].map(id => $(id).closest(".panel"))
    ];
    for (const el of editable) {
      el.inert = blocked;
      el.setAttribute("aria-disabled", String(blocked));
    }
    for (const el of [$("displayMode"),$("detectBtn").closest(".row"),$("wakeBtn"),$("wolBtn"),
      ...["mediaInfo","usbApply","rpcBtn"].map(id=>$(id).closest(".panel"))]) {
      el.inert = blocked || role!=="admin";
      el.setAttribute("aria-disabled",String(el.inert));
    }
    $("hdmiView").inert = blocked;
    $("camView").inert = blocked;
  }
  async function refreshControl() {
    const id = generation;
    try {
      const [s,a] = await Promise.all([api("api/control"),api("api/access")]);
      if(generation===id) access(a);
      if (generation === id) showControl(s);
    } catch (e) { $("controlState").textContent = e.message; }
  }
  async function changeControl(release, takeover) {
    if (takeover && !confirm("Take control and cancel the current operation? Input already delivered cannot be undone.")) return;
    if (capturing) { setCapture(false); await keyQueue; }
    generation++;
    try {
      const opts = release ? {method:"DELETE"} : {json:{ttl:Number($("controlTTL").value), takeover}};
      const s = await api("api/control", opts);
      controlToken = s.token || "";
      showControl(s);
    } catch (e) { toast(e.message, true); }
    finally { generation++; refreshControl(); }
  }
  $("reserveControl").onclick = () => changeControl(false, false);
  $("takeControl").onclick = () => changeControl(false, true);
  $("releaseControl").onclick = () => changeControl(true, false);
  refreshControl();
  setInterval(() => { if (!document.hidden) refreshControl(); }, 2000);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) refreshControl(); });

  const image = $("inspectImage"), view = $("inspectView"), overlay = $("inspectOverlay");
  const regionIDs = ["regionX","regionY","regionW","regionH"];
  const targetIDs = ["clickX","clickY"];
  let drag, source, check, snapshotID = 0;
  function numbers(ids) {
    const fields = ids.map($);
    if (fields.every(f => !f.value)) return null;
    if (fields.some(f => !f.value || !f.checkValidity() || !Number.isInteger(f.valueAsNumber))) {
      throw new Error("Complete all coordinates with whole pixel values.");
    }
    return fields.map(f => f.valueAsNumber);
  }
  function setFields(ids, values = []) {
    ids.forEach((id, i) => { $(id).value = values[i] ?? ""; });
    draw();
  }
  function draw() {
    overlay.replaceChildren();
    if (!image.naturalWidth) return;
    overlay.setAttribute("viewBox", `0 0 ${image.naturalWidth} ${image.naturalHeight}`);
    function shape(tag, attrs) {
      const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
      for (const [k,v] of Object.entries(attrs)) el.setAttribute(k, v);
      el.setAttribute("vector-effect", "non-scaling-stroke");
      el.setAttribute("stroke-width", "2");
      overlay.append(el);
    }
    try {
      const r = numbers(regionIDs);
      if (r) shape("rect", {x:r[0], y:r[1], width:r[2], height:r[3], fill:"#58bfff24", stroke:"#58bfff"});
      const p = numbers(targetIDs);
      if (p && source === "hdmi") shape("circle", {cx:p[0], cy:p[1], r:Math.max(4,image.naturalWidth/90), fill:"#e3930028", stroke:"#ffac32"});
    } catch { /* Still editing the coordinates. */ }
  }
  [...regionIDs, ...targetIDs].forEach(id => $(id).oninput = draw);
  $("regionReset").onclick = () => setFields(regionIDs);
  function point(e) {
    const p = imgPoint(image, e);
    if (!p) return null;
    return [Math.min(image.naturalWidth - 1, Math.floor(p.x)), Math.min(image.naturalHeight - 1, Math.floor(p.y))];
  }
  view.onpointerdown = e => {
    if (check || !source || !e.isPrimary || e.button !== 0) return;
    drag = point(e);
    if (drag) view.setPointerCapture(e.pointerId);
  };
  view.onpointermove = e => {
    if (!drag || !e.isPrimary) return;
    const p = point(e);
    if (!p) return;
    const dx = Math.abs(p[0]-drag[0]), dy = Math.abs(p[1]-drag[1]);
    if (dx+dy >= 4) setFields(regionIDs, [Math.min(p[0],drag[0]), Math.min(p[1],drag[1]), dx+1, dy+1]);
  };
  view.onpointerup = e => {
    if (!drag || !e.isPrimary) return;
    const p = point(e);
    if (p && Math.abs(p[0]-drag[0])+Math.abs(p[1]-drag[1]) < 4 && source === "hdmi" && lastStatus?.capabilities.pointer) {
      setFields(targetIDs, p);
    }
    drag = null;
  };
  view.onpointercancel = () => { drag = null; };

  async function snapshot() {
    const id = ++snapshotID;
    $("inspectMessage").textContent = "Loading snapshot…";
    $("inspectRefresh").disabled = true;
    try {
      const r = await fetch(mediaURL("snap/display.jpg"), {cache:"no-store"});
      if (!r.ok) throw new Error("No live snapshot");
      const next = r.headers.get("X-Display-Source");
      const blob = await r.blob();
      if (id !== snapshotID) return;
      const url = URL.createObjectURL(blob);
      try {
        image.src = url;
        await image.decode();
      } finally { URL.revokeObjectURL(url); }
      if (id !== snapshotID) return;
      if (source !== next) { setFields(regionIDs); setFields(targetIDs); }
      source = next;
      $("inspectSource").textContent = `${labels[source]} · ${image.naturalWidth}×${image.naturalHeight} · ${new Date().toLocaleTimeString()}`;
      $("inspectMessage").textContent = "";
      draw();
    } catch (e) {
      if (id !== snapshotID) return;
      source = "";
      image.removeAttribute("src");
      overlay.replaceChildren();
      $("inspectSource").textContent = "";
      $("inspectMessage").textContent = e.message;
    } finally { if (id === snapshotID) $("inspectRefresh").disabled = false; }
  }
  $("inspectRefresh").onclick = snapshot;
  $("inspect").ontoggle = () => {
    if ($("inspect").open) { snapshot(); return; }
    ++snapshotID;
    image.removeAttribute("src");
    overlay.replaceChildren();
    $("inspectResult").textContent = "";
    $("inspectResult").hidden = true;
  };

  async function run(kind) {
    if (check) return;
    const status = $("inspectStatus"), output = $("inspectResult");
    const action = kind === "press" || kind === "click";
    const text = $("targetText").value.trim();
    const opts = {};
    let path;
    output.hidden = true;
    output.textContent = "";
    status.className = "muted";
    try {
      const region = numbers(regionIDs);
      if (region) opts.region = {x:region[0], y:region[1], width:region[2], height:region[3]};
      if (kind !== "read" && kind !== "find") {
        const times = numbers(["inspectTimeout", "inspectStable"]);
        if (!times) throw new Error("Enter a timeout and stability interval.");
        [opts.timeout, opts.stable_for_ms] = times;
      }
      if (kind === "find" || kind === "text") {
        if (!text) throw new Error("Enter text to look for.");
        opts.text = text;
      }
      if (action) {
        if (text) opts.until_text = text;
        if (kind === "press") {
          opts.keys = $("verifyKeys").value.trim();
          if (!opts.keys) throw new Error("Enter the keys to send.");
        } else {
          const p = numbers(targetIDs);
          if (!p || source !== "hdmi") throw new Error("Select a target on a KVM video snapshot first.");
          [opts.x,opts.y] = p;
        }
        path = "api/input/" + kind + "_and_wait";
      } else if (kind === "change" || kind === "text") {
        path = "api/display/wait/" + (kind === "change" && region ? "region" : kind);
      } else {
        path = "api/display/" + kind;
      }
      check = new AbortController();
      $("inspectFields").disabled = true;
      $("stopCheck").hidden = false;
      status.textContent = action ? "Sending once and waiting for confirmation…" : "Checking live display…";
      const result = await api(path, {json:opts, signal:check.signal});
      const frame = result.frame || result;
      status.textContent = (action ? "Input verified" : result.found === false ? "No match" : "Complete") +
        ` · ${labels[frame.source]} · frame ${frame.id}`;
      status.className = result.found === false ? "warn" : "ok";
      if ($("inspect").open) {
        if (kind === "read") output.textContent = result.text || "No text detected";
        else if (result.matches?.length) output.textContent = result.matches.map(m =>
          `${m.text} · ${m.x},${m.y} · ${m.width}×${m.height} · confidence ${Math.round(m.confidence)}%`).join("\n");
        else if (frame.change !== undefined && result.found !== false) output.textContent = `${(frame.change*100).toFixed(1)}% of sampled patches changed`;
        output.hidden = !output.textContent;
        if (action || kind === "change" || kind === "text") snapshot();
      }
    } catch (e) {
      status.className = "bad";
      status.textContent = e.name === "AbortError" ? (action ? "Stopped waiting. Input may have been sent." : "Stopped waiting.") : e.message;
    } finally {
      check = null;
      $("inspectFields").disabled = false;
      $("stopCheck").hidden = true;
    }
  }
  document.querySelectorAll("[data-check]").forEach(b => b.onclick = () => run(b.dataset.check));
  $("stopCheck").onclick = () => check?.abort();

  async function diagnose() {
    const list = $("diagnosticFeeds"), status = $("diagnosticStatus");
    $("diagnose").disabled = true;
    list.replaceChildren();
    status.className = "muted";
    status.textContent = "Checking connections…";
    function line(parts) {
      const div = document.createElement("div");
      div.textContent = parts.filter(Boolean).join(" · ");
      list.append(div);
    }
    try {
      const d = await api("api/diagnostics");
      status.className = d.ok ? "ok" : "warn";
      status.textContent = d.ok ? "Checks passed" : "Check the connection";
      for (const [label, f] of [["KVM video",d.video], ["Webcam",d.camera]]) {
        if (!f) continue;
        const link = f.link;
        line([label, f.kind, f.state, f.width && `${f.width}×${f.height}`, f.age_ms != null && `${f.age_ms} ms old`,
          f.frames && `${f.frames} frames`, f.reconnects && `${f.reconnects} retries`, f.codec, f.interface,
          f.custom_ice && "Custom ICE", link?.pair, link?.relayed && "Relayed",
          link?.rtt_ms && `${Math.round(link.rtt_ms)} ms RTT`, link?.loss_rate != null && `${(link.loss_rate*100).toFixed(1)}% loss`]);
      }
      line(["JetKVM " + d.jetkvm, "Input " + d.input, d.inputStatus, d.pointer && "Pointer enabled", d.history && "History enabled"]);
      line([d.vision ? "OpenCV available" : "Portable build", d.ffmpeg ? "FFmpeg available" : "FFmpeg unavailable",
        d.ocr.available ? "OCR " + d.ocr.language : d.ocr.reason || "OCR unavailable"]);
      for (const hint of d.hints || []) line([hint]);
    } catch (e) { status.className = "bad"; status.textContent = e.message; }
    finally { $("diagnose").disabled = false; }
  }
  $("diagnose").onclick = diagnose;
  $("diagnostics").ontoggle = () => { if ($("diagnostics").open) diagnose(); };
})();
