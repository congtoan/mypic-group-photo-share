# Setup and operations

This guide installs MyPic on a fresh Linux server. It was written by doing exactly these steps on a clean
directory; if something here does not work for you, please open an issue.

- [1. What you need](#1-what-you-need)
- [2. S3 bucket](#2-s3-bucket)
- [3. Server: build](#3-server-build)
- [4. Configuration](#4-configuration)
- [5. First run and the admin link](#5-first-run-and-the-admin-link)
- [6. Run as a service with HTTPS](#6-run-as-a-service-with-https)
- [7. Using it](#7-using-it)
- [8. Backup and restore](#8-backup-and-restore)
- [9. Updating](#9-updating)
- [10. Reference](#10-reference)

## 1. What you need

| | Notes |
|---|---|
| Linux server with systemd | Tested: Ubuntu 26.04, 1 vCPU, 1 GB RAM. The service uses up to ~400 MB (ffmpeg included). |
| Go 1.26 or newer | Only to build. You can also build elsewhere and copy the binary. |
| Domain name | e.g. `mypic.example.com`, an **A/AAAA record** pointing to the server. |
| Port 443 open | Let's Encrypt validates over TLS-ALPN on 443 by default. Open it in the OS firewall (e.g. `ufw allow 443/tcp`) **and** in your provider's firewall, if any. |
| S3-compatible bucket + access key | Read, write, delete and list on that bucket. |
| `ffmpeg` / `ffprobe` (optional) | Creates H.264 copies of Live Photo / Motion Photo clips so they play in every browser. Without it, those clips still play in browsers that support HEVC. |

Important about the domain:

- If the domain is on **Cloudflare**, set the record to **DNS only** (grey cloud). Behind the Cloudflare proxy the
  TLS-ALPN challenge cannot reach the server and no certificate is issued.
- Nothing else may listen on port 443 (e.g. nginx). If you must keep another web server on 443, use the HTTP-01
  method instead (`listen_http: ":80"`, see [Reference](#10-reference)) or put MyPic behind your proxy using
  `listen_local` only.

## 2. S3 bucket

1. Create a bucket (any region). Keep it **private**; MyPic only hands out short-lived presigned URLs.
2. Create an access key limited to this bucket if your provider allows it (read, write, delete, list).
3. Choose a **prefix** for MyPic's objects, e.g. `_private/photos/`. Everything MyPic writes stays under it.
4. **Set CORS** on the bucket. Browsers upload directly to S3 (PUT) and read originals for HEIC decoding (GET),
   so the bucket must accept requests from your MyPic origin. Without this, uploads fail in the browser.

   A template is in [`deploy/s3-cors.xml`](../deploy/s3-cors.xml). Replace `https://mypic.example.com` with
   your address, then apply it, for example with `s3cmd`:

   ```sh
   s3cmd setcors deploy/s3-cors.xml s3://YOUR-BUCKET
   s3cmd info s3://YOUR-BUCKET        # check the CORS section
   ```

   With the AWS CLI, convert the same rules to JSON and use `aws s3api put-bucket-cors`.

## 3. Server: build

```sh
sudo apt install -y git ffmpeg            # ffmpeg is optional
# install Go 1.26+ from https://go.dev/dl/ or your distribution

sudo mkdir -p /opt/mypic && sudo chown "$USER" /opt/mypic
git clone https://github.com/congtoan/mypic-group-photo-share.git /opt/mypic
cd /opt/mypic/src
go build -o ../bin/mypic ./cmd/mypic
```

The web app (HTML/JS/CSS and the bundled libraries) is embedded in the binary; `bin/mypic` is all you run.

Optional, the bulk-download tool for users' PCs (offered on the admin "tools" page):

```sh
for t in windows/amd64 darwin/amd64 darwin/arm64 linux/amd64; do
  o=${t%/*}; a=${t#*/}; ext=; [ $o = windows ] && ext=.exe
  GOOS=$o GOARCH=$a go build -trimpath -ldflags="-s -w" -o ../bin/dl/mypic-pull-$o-$a$ext ./cmd/mypic-pull
done
```

## 4. Configuration

MyPic finds its files through `MYPIC_HOME` (default: the parent of the directory that contains the binary, i.e.
`/opt/mypic` for `/opt/mypic/bin/mypic`).

```
/opt/mypic
├── bin/mypic                 binary
├── bin/dl/                   mypic-pull downloads (optional)
├── config/config.json        settings            (you create it, from the example)
├── config/secrets/s3.env     S3 access key       (you create it, chmod 600)
├── config/secrets/app.json   session key + links (created automatically, chmod 600)
├── config/secrets/links.txt  readable list of links (generated, chmod 600)
└── data/                     mypic.db, mypic.log, autocert/ (created automatically)
```

```sh
cd /opt/mypic
cp config/config.example.json config/config.json
mkdir -p config/secrets data && chmod 700 config/secrets
cp config/s3.env.example config/secrets/s3.env && chmod 600 config/secrets/s3.env
```

Edit `config/config.json`:

```json
{
  "domain": "mypic.example.com",
  "listen_https": ":443",
  "listen_http": "",
  "listen_local": "127.0.0.1:8791",
  "acme_email": "",
  "s3": {
    "id": "main",
    "endpoint": "https://ap-south-1.linodeobjects.com",
    "region": "ap-south-1",
    "bucket": "your-bucket",
    "prefix": "_private/photos/",
    "workers": 8
  },
  "part_size": 16777216,
  "trash_purge_days": 0
}
```

Edit `config/secrets/s3.env`:

```sh
S3_ACCESS_KEY=...
S3_SECRET_KEY=...
```

## 5. First run and the admin link

Create the first **admin link** (this also creates `config/secrets/app.json` with a random session key):

```sh
cd /opt/mypic
bin/mypic link add admin admin
cat config/secrets/links.txt        # admin  admin  https://mypic.example.com/k/<token>
```

Try the server locally first (no HTTPS needed): set `"listen_https": ""` temporarily, run `bin/mypic serve`
and open `http://127.0.0.1:8791/k/<token>` (through an SSH tunnel if the server is remote:
`ssh -L 8791:127.0.0.1:8791 your-server`). Check the S3 connection with:

```sh
bin/mypic s3 ls        # lists objects under the prefix, grouped by folder and month
```

> Browser uploads need the bucket CORS to allow the origin you are using. The CORS template allows your
> public `https://` address; uploads from `http://127.0.0.1:8791` are refused by S3 unless you add that origin
> as well. Browsing works either way.

## 6. Run as a service with HTTPS

```sh
sudo cp deploy/mypic.service /etc/systemd/system/mypic.service
sudo nano /etc/systemd/system/mypic.service     # adjust paths and User= if needed
sudo systemctl daemon-reload
sudo systemctl enable --now mypic
systemctl status mypic
tail -f /opt/mypic/data/mypic.log
```

On the first HTTPS request, the certificate is obtained from Let's Encrypt and cached in `data/autocert/`.
Open `https://mypic.example.com/k/<token>` (your admin link). The link sets a login cookie valid for 400 days.

Binding to port 443 needs root or `CAP_NET_BIND_SERVICE` (the unit file grants it when run as a normal user).

## 7. Using it

As admin (UI labels are in Vietnamese; the original label is shown in quotes):

1. **＋** on the home page creates a **group** (name and colour).
2. Open the group, **⋯ → "Link của group" → "＋ Link mới"**, choose **"Thành viên"** (member) or
   **"Chỉ xem"** (view only), then **"Chia sẻ / sao chép"** (share / copy) and send it to the group.
   One link is shared by the whole group.
3. Members open the link and land directly in their group. Each browser gets a random nickname (e.g. "Happy Fox");
   tapping it at the top changes it. They create albums and upload ("＋ Tải lên", or drag and drop on a computer).
4. **⋯ → "Link quản trị"** manages links with full rights (keep them to yourself).
5. **⋯ → "Công cụ tải hàng loạt về PC"** offers `mypic-pull` to download everything to a PC.

Command-line equivalents:

```sh
bin/mypic link add <name> admin
bin/mypic link add <name> member <group id>
bin/mypic link add <name> viewer <group id>
bin/mypic link list
bin/mypic link del <name>          # revokes immediately
```

Deleting a group revokes its links and moves its albums into the admin-only **Archive** group
(album ⋯ → "move album to another group" brings them back).

`mypic-pull` on a PC:

```powershell
.\mypic-pull-windows-amd64.exe -url https://mypic.example.com -out D:\MyPic
# asks for the admin link or token; or set MYPIC_URL / MYPIC_TOKEN
# options: -group "Name"  -album "Name"  -j 8  -no-verify
```

## 8. Backup and restore

| What | Where | Backed up automatically? |
|---|---|---|
| Photos and videos | S3 (`o/`, `t/`, `p/`, `m/`, `h/`) | it is the storage; use your provider's versioning/replication if you want copies |
| Database (groups, albums, names, EXIF) | `data/mypic.db` | **yes**, daily to `db/mypic-YYYY-MM-DD.db` in the bucket, 30 kept |
| Links and session key | `config/secrets/app.json` | **no**: keep your own copy |
| S3 key, settings | `config/secrets/s3.env`, `config/config.json` | **no**: keep your own copy |
| TLS certificate | `data/autocert/` | not needed, it is re-issued automatically |

Restore the database:

```sh
sudo systemctl stop mypic
cd /opt/mypic/data
mv mypic.db mypic.db.old; rm -f mypic.db-wal mypic.db-shm
# download db/mypic-YYYY-MM-DD.db from the bucket (s3cmd get / aws s3 cp / provider console) to data/mypic.db
sudo systemctl start mypic
```

Without `app.json` the old links stop working; create new ones with `bin/mypic link add`.

## 9. Updating

```sh
cd /opt/mypic && git pull
cd src && go build -o ../bin/mypic ./cmd/mypic
sudo systemctl restart mypic
```

The database schema is created on start. Uploads in progress resume when users pick the same files again.

## 10. Reference

### `config/config.json`

| Key | Meaning |
|---|---|
| `domain` | Public host name. Used for the certificate and for links. |
| `listen_https` | HTTPS address with automatic Let's Encrypt (`":443"`). Empty = no HTTPS listener. |
| `listen_http` | Optional HTTP address (`":80"`) for the ACME HTTP-01 challenge and redirect to HTTPS. Empty = off. |
| `listen_local` | Plain HTTP for local testing or a reverse proxy (`"127.0.0.1:8791"`). Empty = off. |
| `acme_email` | Optional e-mail for Let's Encrypt notices. |
| `s3.endpoint`, `s3.region`, `s3.bucket` | S3-compatible endpoint (path-style URLs). |
| `s3.prefix` | Folder inside the bucket for everything MyPic writes, ending with `/`. |
| `s3.workers` | Parallel S3 operations for internal jobs. |
| `part_size` | Multipart chunk size in bytes (default 16 MiB). Files larger than this are uploaded in parts. |
| `trash_purge_days` | Delete trashed items permanently after N days. `0` = never (admin purges by hand). |
| `demo_link` | Optional. Name of a member link (of an open group with a quota) shown publicly as "Try the demo group" on the intro page. Empty = no demo button. |

Group settings (admin, group ⋯ → edit): **storage quota** in GB (0 = unlimited) and **open group** (members may
delete anyone's uploads; deleting is permanent). A public demo group is an open group with a quota.

### Roles

| | admin | member | viewer |
|---|---|---|---|
| See groups | all, incl. Archive | own group | own group |
| Create / edit / delete groups, manage links | ✓ | | |
| Upload, create / rename albums, move photos | ✓ | ✓ | |
| Delete empty album | ✓ | ✓ | |
| Move to trash / restore | any photo | **own uploads only** | |
| Delete permanently | ✓ | | |
| View, download, ZIP | ✓ | ✓ | ✓ |

"Own uploads" are recognised by an anonymous id kept in the browser (localStorage `mpDevice`), separate from the
nickname (`mpName`, editable; the latest nickname per id is kept in the `people` table and shown on all of that
person's uploads). Neither is a login: access is decided only by the share link. If a member clears the browser data or
switches phones, the admin can still delete their older photos.

### Background jobs

| Job | When |
|---|---|
| SHA-256 verification of every upload | right after upload |
| Motion Photo detection and video extraction (images up to 48 MB) | after verification |
| H.264 copy of HEVC live/motion clips (`ffmpeg`, 1 thread, low priority, long side ≤ 1280 px) | after extraction |
| Database backup to S3 (30 kept) | hourly check, once per day |
| Clean up abandoned uploads (> 3 days) | hourly |

### Troubleshooting

| Symptom | Check |
|---|---|
| Uploads fail at "sending" | Bucket CORS (section 2) must allow your exact origin, including `https://`. |
| No certificate / browser TLS error | DNS points to the server, not proxied; port 443 open in OS and provider firewall; nothing else on 443. See `data/mypic.log`. |
| HEIC shows only a file icon | The page decodes it on first view (needs a modern browser with WebAssembly); wait a few seconds. |
| Live/motion clip does not play | Install `ffmpeg` so H.264 copies are made; existing items are processed automatically. |
| "You need to open this with a shared link" | The link was revoked, or cookies are blocked. |
