# kvm-eye

See and drive a computer through a [JetKVM](https://jetkvm.com) **and** a webcam
pointed at its built-in screen.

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
  tools plus every tool of the JetKVM MCP server, relayed as `kvm_*`.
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

- Linux, a UVC webcam that delivers MJPEG (tested: Logitech C922).
- A JetKVM with firmware 0.5.13 or later (HTTP API). Optional: kvm-eye runs
  with a webcam only.
- Go 1.25+, a C++17 compiler and OpenCV 5 with the `dnn`, `features` and
  `geometry` modules (Arch: `pacman -S opencv`). Build with `-tags nocv` for a
  version without detection.

## Install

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

The user that runs kvm-eye must be able to open the camera (group `video`).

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
| `-webcam` | `KVM_EYE_WEBCAM` | `/dev/video0` |
| `-size`, `-fps` | `KVM_EYE_SIZE` | `1920x1080`, 30 |
| `-model` | `KVM_EYE_MODEL` | `~/.local/share/kvm-eye/models/yolo11n.onnx` |

With `-auth-file`, every request needs `Authorization: Bearer <token>`. In a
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
| `hdmi_screenshot` | HDMI picture from the JetKVM, or a region of it. |
| `screen_view` | The built-in screen from the webcam, straightened to 1280x720. |
| `webcam_snapshot` | Webcam photo, with the detection drawn over it. |
| `compare` | HDMI versus built-in screen: verdict, scores and both pictures. |
| `detect_screen` | Run the detector now. |
| `set_screen_corners` | Set the corners by hand, or go back to automatic. |
| `jetkvm_rpc` | Call any JetKVM method (see the JetKVM `API.md`). |
| `media_list`, `media_upload`, `media_mount`, `media_unmount` | Virtual media. Mount turns on USB mass storage when it is off; unmount puts the USB functions back. |
| `kvm_*` | The JetKVM tools: `kvm_screenshot`, `kvm_click`, `kvm_type_text`, `kvm_press_key`, `kvm_power`, `kvm_mount_image`… |

## HTTP API

| Endpoint | |
|---|---|
| `GET /api/status` | JetKVM state, webcam, detected screen. |
| `GET /snap/{hdmi,webcam,screen}.jpg` | Pictures (`webcam.jpg?overlay=0` for the raw frame, `hdmi.jpg?region=x,y,w,h`). |
| `GET /stream/{hdmi,webcam,screen}.mjpg` | MJPEG streams (`?fps=`). |
| `GET /api/compare` | Comparison report. |
| `POST /api/detect`, `POST /api/quad`, `DELETE /api/quad` | Detection and manual corners. |
| `POST /api/rpc` | `{"method": "...", "params": {...}}` relayed to the JetKVM. |
| `POST /api/input/keypress` | `{"key": <HID usage>, "press": true}`. |
| `POST /api/input/{type_text,press_key,click,move_mouse,scroll,drag,power,paste_text}` | Relayed to the JetKVM MCP tool of that name. |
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
