# kvm-eye

Manage several computers from one Web console or connect an AI agent to a specific machine over MCP. Use a [JetKVM](https://jetkvm.com), combine independent video and input devices, or watch a video feed without sending input. **A webcam is optional and off by default.**

## Quick start

You can [watch a reboot](#watch-a-reboot), [set up roles](#access-and-alerts-v060) or [enable browser OCR and experimental WebRTC](#live-jetkvm-video-and-browser-ocr-v070).

On Linux x86-64 or ARM64, install the latest portable binary and start the dashboard.

```sh
curl -fsSL https://raw.githubusercontent.com/gallez-tech/kvm-eye/main/install.sh | sh
"$HOME/.local/bin/kvm-eye" serve
```

Open [127.0.0.1:8090](http://127.0.0.1:8090/) on the same computer. On first run, give the machine a name, choose video and input, and enter the connection details. Select **Test connections**, then **Add machine**. Open its console or use **Copy MCP** to connect an agent. The [install guide](#install) covers pinned versions, manual verification, OpenCV, Docker and source builds.

For a JetKVM desktop, leave **Panel camera** off and use the [device API token](#configure-jetkvm). If a laptop shows its boot menu only on the built-in panel, add a USB camera or a VDO.Ninja viewer link. The vision build can straighten that picture and compare it with HDMI.

## Features

- **Web UI** with live machine previews, HDMI streams, a straightened panel view, webcam with the
  detection drawn over it, comparison verdict, keyboard capture, text and key
  combinations, clicks on the HDMI picture, power (ATX) and Wake-on-LAN,
  virtual media (upload, mount as CD or disk, unmount), USB functions, and a
  console for any JetKVM method.
- **MCP server** for AI agents over Streamable HTTP or stdio, with local
  tools plus available tools of the JetKVM MCP server, relayed as `kvm_*`.
- **Screen detection**: YOLO (Ultralytics YOLO11 / v8 ONNX, COCO classes
  `laptop` and `tv`) through the OpenCV dnn module, then OpenCV contours,
  brightness and colour thresholds and bezel holes inside the YOLO box, with
  checks on aspect, angles and fill. When the HDMI picture is on the screen,
  ORB feature matching against the HDMI capture gives exact corners. Corners
  can also be set by hand.
- **Comparison**: multi-scale correlation of grey levels and edge maps
  between the HDMI capture and the straightened webcam view: `same`,
  `similar` or `different`, with a plain-language summary.
- **Screen automation** reads text with local OCR, finds matching words in
  display pixels and waits for changes in a region. A verified keypress or
  click sends input once and checks a fresh picture for the expected result.
- **Shared control** lets one browser or MCP session reserve the controls
  while other clients keep watching. The live activity feed shows operations,
  timing and success. Arguments, results and error messages stay out of the
  feed. Activity screenshots are opt-in.
- **Connection diagnostics** report stream age, retries, WebRTC quality and
  available features without sending input or exposing viewer links.
- **Webcam** capture in pure Go (V4L2 through
  [go4vl](https://github.com/vladimirvivien/go4vl), MJPEG passthrough).

## Requirements

- Linux. Local cameras must deliver MJPEG (tested with a Logitech C922).
  HTTP video and VDO.Ninja can run without any local camera.
- For JetKVM, use firmware 0.5.13 or later (HTTP API). Independent video,
  input and webcam sources also work without JetKVM.
- Building from source needs Go 1.27.4+. For vision, add a C++17 compiler
  and OpenCV 5 (Arch Linux `pacman -S opencv`) or use `-tags opencv4` with
  OpenCV 4.6. Setting `CGO_ENABLED=0` builds the portable version.
- VDO.Ninja and JetKVM live view require FFmpeg. Host OCR requires Tesseract with the
  chosen language data. Both are optional and work with all release builds.

HTTP image uploads default to a 16 GiB limit. Set `-max-upload-bytes` to change it. Local file paths bypass this staging limit. Only one upload runs at a time.

## Install

### Linux installer

The [installer](install.sh) detects amd64 or arm64, reads the release manifest, downloads the selected archive over HTTPS and checks its SHA-256 digest. It runs `kvm-eye version` before replacing the executable. It needs `sh`, `curl`, `tar`, `awk` and the usual Linux core utilities including `sha256sum`. It installs to `~/.local/bin` without sudo and leaves shell startup files, configuration and running processes alone.

```sh
curl -fsSL https://raw.githubusercontent.com/gallez-tech/kvm-eye/main/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
kvm-eye version
kvm-eye serve
```

To inspect the script before running it and pin both the script and the binary to this release, use the following commands.

```sh
curl -fsSLo install.sh https://raw.githubusercontent.com/gallez-tech/kvm-eye/v0.7.0/install.sh
less install.sh
sh install.sh --version v0.7.0 --dir "$HOME/.local/bin"
```

Pass `--vision` for local screen detection, correction and comparison. Install matching shared libraries first. The default portable build handles JetKVM, independent video, VDO.Ninja, raw camera frames, OCR, MCP and the dashboard without OpenCV.

```sh
curl -fsSL https://raw.githubusercontent.com/gallez-tech/kvm-eye/main/install.sh | sh -s -- --vision
```

| Linux archive suffix | Runtime requirements |
|---|---|
| `amd64_nocv`, `arm64_nocv` | Static Linux binary. No OpenCV required. |
| `amd64_vision` | Matching Arch Linux OpenCV 5 shared libraries |
| `arm64_vision` | Ubuntu 24.04 with OpenCV 4.6 shared libraries |

For VDO.Ninja, install `ffmpeg`. For OCR, install Tesseract and the desired language packs. They are optional with either build.

```sh
# Debian or Ubuntu
sudo apt install ffmpeg tesseract-ocr tesseract-ocr-eng

# Arch Linux
sudo pacman -S --needed ffmpeg tesseract tesseract-data-eng
```

To upgrade, rerun the installer with the same build option and restart kvm-eye. Use `--version` for a specific stable version. To uninstall, stop the process and remove `~/.local/bin/kvm-eye`. Keep the [configuration and credentials](#machine-dashboard) if you plan to reinstall.

### Manual installation

Download a matching archive and `checksums.txt` from the same [GitHub release](https://github.com/gallez-tech/kvm-eye/releases). This example installs the portable x86-64 binary. For 64-bit ARM, replace `amd64` with `arm64`.

```sh
(
  set -eu
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  cd "$tmp"
  base=https://github.com/gallez-tech/kvm-eye/releases/download/v0.7.0
  archive=kvm-eye_0.7.0_linux_amd64_nocv.tar.gz
  curl -fsSLO "$base/$archive"
  curl -fsSLO "$base/checksums.txt"
  sha256sum --check --ignore-missing checksums.txt
  tar -xzf "$archive" kvm-eye
  install -Dm755 kvm-eye "$HOME/.local/bin/kvm-eye"
)
"$HOME/.local/bin/kvm-eye" version
```

The checksum verifies the download against the release manifest. Both files come from GitHub.

### Install with Go

With Go 1.27.4 or newer on Linux, choose one of the following commands. Each installs the same `kvm-eye` executable name.

```sh
# Portable build for a desktop or server, including OCR and raw video
CGO_ENABLED=0 go install github.com/gallez-tech/kvm-eye/cmd/kvm-eye@latest

# Vision build with OpenCV 5 and a C++17 compiler
go install github.com/gallez-tech/kvm-eye/cmd/kvm-eye@latest

# Vision build with OpenCV 4.6 and a C++17 compiler
go install -tags opencv4 github.com/gallez-tech/kvm-eye/cmd/kvm-eye@latest
```

Replace `@latest` with `@v0.7.0` to pin this release. Go installs commands in
`GOBIN`, normally `$(go env GOPATH)/bin` when `GOBIN` is unset. Add that
directory to your `PATH` and run `kvm-eye version` to check the version and
vision support. VDO.Ninja and OCR still need their optional runtime tools.

### Build a local checkout

```sh
make            # bin/kvm-eye
make model      # optional, for detecting a panel in a webcam picture
sudo make install
```

To build against OpenCV 4 on Debian 12 or Ubuntu 24.04, install
`libopencv-calib3d-dev libopencv-dnn-dev libopencv-imgcodecs-dev` and run
`go build -tags opencv4 -o bin/kvm-eye ./cmd/kvm-eye`.

### Configure JetKVM

In the JetKVM web UI, open **Settings > Access > Agents and
API**, turn on access, then **Create API token**. The Control role is enough
for screenshots, keyboard, mouse, power and mounting an image by URL. Uploads
to the JetKVM storage and changes of the USB functions need the Admin role.
Paste the token in the setup wizard. For single-machine commands using
`-jetkvm`, store the token in a private file.

```sh
install -d -m 700 ~/.config/kvm-eye
(umask 077; cat > ~/.config/kvm-eye/jetkvm.token)  # paste the token, then press Ctrl+D
chmod 600 ~/.config/kvm-eye/jetkvm.token
```

For V4L2, the user that runs kvm-eye needs access to the camera (group `video`).

### Docker

The included image runs as UID 65532 and bundles OpenCV 4, FFmpeg and English OCR data. The dashboard listens on the container network and needs an authentication token. This example creates a private volume once, prints a first-login URL, and publishes the port only on the host's loopback interface.

```sh
docker build -t kvm-eye:local .
docker run --rm -v kvm-eye-data:/data --entrypoint sh kvm-eye:local -ec '
  umask 077
  if [ ! -s /data/web.token ]; then head -c 32 /dev/urandom | od -An -tx1 | tr -d " \n" > /data/web.token; fi
  printf "http://127.0.0.1:8090/?token=%s\n" "$(cat /data/web.token)"'
docker run --rm -p 127.0.0.1:8090:8090 -v kvm-eye-data:/data \
  kvm-eye:local serve -auth-file /data/web.token
```

Keep the printed URL private. The volume persists the token, machine inventory, connection files and calibration. For a local camera, add `--device /dev/video0 --group-add "$(stat -c %g /dev/video0)"` before the image name on the final command.

### systemd

The [example unit](contrib/kvm-eye.service) runs the dashboard on loopback as user `kvm-eye`. Create the service account if needed, put the executable in `/usr/local/bin`, and install the unit from a checkout or extracted archive.

```sh
id kvm-eye >/dev/null 2>&1 || sudo useradd --system --home-dir /var/lib/kvm-eye --shell /usr/sbin/nologin kvm-eye
sudo install -m755 "$HOME/.local/bin/kvm-eye" /usr/local/bin/kvm-eye
sudo install -m644 contrib/kvm-eye.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now kvm-eye
```

The service keeps machine settings in `/var/lib/kvm-eye`. Add the `video` supplementary group for USB capture if required. To upgrade a system service, replace `/usr/local/bin/kvm-eye` and restart the service.

## Machine dashboard

Run `kvm-eye serve` with no device options. Each saved machine has a stable ID and its own console, MCP sessions, control reservation, display history, activity log and camera calibration. The dashboard fetches small previews while it is visible. Open **All machines** to switch computers. Opening a second tab leaves the first tab bound to its original machine.

| Example | KVM video | Input | Panel camera |
|---|---|---|---|
| Desktop | JetKVM | JetKVM | Off |
| Laptop | JetKVM | JetKVM | VDO.Ninja |
| Server | USB capture | HTTP controller | Off |
| Lab | VDO.Ninja | HTTP controller | Off |
| Monitor | HTTP JPEG or MJPEG | None | Off |

1. Select **Add machine**. Choose a name and a permanent ID such as `desktop`. The ID appears in the console and MCP URLs.
2. Select video, input, an optional camera and optional in-memory screen history. Use **None** for input to disable the machine's control and JetKVM administration endpoints.
3. Enter the addresses and credentials. Use the same JetKVM address for its video and input. For VDO.Ninja use a viewer URL or stream ID. For USB use `/dev/videoN` or a stable `/dev/v4l/by-id/` or `/dev/v4l/by-path/` device.
4. **Test connections** checks selected feeds, JetKVM access and HTTP controller reachability without sending keys, clicks or power commands. An HTTP `OPTIONS` response cannot confirm that a particular input will be accepted. Saving an offline machine is allowed.
5. Select **Add machine**. Use **Open console**, **Copy MCP** or **Edit** on its preview. Saving without changes or changing only the name or upload cap keeps the console running. Other saves take effect immediately and retire that machine's open sessions, reservations and in-memory recordings. Reopen its console and reconnect MCP clients. Other machines keep running.

**Machine settings.** Open **Edit** on a machine card or **Settings** inside its console. Under **Advanced settings**, choose USB resolution, capture FPS, VDO.Ninja network interface, Tesseract languages (such as `eng+fra` or `none`), YOLO confidence, activity screenshots and the upload limit in MiB. Select **Continue** to review connections and **Save changes** to apply the settings immediately. The same saved options apply to CLI commands using `-machine`.

Blank values inherit server defaults. **Use server defaults** clears advanced overrides without erasing connections or changing screen history. The server upload limit always applies. Listening address, authentication, executable and file paths, and logging stay under the server operator’s control. Before downgrading to v0.4.0, clear advanced overrides on all machines because its reader rejects unknown settings.

**Storage.** The default inventory is `$XDG_CONFIG_HOME/kvm-eye/machines.json`, normally `~/.config/kvm-eye/machines.json`. Set `-config /path/to/machines.json` or `KVM_EYE_CONFIG` to change it. Connection details, including private viewer URLs and tokens, live in separate mode-0600 JSON files under `machines.json.d/`. They are plaintext files protected by OS permissions. Back up the inventory and the adjacent directory together and keep both private. Edits leave blank saved fields unchanged. Changing a controller address drops its previous token. Removing a machine deletes its saved connection file. Calibration is stored separately under the machine ID.

**Access.** The dashboard defaults to loopback and requires `-auth-file` when listening on other addresses. All accounts can see every machine. Use named roles to restrict control and configuration. Use a trusted host and HTTPS for network access. Machine scoping keeps sessions separate and prevents accidental input across tabs. For uploads, select a file in the browser. Managed HTTP and MCP endpoints disable uploading arbitrary paths from the kvm-eye host.

**CLI and existing deployments.** Providing device flags or device environment variables retains the single-machine console at `/` and MCP at `/mcp`. No credentials are imported automatically. An explicit `serve -config FILE` opens the dashboard even when device variables are set. Use `-machine ID` to select one saved machine for a command. Its connection settings replace environment addresses and tokens. A standalone command opens its own connections, so use the running console for an exclusive USB camera or to share an active control reservation.

```sh
kvm-eye serve
# In a separate shell, for a network device
kvm-eye doctor -machine desktop
kvm-eye snapshot -machine desktop display desktop.jpg
kvm-eye read -machine desktop -find 'Boot Menu'
kvm-eye mcp -machine desktop
```

### Live JetKVM video and browser OCR (v0.7.0)

The console uses snapshots by default. On a machine with JetKVM video, an administrator can open **WebRTC · experimental** and **Check device features** to query available codecs, video sleep, DC power and VNC viewer count. Missing or restricted firmware methods are skipped.

**Start live view** can disconnect another JetKVM viewer. Starting and ending the stream can interrupt typing or release keys on the device. Wait for input to finish first. A busy controller or another owner's reservation blocks startup. The host needs FFmpeg and a direct network route to the device. For a password-protected device, use the value of its local web session cookie (`authToken` or `__Secure-authToken` over HTTPS). This is a sensitive credential, separate from a `jk_` API token. Use trusted connections to both services. The field is cleared on submission and kvm-eye does not persist the cookie. Leave it empty for a device without a password.

Go receives H.264 over WebRTC and FFmpeg decodes the video for the current tab at up to 24 FPS. Closing or hiding the tab ends the session. Failure returns to snapshots without taking over again. Other tabs, MCP and boot monitoring continue using the existing sources. Tested against a simulated JetKVM peer. Physical hardware and latency remain unverified.

**Read frame in browser** runs English Tesseract.js on a copy of the current KVM video frame. Install its optional assets once as the user running kvm-eye.

```sh
curl -fsSL https://raw.githubusercontent.com/gallez-tech/kvm-eye/v0.7.0/contrib/install-browser-ocr.sh | sh
```

The installer verifies three pinned npm package hashes and extracts the browser worker, WebAssembly core and English data under `$XDG_DATA_HOME/kvm-eye/ocr` (default `~/.local/share/kvm-eye/ocr`). The browser loads these from kvm-eye on demand. No browser extension, external OCR service or Chromium process is needed. Automatic boot recognition and MCP text tools still use host Tesseract so they work with the tab closed.

### Access and alerts (v0.6.0)

The original single token in `-auth-file` still grants administrator access. For separate browser and MCP credentials, supply a private mode-0600 JSON file instead. Replace all three placeholders with different random tokens of at least 24 characters. Restart after editing the file.

```json
{"accounts":[
  {"name":"owner","role":"admin","token":"REPLACE_ADMIN"},
  {"name":"observer","role":"viewer","token":"REPLACE_VIEWER"},
  {"name":"automation","role":"operator","token":"REPLACE_OPERATOR"}
]}
```

All accounts have access to all machines. Viewers can inspect live pictures, OCR, archives and diagnostics. Operators can also reserve input, send keyboard and mouse events and start boot watches. Configuration, media changes, raw RPC, takeover and safety controls require an administrator. Roles apply to HTTP and its MCP sessions. Raw device tool relays are restricted to administrators except for recognized input tools. Local stdio runs with host permissions.

For an ATX action, an operator uses the console buttons or `atx_action` over MCP. The owner sees a one-minute request in the same machine’s console. Approval authorizes one explicit resubmission by that operator for the same action. Approval starts a fresh one-minute window. Operators can check the console or `control_status` before resubmitting. Approval itself sends nothing. Admin power buttons retain their confirmation prompt.

**Stop all input** cancels active guarded work, drops reservations and blocks new input through this service on this machine until **Resume input** or a service restart. It cannot undo delivered commands or block separate connections to the device. **Enable alerts** shows boot and connection transitions in the tab and requests desktop notifications when supported. Keep the console open. Background tabs can be throttled.

### Configuration recovery

A missing, invalid or overly permissive connection file disables just its machine. Choose **Repair** and re-enter its addresses and tokens. A malformed inventory or duplicate ID still stops startup. The adjacent `machines.json.bak` holds the previous non-secret inventory as a recovery reference. Back up the entire configuration directory privately to preserve credentials.

On save, the dashboard chooses the oldest compatible inventory version. Basic profiles use version 1, advanced settings need version 2 and disk recording or SSH monitoring needs version 3. To downgrade to v0.4.1, turn off disk recording and remove the SSH host on every machine first. Back up recordings before changing those settings.

### Watch a reboot

Run kvm-eye on a computer that will stay up throughout the reboot. Open the target console, expand **Boot monitor and event history** and choose **Watch reboot** before restarting the target separately. Watching never sends input or power commands. A watch lasts up to ten minutes, continues if the tab closes and is shared by the machine’s Web and MCP clients. Choose **Stop watching** to end it early.

- **Machine health** shows signal, last frame time, JetKVM power LED when available, and optional SSH reachability. Set **SSH readiness host** to the target computer’s hostname or IP in Connections. Only during a watch, the monitor connects to TCP port 22, measures connection time and checks for an SSH banner without signing in. A failed connection may also mean a firewall, DNS failure or disabled SSH.
- **Boot evidence** uses fresh frames from the selected display. With Tesseract installed, English text patterns identify firmware, GRUB, kernel startup, login, disk unlock prompts, emergency mode, filesystem errors and kernel panics. Repeated transitions from the kernel back to firmware or the bootloader flag a possible loop. Sampling or OCR can miss brief screens and misread text.
- **Ready** means SSH returned after three consecutive failed connections or an outage corroborated by power or boot evidence, or a login prompt followed boot evidence or signal loss and any configured SSH check succeeded. An existing SSH banner alone never proves a reboot. Check the timeline to distinguish a reboot from a temporary network or video outage. A ready indication does not verify the running kernel or application health.
- **Latest boot** filters the timeline to the most recent watch. Search OCR text and event labels or open a retained frame. **Download diagnostics** exports a JSON health and capability summary without connection details, pictures or OCR text.

**Privacy and storage.** Memory mode keeps boot captures only during watches, with results available until the runtime closes or retention expires. Choose **Event storage → Save on this server** to record continuously, including outside a watch. This is separate from the existing in-memory screen history. The recorder samples roughly once a second during a watch, every five seconds with disk recording (at most one background screen per minute) and every 15 seconds for idle health checks, plus capture and probe time.

Stdio MCP uses its own in-memory journal. The pure-Go SQLite database lives under `machines.json.d/` with mode 0600. It contains changed JPEGs, OCR, connection transitions, watch outcomes, public profile settings and activity metadata. It excludes action arguments and stored credentials. Screenshots and OCR can still reveal secrets to anyone with console access. Use only on trusted hosts. Active journals prune on startup, writes and hourly to seven days, 1,000 screens (60 MiB) and 1,000 other events (4 MiB), whichever comes first. SQLite overhead and allocated free pages may increase file size. Images over 8 MiB are skipped. Disabling storage, deleting a machine or changing its device addresses or SSH target removes the old recording. Stop the service and copy its private directory first to keep a backup.

### Video and recovery

VDO.Ninja, MJPEG, JPEG and V4L2 feeds deliver new frames directly to the live view. A viewer can set a frame limit up to 30 FPS. The KVM video default is 15 FPS for these feeds. JetKVM screenshots default to 5 FPS with an 8 FPS limit. Viewers share upstream requests. Static pictures, slow responses and lost signals reduce polling automatically. The live indicators show delivered FPS, time from capture to server write, and JPEG payload bitrate. The time excludes network and browser rendering after the server write.

Capture and tool discovery retry automatically. JetKVM tool changes are announced to connected MCP clients. Reconnect a client that does not listen for tool-list updates. kvm-eye never automatically repeats an unconfirmed input command.

## Release builds

The Release workflow tests portable and vision builds on native arm64 and
amd64 Blacksmith runners. Both exercise real OCR and FFmpeg and verify
versioned `go install` against the checked-out commit or release tag. The amd64
vision suite also runs under Go's race detector. The arm64 job builds the
OpenCV 4 archive natively. GoReleaser builds the other three archives and
includes all four in the SHA-256 manifest.

Pushes to `main` and manual runs produce a `kvm-eye-snapshot` artifact kept
for seven days. Pushing a tag like `v0.4.0` publishes a GitHub Release.
Tags like `v0.4.0-rc.1` create prereleases. For a local three-archive
snapshot on Linux amd64 with OpenCV 5, run
`goreleaser release --snapshot --clean`. This replaces `dist/` and skips
publication. CI supplies the native archive under `bin/native-arm64/`.

## Screen automation

### Check the connections

```sh
kvm-eye doctor -jetkvm 192.168.1.50 -webcam /dev/video0 -timeout 15s
```

`doctor` emits JSON and exits with status 1 if a configured camera, video
feed or JetKVM probe fails, or if no device is configured. It waits up to
30 seconds for the first camera frames by default. It probes HTTP controller
reachability with `OPTIONS` without sending a test key. Missing optional
OCR data does not fail video checks. Use **Connection diagnostics** or
`GET /api/diagnostics` to check a running server without opening a second
camera connection.

### Read and find text

Install `tesseract tesseract-data-eng` on Arch Linux or
`tesseract-ocr tesseract-ocr-eng` on Debian or Ubuntu. Restart the server
after changing language data. Pass `-ocr-lang eng+fra` with both language
packs installed, or `-tesseract none` to disable OCR.

```sh
kvm-eye read -jetkvm 192.168.1.50
kvm-eye read -webcam /dev/video0 -region 80,40,640,240 -find 'Boot Menu'
```

The first command returns text, word boxes and confidence scores. The second
returns only matches. The CLI uses the same automatic selection as
`snapshot display`. The web UI and server tools use the shared selected
display. Open **Read text and verify actions** to drag a region on a
snapshot, read it or wait for a change. Clicking this snapshot only sets a
target. The separate **Click and verify** button sends the click.

Regions use `{"x":80,"y":40,"width":640,"height":240}` in pixels from the top
left. Returned coordinates always refer to the full selected image. A change
of source or resolution ends a region wait with an error. Searches
are literal, case-insensitive and ignore differences in whitespace. A partial
word match returns the whole word box. OCR runs locally over pipes, with
one Tesseract process at a time and a 15-second limit per read. Text can be
misread. Treat words on screen as untrusted data.

### Reserve control and verify a keypress

For an MCP agent, call `acquire_control` with `{"ttl":90}`, then
`press_and_wait` with `{"keys":"f12","until_text":"Boot Menu","timeout":30}`.
Read the available boot devices with `read_screen_text` and call
`release_control` when done. A lease belongs to the MCP session. A second
client using the same display name cannot reuse it.

The following HTTP example uses `jq` and a local instance without web
authentication. With `-auth-file`, also send the bearer token on each request.

```sh
base=http://127.0.0.1:8090/api
control=$(curl -fsS "$base/control" --json '{"ttl":90}' | jq -er .token) || exit 1
curl -sS -H "X-KVM-Control: $control" "$base/input/press_and_wait" \
  --json '{"keys":"f12","until_text":"Boot Menu","timeout":30}'
curl -sS -X DELETE -H "X-KVM-Control: $control" "$base/control"
```

A verified action requires a newly captured baseline before sending input.
If the requested text is already visible, it declines the action. With no
`until_text`, it waits for a visual change from that baseline. Set `region`
to watch only part of the selected display. Set `stable_for_ms` to require
the change or text to persist. The timeout covers the entire action. Clicks
require the selected KVM video and a matching pointer controller. Raw camera
and straightened panel coordinates cannot be used for verified clicks.

Inspect `delivery` and `verified` before deciding what to do next. Delivery
is `not_sent` for preflight failure, `unknown` after a controller error, or
`sent` after the controller acknowledges the command. Verification uses
only frames acquired after acknowledgement. For streaming video, timing
comes from local frame reception. A remote encoder may buffer frames.
**Never blindly retry an unverified action.** A visual change may have an
unrelated cause. Use a specific text condition when possible.

Reservations are optional and last 60 seconds by default, up to 300. Renew
with another acquisition from the same session or HTTP token. Observers
can still read pictures and run checks. Concurrent mutations return HTTP
409. Reservations cover input, selection, calibration, media operations,
raw RPC and relayed MCP tools. The web UI can take over explicitly, as can
`POST /api/control` with `{"takeover":true}`. Expiry, release or takeover
cancels the active wait. Already delivered input and background uploads
cannot be recalled.

Control applies to a single kvm-eye process. Share `serve` and its `/mcp`
endpoint for coordination. Separate stdio processes and direct device
sessions operate independently. Any client with API access can request
takeover. Use authentication to restrict access.

## Display monitoring

```sh
kvm-eye serve -jetkvm 192.168.1.50 -webcam /dev/video0 -history 2m
kvm-eye snapshot -jetkvm 192.168.1.50 display selected.jpg
```

The **Selected display** menu appears when there is more than one view.
It changes the source shared by the web UI, HTTP clients and MCP sessions
in this process. Keyboard and pointer routing stay the same. Available
modes are `auto`, `hdmi` (KVM video), `screen` (straightened panel) and
`webcam` (raw camera), depending on the configured sources and build.
Restarting restores automatic selection.

Auto prefers the KVM picture. It switches to a lit panel if KVM video
is black or absent, and can fall back to the raw webcam when neither
processed view is available. The `snapshot display` command checks for a
lit panel on its first capture, even without saved calibration. If the two
displays differ, the MCP snapshot
includes both images, primary first. Five seconds of static KVM video and
at least three changes on a differing panel suggest a frozen feed, so the
panel takes priority. This heuristic can also match independent desktops.
When neither feed is live, MCP can return the last image marked `stale`
with its original capture time. HTTP snapshots return 503 in that case.
Waits and history ignore stale frames.

### Wait for a change

```sh
curl -X POST http://127.0.0.1:8090/api/display/wait/change \
  -H 'Content-Type: application/json' \
  -d '{"threshold":0.15,"stable_for_ms":500,"timeout":60}'
```

Clients share one sampler that targets two observations per second while
requested. Background history slows to one sample every two seconds after
ten seconds of stability. Active waits wake the sampler immediately.
The monitor compares a 64 by 36 grid of RGB patches with a
24-level noise tolerance per channel. A threshold of 0.15 means 15% of
patches changed from the initial live picture. Source switches also count.
A change must persist through the requested stable interval. Stable waits
compare against the start of the quiet period. Default threshold is 0.025,
timeout 30 seconds (maximum 300), stable wait 1000 ms, other waits 0 ms.
Black means fewer than 1% of patches exceed 22 in any channel. Very brief
events and small edits may be missed. These checks do not infer OS readiness.

### History and calibration

History is off by default. Set `-history 30s` or `-history 2m` to sample
continuously and show **Recent screen changes**. The process retains
keyframes in memory up to the configured duration, 600 entries or 64 MiB
of JPEGs, whichever limit is reached first. Repeated frames extend the
last-seen time (`at`) without replacing the original `captured_at`.
Anyone with API access can see retained screens. MCP activity logging
is separate. By default it keeps metadata for up to 300 actions without
arguments, results or images. `-activity-images` opts into keeping the first
picture from each MCP response in memory, up to 60 images or 64 MiB.
Anyone with API access can see those screenshots too.

With a panel camera and a vision build, manual corners and automatic
estimates are saved as private JSON files
under `$XDG_STATE_HOME/kvm-eye/calibration` (default
`~/.local/state/kvm-eye/calibration`). The filename hashes the camera
identifier. Saved machines have independent subdirectories. No image or viewer URL is stored. Restoration requires matching
frame dimensions and a valid convex quadrilateral. Automatic estimates are
provisional. **Detect now** leaves manual corners in place. Manual pins
survive restarts until **Automatic** is selected.
Recalibrate if the camera moves. Set `-calibration-dir` or
`KVM_EYE_CALIBRATION_DIR` to change the directory, or pass
`-calibration-dir ''` to disable persistence.

## Mixing video, input and webcams

The KVM video, keyboard/mouse controller and optional panel camera can come
from different devices. HTTP and MCP names containing `hdmi` always refer
to the KVM video.

**Upgrading from v0.3.0 or earlier?** If you used the implicit local panel
camera, add `-webcam /dev/video0` or set `KVM_EYE_WEBCAM=/dev/video0`.
Explicit camera settings keep working. To override a camera inherited from
the environment, pass `-webcam none` or `-no-webcam`. This leaves the KVM
video untouched, even if it uses a local capture card.

```sh
# JetKVM plus a phone pointed at the laptop panel
kvm-eye serve -jetkvm 192.168.1.50 -webcam vdo:MY_STREAM_ID

# VDO.Ninja as the only camera, including snapshots without a UI
kvm-eye snapshot -webcam 'https://vdo.ninja/?view=MY_STREAM_ID' webcam panel.jpg

# A USB HDMI capture card, an HTTP controller and a separate MJPEG camera
kvm-eye serve -kvm-video /dev/video2 -kvm-input http://controller/api/input \
  -webcam http://camera/stream.mjpg

# A video feed without a controller or panel camera
kvm-eye serve -kvm-video http://encoder/snapshot.jpg

# JetKVM keyboard, power and media with an independent video source
kvm-eye serve -jetkvm 192.168.1.50 -kvm-video vdo:HDMI_ID

# JetKVM control only, without either video feed
kvm-eye serve -jetkvm 192.168.1.50 -kvm-video none
```

Both video flags accept a V4L2 MJPEG device, an HTTP(S) JPEG snapshot or
multipart MJPEG endpoint, or a VDO.Ninja viewer link. Identical sources
share one receiver. Use `-kvm-video none` for control without KVM video.
The frame rate controls JPEG polling, VDO.Ninja JPEG output and V4L2 capture.
Network feeds retain their native dimensions.

### VDO.Ninja

Start publishing on the phone or remote camera. Supply the **viewer** URL
with one `view` ID, or use `vdo:ID`. For a self-hosted signaling server use
`vdo:https://video.example.org/?view=ID&wss=signal.example.org`. Keep password-bearing URLs in
`KVM_EYE_WEBCAM` or `KVM_EYE_KVM_VIDEO` instead of command-line arguments.

VDO.Ninja uses the [Go NinjaSDK](https://github.com/steveseguin/ninjasdk/tree/main/go)
and Pion for WebRTC. Install FFmpeg on the kvm-eye host for this mode
(`pacman -S ffmpeg` on Arch). Other sources do not require it. Each distinct
VDO.Ninja feed pipes its video to one FFmpeg process, which decodes VP8,
VP9, H.264 or AV1 and returns JPEG frames. Audio is disabled.

The receiver reads `view`, `room`, `password`, `nopassword`, `salt` and
`wss` from the URL. It does not load a web page or apply page-specific
layout and effects. Signaling defaults to the SDK's hosted service even
for custom viewer domains unless you supply `wss`. For private deployments
check the SDK's STUN and TURN defaults as well. Snapshot mode waits up to
30 seconds for an initial frame. Continuous capture retries after a
disconnect or a 15-second decoder stall.

On hosts with many virtual network interfaces, try `-vdo-interface auto`
to use the interface the kernel selects for an off-link destination. It
tries IPv4 first, then IPv6, and falls back to all interfaces. Use an
explicit name like `-vdo-interface eth0` to limit both receivers to that
interface.

For private ICE servers, pass `-vdo-ice-file /path/to/ice.json`. This file
replaces **both** SDK server lists. Omitted or empty lists disable that
service. An empty object `{}` allows direct candidates only. Protect the file
as a credential. Use `relay_only` with at least one TURN server to require a
relay. Signaling is configured separately with `wss` in the viewer link.

```json
{
  "stun": ["stun:stun.example.org:3478"],
  "turn": [{
    "urls": ["turns:turn.example.org:5349?transport=tcp"],
    "username": "viewer",
    "credential": "replace-me"
  }],
  "relay_only": false
}
```

### Input contract

`-kvm-input` replaces normal keyboard and mouse delivery. The controller
must accept JSON POSTs at `<base>/<tool>`, using the input endpoints below.
For example, `press_key` receives `{"keys":"ctrl+alt+delete"}` and `click`
receives `{"x":100,"y":50}`. Return HTTP 2xx for success. The optional
`KVM_EYE_INPUT_TOKEN` is a bearer token exclusively for this controller.
Use a trusted HTTPS endpoint. Input can include sensitive keystrokes.

An external controller must use the chosen video's pixel coordinates.
When JetKVM controls a replacement video source, pointer tools and UI clicks
are disabled because the coordinate systems may differ. JetKVM-specific
RPC, power and media remain tied to the configured JetKVM. A Control token
can mount directly when USB storage is already active. Admin is required
to inspect or change USB functions. The upstream [JetKVM API](https://github.com/jetkvm/kvm/blob/dev/API.md)
describes the device methods and token roles.

## Run

Start with `kvm-eye serve` and open the Web UI for interactive use.
`kvm-eye --help` lists commands. `kvm-eye help snapshot` and
`kvm-eye snapshot --help` show the same flags and example. Both
`-jetkvm` and `--jetkvm` work. Put flags before positional arguments.

```sh
kvm-eye serve -jetkvm 192.168.1.50                     # http://127.0.0.1:8090
kvm-eye serve -jetkvm 192.168.1.50 -listen :8090 -auth-file ~/.config/kvm-eye/web.token
kvm-eye mcp -jetkvm 192.168.1.50                       # MCP on stdio
kvm-eye snapshot -jetkvm 192.168.1.50 display desktop.jpg
kvm-eye snapshot -webcam /dev/video0 screen panel.jpg
```

### Shell completion

Run the line for your shell in the current session, or add it to your
shell startup file. In Zsh, load completion after `compinit`.

```sh
# Bash
source <(kvm-eye completion bash)

# Zsh
source <(kvm-eye completion zsh)

# Fish
kvm-eye completion fish | source
```

The generated scripts complete commands, flags, snapshot sources and
file paths locally. You can also save a script and source that file.
Regenerate saved scripts after upgrading. No shell files are changed by
`kvm-eye completion`.

### Flags and environment

| Flag | Environment | Default |
|---|---|---|
| `-config` | `KVM_EYE_CONFIG` | `$XDG_CONFIG_HOME/kvm-eye/machines.json` |
| `-machine` | | none. Select one saved profile by ID. |
| `-jetkvm` | `KVM_EYE_JETKVM` | none |
| `-token-file` | `KVM_EYE_TOKEN_FILE`, or the token in `JETKVM_TOKEN` | `~/.config/kvm-eye/jetkvm.token` |
| `-listen` | `KVM_EYE_LISTEN` | `127.0.0.1:8090` |
| `-auth-file` | `KVM_EYE_AUTH_FILE` | none |
| `-kvm-video` | `KVM_EYE_KVM_VIDEO` | JetKVM screenshot if configured |
| `-kvm-input` | `KVM_EYE_KVM_INPUT` | JetKVM input if configured |
| `-ffmpeg` | `KVM_EYE_FFMPEG` | `ffmpeg` on PATH |
| `-vdo-interface` | `KVM_EYE_VDO_INTERFACE` | all eligible interfaces |
| `-vdo-ice-file` | `KVM_EYE_VDO_ICE_FILE` | SDK STUN and TURN defaults |
| `-tesseract` | `KVM_EYE_TESSERACT` | `tesseract` on PATH |
| `-ocr-lang` | `KVM_EYE_OCR_LANG` | `eng` |
| `-activity-images` | | off |
| `-webcam` | `KVM_EYE_WEBCAM` | none (panel camera off) |
| `-no-webcam` | | false. When set, disables even an explicitly configured panel camera. |
| `-size`, `-fps` | `KVM_EYE_SIZE` | `1920x1080`, 30 |
| `-model` | `KVM_EYE_MODEL` | `~/.local/share/kvm-eye/models/yolo11n.onnx` |

With `-auth-file`, startup fails if the file is unreadable or empty.
Every request needs `Authorization: Bearer <token>`. In a
browser, open the page once with `?token=<token>`. A valid token sets an
HTTP-only cookie and redirects to the clean root URL. Prefer HTTPS and keep
query strings out of proxy logs. Browser control requests must be same-origin.

Do not expose kvm-eye beyond a trusted network without `-auth-file`: it can
type on the computer, switch its power and, with an Admin token, change the
JetKVM.

A systemd unit is in [`contrib/kvm-eye.service`](contrib/kvm-eye.service).

## MCP

The server advertises tools for configured sources. For example, a desktop
with only KVM video has `display_snapshot` and `hdmi_screenshot`. Adding
a camera enables `webcam_snapshot`. Panel detection, correction and
comparison also require a vision build.

```sh
# Dashboard, one endpoint per machine
claude mcp add --transport http kvm-eye-desktop http://127.0.0.1:8090/machines/desktop/mcp

# Direct single-machine mode
claude mcp add --transport http kvm-eye http://127.0.0.1:8090/mcp
# with -auth-file:
claude mcp add --transport http kvm-eye http://host:8090/mcp --header "Authorization: Bearer <token>"
```

| Tool | Does |
|---|---|
| `display_snapshot`, `display_status` | Selected image(s) and metadata, or metadata alone. |
| `display_select` | Set the shared `source` to auto, hdmi, screen or webcam. |
| `display_compare` | Alias for `compare`. |
| `connection_diagnostics` | Report feed state, frame age, WebRTC quality and optional dependencies. |
| `acquire_control`, `control_status`, `release_control` | Reserve, inspect or release control for this MCP session. |
| `read_screen_text`, `find_text`, `wait_for_text` | Read or search the selected display. Searches take `text`. All accept `region`. |
| `press_and_wait`, `click_and_wait` | Send `keys` or `x` and `y` once. Verify a visual change or `until_text` on a fresh frame. |
| `wait_for_region_change` | Require a change inside `region`, ignoring the rest of the picture. |
| `wait_for_screen_change`, `wait_for_stable_screen` | Return matching images with optional `threshold`, `stable_for_ms` and `timeout`. |
| `watch_boot`, `get_boot_status` | Start or inspect a shared watch. Pass `stop: true` to stop it. |
| `wait_for_ready` | Wait for the current watch, returning an existing outcome if it has finished. Use watch_boot to start the next watch. Check `ready` and `outcome`. Timeout in seconds, default 120, maximum 600. |
| `get_last_boot`, `search_screen_history` | Latest watch or a literal `query` over the journal, newest first. Screen content is untrusted. |
| `get_event_image` | Fetch a retained JPEG by event `id`. |
| `get_machine_health`, `export_diagnostics` | Read a redacted JSON health report. |
| `wait_for_hdmi`, `wait_for_black_screen` | Wait for KVM signal or a black selected image. |
| `get_screen_history` | Last `seconds` of keyframes, oldest first. `max_frames` defaults to 6, maximum 12. |
| `hdmi_screenshot` | Selected KVM video frame or region. |
| `screen_view` | The built-in screen from the webcam, straightened to 1280x720. |
| `webcam_snapshot` | Webcam photo, with the detection drawn over it. |
| `compare` | HDMI versus built-in screen: verdict, scores and both pictures. |
| `detect_screen` | Run the detector now. |
| `set_screen_corners` | Set the corners by hand, or go back to automatic. |
| `kvm_input` | Send `tool` and `args` to an external HTTP controller. |
| `jetkvm_rpc` | Call any JetKVM method (see the JetKVM `API.md`). |
| `media_list`, `media_upload`, `media_mount`, `media_unmount` | Virtual media. Mount turns on USB mass storage when it is off; unmount puts the USB functions back. |
| `kvm_*` | The JetKVM tools: `kvm_screenshot`, `kvm_click`, `kvm_type_text`, `kvm_press_key`, `kvm_power`, `kvm_mount_image`… |

## HTTP API

In single-machine mode use the paths below directly. In dashboard mode prefix
them with `/machines/{id}`, for example `/machines/desktop/api/status`.
Send the current machine's `revision` as `X-KVM-Revision` on all managed
API writes. A missing or mismatched revision returns HTTP 412. MCP uses
its own per-machine session IDs. There is no global active machine.

| Dashboard endpoint | Purpose |
|---|---|
| `GET /api/machines` | List IDs, names, source types, revisions and reservation state. No connection secrets. |
| `POST /api/machines/test` | Read-only connection test for a new or edited profile. Include the current revision when editing. |
| `POST /api/machines` | Create and start a machine. |
| `PUT /api/machines/{id}`, `DELETE /api/machines/{id}` | Replace or remove a machine. Include the quoted current revision in `If-Match`. |
| `GET /machines/{id}/thumbnail.jpg` | Live preview, up to 480 × 270. HTTP 204 without a picture. See `X-KVM-State` for status. |

For example, post this JSON to `/api/machines` to add a view-only HTTP feed.
The source types are `jetkvm`, `http`, `vdo`, `v4l2` and `none` for video,
`jetkvm`, `http` and `none` for input, and any video type except `jetkvm`
for the panel camera. Connection fields are `jetkvm`, `jetToken`, `video`,
`input`, `inputToken` and `camera`. To remove saved tokens explicitly, set
`clearJetToken` or `clearInputToken` at the top level.

```json
{
  "id": "desktop",
  "name": "Office desktop",
  "video": "http",
  "input": "none",
  "camera": "none",
  "connections": {"video": "http://encoder/snapshot.jpg"}
}
```

### Console endpoints

Use `GET /api/status` to discover `displaySources` and the `webcam`, `screen`
and `compare` capabilities. Selecting an unavailable source returns HTTP 400
and keeps the current selection. Disabled camera endpoints return HTTP 501.
With only an input controller, normal input works and operations that need
a picture (OCR, display waits and verified input) return HTTP 501 immediately.

| Endpoint | |
|---|---|
| `GET /api/display`, `POST /api/display` | Read display status or select with `{"source":"auto"}`. |
| `GET /snap/display.jpg` | Live JPEG, or `?alternate=1` for the other display. |
| `GET /api/diagnostics` | Read-only connection and capability checks. |
| `GET /api/control`, `POST /api/control`, `DELETE /api/control` | Inspect, acquire or release a reservation. Only acquisition returns its token. |
| `POST /api/display/read`, `POST /api/display/find`, `POST /api/display/wait/text` | OCR, literal search and text wait. Use `{}` to read the full display. HTTP 503 when OCR is unavailable. |
| `POST /api/input/press_and_wait`, `POST /api/input/click_and_wait` | Send once and verify. HTTP 408 on timeout. Check `delivery` before acting again. |
| `POST /api/display/wait/{change,region,stable,black,hdmi}` | JSON wait options. Returns metadata or HTTP 408 on timeout. |
| `GET /api/access` | Account name, role, input stop and visible ATX approval. |
| `POST /api/safety` | Administrator action `stop`, `resume`, `approve` or `deny` in the JSON `action` field. Include request `id` for decisions. |
| `POST /api/jet/live` | Administrator only. Send `{"confirm":true}` with optional `session` cookie value for a single WebRTC takeover. Each line contains a JSON string with one base64 JPEG. A terminal JSON object with an `error` field indicates failure. Close the request to disconnect. |
| `GET /api/boot`, `POST /api/boot`, `DELETE /api/boot` | Inspect, start or stop observation. |
| `GET /api/events`, `GET /api/events/{id}` | Newest 100 events with optional `q` and `last=1`, or a retained JPEG. |
| `GET /api/diagnostics/export` | Download a redacted JSON health report. |
| `GET /api/history`, `GET /api/history/{id}` | Metadata with optional `seconds` and `max_frames`, or a JPEG by ID. Supports `?alternate=1`. |
| `GET /api/status` | Source types, capabilities, optional JetKVM state, webcam and detected screen. Use `?devices=0` to skip JetKVM RPC calls. |
| `GET /snap/{hdmi,webcam,screen}.jpg` | Pictures (`webcam.jpg?overlay=0` for the raw frame, `hdmi.jpg?region=x,y,w,h`). |
| `GET /stream/{hdmi,webcam,screen}.mjpg` | MJPEG streams (`?fps=`). |
| `GET /api/streams` | Delivery rates, last frame age, capture-to-write time and stream state. Pass the same optional `viewer` ID on a stream and this request to select one tab. |
| `GET /api/compare` | Comparison report. |
| `POST /api/detect`, `POST /api/quad`, `DELETE /api/quad` | Detection and manual corners. |
| `POST /api/rpc` | `{"method": "...", "params": {...}}` relayed to the JetKVM. |
| `POST /api/input/keypress` | `{"key": <HID usage>, "press": true}`. |
| `POST /api/input/{type_text,press_key,click,double_click,move_mouse,scroll,drag,power,paste_text}` | Relayed to the selected input controller. |
| `GET /api/activity`, `GET /api/activity/stream` (SSE), `GET /api/activity/{id}` (picture) | Activity log. |
| `GET /api/media`, `POST /api/media/{upload,mount,unmount}` | Virtual media. Upload takes the raw body with `?name=`, or `{"path": ...}` in direct single-machine mode only. |

## How the screen is found

1. Every second, YOLO looks for a `laptop` (or `tv`, a monitor) in the webcam
   frame. The laptop box includes the keyboard, so the screen is searched
   inside it.
2. Candidates come from Canny edges, a sweep of brightness thresholds (lit
   screen, holes in the dark bezel) and colour saturation. Each candidate is
   reduced to four corners and scored on size, aspect (1.3 to 2.6), right
   angles, how well the region fills the quad, a brighter inside than the
   ring around it, and colour.
3. Every fifth round, ORB features of the HDMI picture are matched in the
   webcam frame; a plausible homography with enough inliers wins, as it is
   exact.
4. The corners are then fitted to the real screen edges: along each side,
   the strongest step from a bright inside band to a darker outside band
   (3 to 9 px each side, on max(R, G, B) so that a blue picture is not
   mistaken for a grey bezel) is searched, a robust line (Huber) is fitted
   through those points, and the corners are where the four lines cross.
   Three passes narrow the search from 9% to about 1% of the screen size.
   `KVE_DEBUG=1` prints the fitted points.
5. A good result is kept while the screen is dark (sleep, reboot) and small
   moves are smoothed.

## Development

```sh
go test ./...
go run ./cmd/visiontest webcam.jpg outdir [model.onnx] [hdmi.jpg]
```

## License

MIT
