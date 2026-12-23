(() => {
  const img = $("hdmiImg"), button = $("jetToggle");
  document.addEventListener("visibilitychange", () => { if (document.hidden) jetRequest?.abort(); });
  window.addEventListener("pagehide", () => jetRequest?.abort());
  $("jetCheck").onclick = async () => {
    const output = $("jetFeatures");
    $("jetCheck").disabled = true;
    output.textContent = "Reading device features…";
    const features = [];
    for (const [method,format] of [
      ["getSupportedVideoCodecs",v=>"Codecs "+v.join(", ")],
      ["getVideoSleepMode",v=>"Video sleep "+(!v.supported?"unsupported":v.enabled?"on":"off")],
      ["getDCPowerState",v=>"DC output "+(v.isOn?"on":"off")+" ("+v.voltage+" V, "+v.power+" W)"],
      ["getVNCState",v=>"VNC "+(v.enabled?"on, "+(v.viewers?.length||0)+" viewers":"off")]
    ]) {
      try { features.push(format(await rpc(method))); } catch { /* Optional firmware APIs. */ }
    }
    output.textContent = features.join(" · ") || "No feature data available. Check firmware, API permissions and control reservation.";
    $("jetCheck").disabled = false;
  };
  button.onclick = async () => {
    if (jetRequest) return jetRequest.abort();
    if (retired || !confirm("Start WebRTC? This may disconnect another JetKVM viewer. Starting or ending the stream can interrupt typing and release held keys.")) return;
    const session = $("jetSession").value;
    $("jetSession").value = "";
    jetRequest = new AbortController();
    button.textContent = "Stop live view";
    $("frameRate").disabled = true;
    img.removeAttribute("src");
    img.dataset.live = "false";
    $("hdmiMsg").textContent = "Connecting to JetKVM…";
    $("hdmiStats").textContent = "";
    try {
      const result = await fetch("api/jet/live", {
        method:"POST", headers:{"Content-Type":"application/json","X-KVM-Revision":revision || "","X-KVM-Control":controlToken},
        body:JSON.stringify({session,confirm:true}), signal:jetRequest.signal
      });
      if (result.status === 412) retire();
      if (!result.ok) {
        const message = (result.headers.get("Content-Type")||"").includes("json") ?
          (await result.json()).error : await result.text();
        throw new Error(message || result.statusText);
      }
      const reader = result.body.pipeThrough(new TextDecoderStream()).getReader();
      let pending = "";
      while (!retired) {
        const {value,done} = await reader.read();
        if (done) throw new Error("WebRTC ended. Returning to snapshots.");
        pending += value;
        const end = pending.lastIndexOf("\n");
        if (end < 0) continue;
        const frame = JSON.parse(pending.slice(pending.lastIndexOf("\n",end-1)+1,end));
        pending = pending.slice(end+1);
        if (frame.error) throw new Error(frame.error);
        img.src = "data:image/jpeg;base64," + frame;
        img.dataset.live = "true";
        $("hdmiStats").textContent = "WebRTC · H.264 · up to 24 FPS";
      }
    } catch (e) {
      if (!jetRequest.signal.aborted) toast(e.message,true);
    } finally {
      jetRequest.abort();
      jetRequest = null;
      img.dataset.live = "false";
      button.textContent = "Start live view";
      $("frameRate").disabled = false;
      restartHDMI?.();
    }
  };

  const asset = file => new URL("ocr/"+file,location.href).href;
  $("browserRead").onclick = async () => {
    const output = $("browserText");
    output.hidden = false;
    $("browserRead").disabled = true;
    let worker;
    try {
      if (!img.naturalWidth || img.dataset.live !== "true") throw new Error("Wait for a live frame.");
      const frame = document.createElement("canvas");
      frame.width = img.naturalWidth;
      frame.height = img.naturalHeight;
      frame.getContext("2d").drawImage(img,0,0);
      output.textContent = "Reading this frame in your browser…";
      if (!window.Tesseract) await new Promise((resolve,reject) => {
        const script = document.createElement("script");
        script.src = asset("tesseract.min.js");
        script.onload = resolve;
        script.onerror = () => reject(new Error("Run contrib/install-browser-ocr.sh as the kvm-eye service user to enable offline browser OCR."));
        document.head.append(script);
      });
      worker = await Tesseract.createWorker("eng",1,{
        workerPath:asset("worker.min.js"),corePath:asset("tesseract-core-lstm.wasm.js"),
        langPath:asset(""),workerBlobURL:false,cacheMethod:"none"
      });
      const {data} = await worker.recognize(frame);
      output.textContent = data.text.trim() || "No English text recognized.";
    } catch(e) { output.textContent = e.message || String(e); }
    finally { $("browserRead").disabled = false; await worker?.terminate(); }
  };
})();
