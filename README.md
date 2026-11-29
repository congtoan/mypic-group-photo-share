# MyPic

**Shared Moments. Original Quality**


A small self-hosted web app where groups of friends and family drop and browse **original, full-quality photos
and videos**: iPhone **HEIC**, **Live Photos**, Android **Motion Photos**, and large videos. Files go straight
from the browser to your own **S3-compatible bucket**, untouched, byte for byte. You manage everything as an
admin by creating **groups** and sending each group one shareable link.

- One Go binary + SQLite. No external database, no Docker required, about 400 MB RAM.
- Works in any modern mobile or desktop browser. No app to install (can be added to the home screen).
- The web UI is currently in **Vietnamese**.

<p align="center">
  <img src="docs/screenshots/01-groups.jpg" width="230" alt="Admin: list of groups">
  <img src="docs/screenshots/03-album.jpg" width="230" alt="Album grid with Live Photo badges">
  <img src="docs/screenshots/04-viewer.jpg" width="230" alt="Viewer playing a Live Photo">
</p>

## Features

### iPhone and Android media, viewed in any browser
- **HEIC / HEIF photos** (iPhone default format) display in Chrome, Firefox and Edge, not only Safari.
  When the browser cannot decode HEIC, the page lazily loads [libheif](https://github.com/strukturag/libheif)
  (WebAssembly, ~1.5 MB, only when needed), decodes the photo on the device, then stores a JPEG thumbnail and
  preview so every later visit, on every device, is instant. Decoded images are also kept in the browser cache.
- **Videos** (MOV, MP4, HEVC/H.265 and H.264) play inline, with a poster thumbnail and duration badge.
- **Live Photos** taken on an iPhone: the still image (HEIC/JPEG) and its short video (MOV) are paired
  automatically (by Apple's content identifier, or by matching file names such as `IMG_1234.HEIC` + `IMG_1234.MOV`)
  and shown as one item with a **LIVE** badge.
- **Motion Photos** from Google Pixel, Samsung, Xiaomi and other Android phones (a JPEG/HEIC with an MP4
  embedded at the end of the file) are detected on the server; the embedded clip is extracted (without
  re-encoding) and plays the same way.
- Tap **LIVE** or **press and hold** the photo to play the motion, like the Photos app on a phone.
- Live and motion clips are usually HEVC, which some browsers cannot play. If `ffmpeg` is installed, the server
  makes a small **H.264 copy** for playback, so they play everywhere. Originals are never modified.
- Animated **GIFs** stay animated in the viewer.

### Groups and share links
- The admin creates **groups** (one per circle of friends, class, family...), each with its own name and colour.
- Each group has its own **share links**, made from the admin page and sent via any chat app:
  - **Member**: view, upload, create and rename albums, move photos between albums.
  - **View only**: browse and download.
- The whole group shares **one link**. **No sign-up and no name prompt:** on first visit each browser gets an
  anonymous identity and a friendly random nickname such as **Happy Fox** or **Curious Panda**, shown next to every
  photo that person uploads. Tap the name at the top to change it at any time; earlier uploads show the new name too.
- People in a group see **only their group's albums**. Other groups are invisible.
- Members can delete (to the trash) and restore **only their own uploads**.
- Per-group settings: a **storage quota** (uploads beyond it are refused with a clear message) and **open group**
  mode, where members may delete anyone's uploads and deleting is permanent, freeing space immediately.
- **Public demo group:** make an open group with a quota (e.g. 2 GB), create a member link for it and set its name as
  `demo_link` in `config.json`. The intro page then shows a **"Try the demo group"** button and the demo rules;
  the link itself is never stored in the source code.
- Revoking a link locks it out immediately. Deleting a group revokes its links and moves its albums into an
  admin-only **Archive** group, from which albums can be moved to another group.

### Uploads that keep the original
- **Drag and drop** on a computer: drop photos, videos or **whole folders** (sub-folders included) anywhere on
  an album page to upload them there; non-media files are skipped. On phones, the "＋" upload button opens the
  photo library.
- The browser uploads **directly to S3** with presigned URLs; files never pass through the server.
- Large files (up to 50 GB) are split into parts uploaded in parallel, retried automatically, and **resume** after
  a dropped connection or page reload (pick the same file again).
- After each upload the server reads the file back from S3 and compares its **SHA-256** with the value the
  browser computed from the original file: a match means the stored file is identical byte for byte.
- Thumbnails (640 px) and previews (2560 px) are generated in the browser, so the server stays light.
- Duplicate detection (same name and size in the group), with a "send anyway" option.
- The screen is kept awake during uploads (Wake Lock API, where supported).

### Browsing and downloading
- Two album views: a **grid** of thumbnails, or a **list** with small thumbnails and details next to each item
  (size, dimensions, duration, Live/Motion, taken date and camera, uploader and upload time), shown as a
  table on wide screens.
- **Sort** by taken date, upload time or file name (natural order: `IMG_2` before `IMG_10`), ascending or
  descending. View and sort choices are remembered on each device.
- Items grouped by month (taken date from EXIF / video metadata), a full-screen viewer with zoom and swipe
  that follows the current sort order.
- Info panel: camera, lens, exposure, date and time zone, GPS (opens Google Maps), uploader, integrity check.
- Download single originals, a whole album as **ZIP** (stored, no re-compression), or everything with the
  **`mypic-pull`** command-line tool (Windows/macOS/Linux): it mirrors `Group/Album/` folders, downloads in
  parallel, verifies SHA-256, and only fetches new files on the next run.

### Operations
- Automatic HTTPS with Let's Encrypt (TLS-ALPN on port 443, or HTTP-01 on port 80).
- **Daily database backup** to the same bucket, keeping the last 30 copies.
- Trash with restore. Only the admin can delete permanently.
- S3 objects are organised by upload month, so no prefix grows without bound (see below).
- Visitors without a link see an **intro page** (features, groups and permissions, screenshots), with no data.
  The same page is published at **`/introduce/`** for everyone, including people already signed in with a group
  link, so it can be shared freely; it never grants access to any album.
- Every page carries Open Graph / Twitter card tags with one shared 1200×630 preview image
  (`web/images/og.jpg`), so links show a rich preview in chat apps and social networks. The absolute image URL is
  filled in from `domain` in `config.json`. Favicons (SVG, ICO, PNG, Apple touch icon) and `site.webmanifest` for
  installing to the home screen live in the web root.

## How it works

```
 Browser ──(1) ask to upload──────────▶ MyPic server (Go + SQLite)
    │                                       │  signs S3 URLs, stores metadata
    │◀──────────(2) presigned URLs──────────┘  (groups, albums, uploader, EXIF)
    │
    └──(3) PUT original + thumbnail ──▶ S3 bucket (private)
                                            ▲
         background workers on the server ──┘  verify SHA-256 · extract Motion Photo video
                                               · H.264 copy (ffmpeg) · daily DB backup
```

Layout inside the bucket (under the configured prefix, e.g. `_private/photos/`):

| Key | Content |
|---|---|
| `o/<yyyy-mm>/<id>/<original name>` | original file, untouched |
| `t/<yyyy-mm>/<id>.jpg` | thumbnail, 640 px |
| `p/<yyyy-mm>/<id>.jpg` | preview, 2560 px |
| `m/<yyyy-mm>/<id>.mp4` | video extracted from a Motion Photo |
| `h/<yyyy-mm>/<id>.mp4` | H.264 playback copy |
| `db/mypic-<yyyy-mm-dd>.db` | daily database backup (30 kept) |

`<yyyy-mm>` is the upload month. Groups, albums and names live only in the database, so renaming or moving
an album never copies files.

## Screenshots

| Groups (admin) | Group albums | Album |
|---|---|---|
| ![Groups](docs/screenshots/01-groups.jpg) | ![Albums](docs/screenshots/02-albums.jpg) | ![Album](docs/screenshots/03-album.jpg) |
| **Live Photo playing** | **Photo info** | **Nickname (auto, editable)** |
| ![Viewer](docs/screenshots/04-viewer.jpg) | ![Info](docs/screenshots/05-info.jpg) | ![Nickname](docs/screenshots/06-nickname.jpg) |
| **Group share links** | **List view** | |
| ![Links](docs/screenshots/07-links.jpg) | ![List](docs/screenshots/08-list.jpg) | |

**On a computer:** list view with details, dragging files in to upload.

![Desktop](docs/screenshots/09-desktop.jpg)

Screenshots use a demo instance with generated images and made-up names.

## Requirements

- A Linux server with systemd (tested on Ubuntu 26.04, 1 vCPU / 1 GB RAM).
- A domain or sub-domain pointing to the server.
- An **S3-compatible bucket** (tested with Linode Object Storage; AWS S3, Cloudflare R2, Wasabi, MinIO... should work)
  and an access key with read/write/delete/list rights. There is no local-disk storage mode.
- Go 1.26+ to build. Optional: `ffmpeg`/`ffprobe` for the H.264 copies.

Full instructions: **[docs/SETUP.md](docs/SETUP.md)**.

## Repository layout

```
src/cmd/mypic/          server (Go) + web app (src/cmd/mypic/web, embedded in the binary)
src/cmd/mypic-pull/     bulk download tool
src/internal/s3/        minimal S3 client (SigV4, presign, multipart)
config/*.example*       configuration templates
deploy/                 systemd unit, S3 CORS rules
docs/                   setup guide, screenshots
src/cmd/mypic/webtest/  browser-side tests (node:test)
```

## Tests

```sh
cd src
go vet ./... && go test ./...          # server
node --test cmd/mypic/webtest/*.test.mjs  # nickname / identity logic in the browser
```

## Third-party libraries (bundled in `src/cmd/mypic/web/vendor/`)

| Library | Use | License |
|---|---|---|
| [lightGallery](https://www.lightgalleryjs.com/) (core, zoom, thumbnail, video, fullscreen) | photo / video viewer | GPLv3 (commercial license available) |
| [libheif-js](https://github.com/catdad-experiments/libheif-js) 1.23.5 | HEIC decoding (WebAssembly) | LGPL-3.0 |
| [exifr](https://github.com/MikeKovarik/exifr) | EXIF reading | MIT |
| [hash-wasm](https://github.com/Daninet/hash-wasm) | SHA-256 in the browser | MIT |

Go dependencies: `modernc.org/sqlite` (pure Go SQLite), `golang.org/x/crypto/acme/autocert`.

## License

[GPL-3.0](LICENSE), because the bundled viewer (lightGallery) is distributed under GPLv3.
