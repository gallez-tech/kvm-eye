# kvm-eye

See and drive a computer with a [JetKVM](https://jetkvm.com) or independent video and input devices. Add a camera pointed at the built-in screen.

A KVM only sees what the computer sends on its HDMI port. Many laptops show
nothing there before the operating system starts: no logo, no boot menu, no
BIOS, no installer (seen on a Lenovo ThinkPad E15 Gen 3). kvm-eye adds a
webcam, finds the screen in the picture, straightens it, and compares it with
the HDMI capture, so you, a script or an AI agent always know what the
computer shows.

- **Web UI**: HDMI stream, straightened built-in screen, webcam with the
  detection drawn over it, comparison verdict, keyboard capture, text and key
  combinations, clicks on the HDMI picture, power (ATX) and Wake-on-LAN,
  virtual media (upload, mount as CD or disk, unmount), USB functions, and a
  console for any JetKVM method.
- **MCP server** for AI agents (Streamable HTTP at `/mcp`, or stdio): its own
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
- **Agent activity**: every MCP tool call (client name, arguments, result,
  the screenshot it returned) and every action sent from the page, live in
  the web UI (Server-Sent Events). The JetKVM web UI accepts one WebRTC
  session at a time ("Another Active Session Detected"); kvm-eye only uses the
  JetKVM HTTP API, so a person can watch the agent work in kvm-eye, or in the
  JetKVM web UI, without taking the session from anyone.
- **Webcam** capture in pure Go (V4L2 through
  [go4vl](https://github.com/vladimirvivien/go4vl), MJPEG passthrough).

## Requirements

- Linux. Local cameras must deliver MJPEG (tested with a Logitech C922).
  HTTP video and VDO.Ninja can run without any local camera.
- A JetKVM with firmware 0.5.13 or later (HTTP API). Optional: kvm-eye runs
  with a webcam only.
- Go 1.27.4+, a C++17 compiler and OpenCV 5 with the `dnn`, `features` and
  `geometry` modules (Arch: `pacman -S opencv`). Build with `-tags nocv` for a
  version without detection.

HTTP image uploads default to a 16 GiB limit. Set `-max-upload-bytes` to change it. Local file paths bypass this staging limit. Only one upload runs at a time.

## Install

Download a Linux archive and `checksums.txt` from
[GitHub Releases](https://github.com/gallez-tech/kvm-eye/releases).
Choose `amd64_vision` for screen detection, perspective correction and comparison.
It needs the matching Arch Linux OpenCV 5 shared libraries. The static
`amd64_nocv` and `arm64_nocv` builds omit those features. All builds need
FFmpeg for VDO.Ninja.

Run `sha256sum --check --ignore-missing checksums.txt` in the download
directory, then extract the verified archive. To build from source instead,
run the following commands.

```sh
make            # bin/kvm-eye
make model      # downloads yolo11n.onnx to ~/.local/share/kvm-eye/models
sudo make install
```

Create a JetKVM token: in the JetKVM web UI, **Settings > Access > Agents and
API**, turn on access, then **Create API token**. The Control role is enough
for screenshots, keyboard, mouse, power and mounting an image by URL. Uploads
to the JetKVM storage and changes of the USB functions need the Admin role.
Save the token in a file only you can read:

```sh
install -d -m 700 ~/.config/kvm-eye
printf '%s\n' 'jk_...' > ~/.config/kvm-eye/jetkvm.token && chmod 600 ~/.config/kvm-eye/jetkvm.token
```

For V4L2, the user that runs kvm-eye needs access to the camera (group `video`).

## Release builds

The Release workflow tests the portable build on native arm64 and amd64
Blacksmith runners and runs the vision build with Go's race detector on
amd64. Pushes to `main`
and manual runs produce a `kvm-eye-snapshot` artifact kept for seven days.
Pushing a version tag such as `v0.2.0` publishes the archives and SHA-256
checksums to GitHub Releases. Tags such as `v0.2.0-rc.1` create prereleases.

To reproduce a snapshot locally on Linux amd64 with the build dependencies
above and GoReleaser v2, run `goreleaser release --snapshot --clean`.
This replaces `dist/` and skips publication.

## Display monitoring (v0.2)

```sh
kvm-eye serve -jetkvm 192.168.1.50 -webcam /dev/video0 -history 2m
kvm-eye snapshot -jetkvm 192.168.1.50 display selected.jpg
```

The **Selected display** menu changes the source shared by the web UI,
HTTP clients and MCP sessions in this process. It leaves keyboard and
pointer routing alone. Use `auto`, `hdmi`, `screen` (straightened panel)
or `webcam` (raw camera). Restarting restores automatic selection.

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
requested. The monitor compares a 64 by 36 grid of RGB patches with a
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
is separate and may retain images even when history is off.

Manual corners and automatic estimates are saved as private JSON files
under `$XDG_STATE_HOME/kvm-eye/calibration` (default
`~/.local/state/kvm-eye/calibration`). The filename hashes the camera
identifier. No image or viewer URL is stored. Restoration requires matching
frame dimensions and a valid convex quadrilateral. Automatic estimates are
provisional. **Detect now** leaves manual corners in place. Manual pins
survive restarts until **Automatic** is selected.
Recalibrate if the camera moves. Set `-calibration-dir` or
`KVM_EYE_CALIBRATION_DIR` to change the directory, or pass
`-calibration-dir ''` to disable persistence.

## Mixing video, input and webcams

The KVM video, keyboard/mouse controller and panel camera can come from
different devices. Existing `-jetkvm` setups keep their defaults. The HTTP
and MCP names containing `hdmi` always refer to the selected KVM video.

```sh
# JetKVM plus a phone pointed at the laptop panel
kvm-eye serve -jetkvm 192.168.1.50 -webcam vdo:MY_STREAM_ID

# VDO.Ninja as the only camera, including snapshots without a UI
kvm-eye snapshot -webcam 'https://vdo.ninja/?view=MY_STREAM_ID' webcam panel.jpg

# A USB HDMI capture card, an HTTP controller and a separate MJPEG camera
kvm-eye serve -kvm-video /dev/video2 -kvm-input http://controller/api/input \
  -webcam http://camera/stream.mjpg

# A video feed without a controller or panel camera
kvm-eye serve -kvm-video http://encoder/snapshot.jpg -no-webcam

# JetKVM keyboard, power and media with an independent video source
kvm-eye serve -jetkvm 192.168.1.50 -kvm-video vdo:HDMI_ID -webcam /dev/video0
```

Both video flags accept a V4L2 MJPEG device, an HTTP(S) JPEG snapshot or
multipart MJPEG endpoint, or a VDO.Ninja viewer link. Identical sources
share one receiver. Use `-kvm-video none` for control without KVM video.
The default panel camera is still `/dev/video0`. Use `-no-webcam` if absent.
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

On hosts with many virtual network interfaces, WebRTC setup can take long
enough to time out. Use `-vdo-interface eth0` with the name of the interface
that can reach the publisher. This limits local candidates for both VDO.Ninja
feeds. Signaling and the SDK's STUN and TURN settings stay unchanged.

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

```sh
kvm-eye serve -jetkvm 192.168.1.50                     # http://127.0.0.1:8090
kvm-eye serve -jetkvm 192.168.1.50 -listen :8090 -auth-file ~/.config/kvm-eye/web.token
kvm-eye mcp -jetkvm 192.168.1.50                       # MCP on stdio
kvm-eye snapshot -jetkvm 192.168.1.50 screen screen.jpg  # hdmi|webcam|screen|overlay
```

| Flag | Environment | Default |
|---|---|---|
| `-jetkvm` | `KVM_EYE_JETKVM` | none (webcam only) |
| `-token-file` | `KVM_EYE_TOKEN_FILE`, or the token in `JETKVM_TOKEN` | `~/.config/kvm-eye/jetkvm.token` |
| `-listen` | `KVM_EYE_LISTEN` | `127.0.0.1:8090` |
| `-auth-file` | `KVM_EYE_AUTH_FILE` | none |
| `-kvm-video` | `KVM_EYE_KVM_VIDEO` | JetKVM screenshot if configured |
| `-kvm-input` | `KVM_EYE_KVM_INPUT` | JetKVM input if configured |
| `-ffmpeg` | `KVM_EYE_FFMPEG` | `ffmpeg` on PATH |
| `-vdo-interface` | `KVM_EYE_VDO_INTERFACE` | automatic WebRTC interface selection |
| `-webcam` | `KVM_EYE_WEBCAM` | `/dev/video0` |
| `-size`, `-fps` | `KVM_EYE_SIZE` | `1920x1080`, 30 |
| `-model` | `KVM_EYE_MODEL` | `~/.local/share/kvm-eye/models/yolo11n.onnx` |

With `-auth-file`, startup fails if the file is unreadable or empty.
Every request needs `Authorization: Bearer <token>`. In a
browser, open the page once with `?token=<token>`; a cookie keeps it.

Do not expose kvm-eye beyond a trusted network without `-auth-file`: it can
type on the computer, switch its power and, with an Admin token, change the
JetKVM.

A systemd unit is in [`contrib/kvm-eye.service`](contrib/kvm-eye.service).

## MCP

```sh
claude mcp add --transport http kvm-eye http://127.0.0.1:8090/mcp
# with -auth-file:
claude mcp add --transport http kvm-eye http://host:8090/mcp --header "Authorization: Bearer <token>"
```

| Tool | Does |
|---|---|
| `display_snapshot`, `display_status` | Selected image(s) and metadata, or metadata alone. |
| `display_select` | Set the shared `source` to auto, hdmi, screen or webcam. |
| `display_compare` | Alias for `compare`. |
| `wait_for_screen_change`, `wait_for_stable_screen` | Return matching images with optional `threshold`, `stable_for_ms` and `timeout`. |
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

| Endpoint | |
|---|---|
| `GET /api/display`, `POST /api/display` | Read display status or select with `{"source":"auto"}`. |
| `GET /snap/display.jpg` | Live JPEG, or `?alternate=1` for the other display. |
| `POST /api/display/wait/{change,stable,black,hdmi}` | JSON wait options. Returns metadata or HTTP 408 on timeout. |
| `GET /api/history`, `GET /api/history/{id}` | Metadata with optional `seconds` and `max_frames`, or a JPEG by ID. Supports `?alternate=1`. |
| `GET /api/status` | Source types, capabilities, optional JetKVM state, webcam and detected screen. |
| `GET /snap/{hdmi,webcam,screen}.jpg` | Pictures (`webcam.jpg?overlay=0` for the raw frame, `hdmi.jpg?region=x,y,w,h`). |
| `GET /stream/{hdmi,webcam,screen}.mjpg` | MJPEG streams (`?fps=`). |
| `GET /api/compare` | Comparison report. |
| `POST /api/detect`, `POST /api/quad`, `DELETE /api/quad` | Detection and manual corners. |
| `POST /api/rpc` | `{"method": "...", "params": {...}}` relayed to the JetKVM. |
| `POST /api/input/keypress` | `{"key": <HID usage>, "press": true}`. |
| `POST /api/input/{type_text,press_key,click,move_mouse,scroll,drag,power,paste_text}` | Relayed to the selected input controller. |
| `GET /api/activity`, `GET /api/activity/stream` (SSE), `GET /api/activity/{id}` (picture) | Activity log. |
| `GET /api/media`, `POST /api/media/{upload,mount,unmount}` | Virtual media. Upload takes the raw body with `?name=`, or `{"path": ...}` for a file on the kvm-eye host. |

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
