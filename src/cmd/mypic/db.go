package main

import (
	"database/sql"
	"log"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

var db *sql.DB

// Group: mỗi nhóm bạn một group, có link riêng (thành viên / chỉ xem). Mỗi album thuộc đúng 1 group.
// Group "Lưu trữ" (archive=1): chỉ admin thấy; xóa group thì album của nó chuyển vào đây.
const schema = `
CREATE TABLE IF NOT EXISTS grp(
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  color TEXT NOT NULL DEFAULT '',
  archive INTEGER NOT NULL DEFAULT 0,
  quota INTEGER NOT NULL DEFAULT 0, -- giới hạn dung lượng (byte), 0 = không giới hạn
  open INTEGER NOT NULL DEFAULT 0,  -- group mở (vd. Demo): thành viên xóa được ảnh của nhau, xóa là xóa hẳn
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS albums(
  id INTEGER PRIMARY KEY,
  group_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE(group_id, name)
);
CREATE TABLE IF NOT EXISTS items(
  id TEXT PRIMARY KEY,
  album_id INTEGER NOT NULL,
  ym TEXT NOT NULL,                -- yyyy-mm lúc upload: thư mục con trên S3 (o/<ym>/<id>/..., t/<ym>/<id>.jpg ...)
  kind TEXT NOT NULL,              -- image | video
  filename TEXT NOT NULL,
  s3key TEXT NOT NULL,
  size INTEGER NOT NULL,
  mime TEXT NOT NULL DEFAULT '',
  last_modified INTEGER NOT NULL DEFAULT 0,
  sha256 TEXT NOT NULL DEFAULT '', -- do trình duyệt tính trên file gốc
  verified INTEGER NOT NULL DEFAULT 0, -- 1 = server đọc lại từ S3 khớp sha256; -1 = lệch
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  duration REAL NOT NULL DEFAULT 0,
  taken_at INTEGER NOT NULL DEFAULT 0, -- unix giây (EXIF / metadata video), 0 = không rõ
  exif TEXT NOT NULL DEFAULT '{}',
  has_thumb INTEGER NOT NULL DEFAULT 0,
  has_preview INTEGER NOT NULL DEFAULT 0,
  live_id TEXT NOT NULL DEFAULT '',   -- Apple content identifier (Live Photo)
  live_video TEXT NOT NULL DEFAULT '', -- trên ảnh: id video đi kèm
  live_of TEXT NOT NULL DEFAULT '',    -- trên video: id ảnh (ẩn khỏi lưới)
  status TEXT NOT NULL,                -- uploading | ready | trashed
  upload_id TEXT NOT NULL DEFAULT '',
  multipart INTEGER NOT NULL DEFAULT 0,
  uploader TEXT NOT NULL DEFAULT '',   -- tên người gửi (hỏi lần đầu, lưu trên máy họ)
  device TEXT NOT NULL DEFAULT '',     -- id ngẫu nhiên của trình duyệt: ai được xóa ảnh của mình
  link TEXT NOT NULL DEFAULT '',       -- tên link đã dùng để upload
  created_at INTEGER NOT NULL,
  trashed_at INTEGER NOT NULL DEFAULT 0,
  motion INTEGER NOT NULL DEFAULT 0,   -- Motion Photo: >0 dung lượng video nhúng đã cắt, -1 không có, 0 chưa kiểm
  play INTEGER NOT NULL DEFAULT 0      -- bản H.264: >0 dung lượng, -1 không cần, 0 chưa xử lý
);
CREATE INDEX IF NOT EXISTS albums_group ON albums(group_id);
CREATE INDEX IF NOT EXISTS items_album ON items(album_id, status);
CREATE INDEX IF NOT EXISTS items_live ON items(live_id);
CREATE INDEX IF NOT EXISTS items_fp ON items(filename, size);
-- biệt danh hiện tại của từng người dùng ẩn danh (id = items.device). Đổi biệt danh chỉ sửa dòng này;
-- items.uploader giữ tên lúc upload, chỉ dùng khi chưa có dòng ở đây.
CREATE TABLE IF NOT EXISTS people(
  device TEXT PRIMARY KEY,
  nickname TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
`

const archiveName = "Lưu trữ"

var archiveGroup int64

func openDB() {
	var err error
	db, err = sql.Open("sqlite", filepath.Join(home, "data/mypic.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		log.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		log.Fatalf("schema: %v", err)
	}
	db.Exec(`ALTER TABLE grp ADD COLUMN quota INTEGER NOT NULL DEFAULT 0`) // database cũ; đã có cột thì lỗi, bỏ qua
	db.Exec(`ALTER TABLE grp ADD COLUMN open INTEGER NOT NULL DEFAULT 0`)
	if db.QueryRow(`SELECT id FROM grp WHERE archive=1`).Scan(&archiveGroup) != nil {
		res, err := db.Exec(`INSERT INTO grp(name, color, archive, created_at) VALUES(?, '#8e8e93', 1, ?)`, archiveName, time.Now().Unix())
		if err != nil {
			log.Fatalf("tạo group lưu trữ: %v", err)
		}
		archiveGroup, _ = res.LastInsertId()
	}
}

type Item struct {
	ID           string  `json:"id"`
	AlbumID      int64   `json:"album_id"`
	YM           string  `json:"-"`
	Kind         string  `json:"kind"`
	Filename     string  `json:"filename"`
	S3Key        string  `json:"-"`
	Size         int64   `json:"size"`
	Mime         string  `json:"mime"`
	LastModified int64   `json:"-"`
	SHA256       string  `json:"sha256"`
	Verified     int     `json:"verified"`
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	Duration     float64 `json:"duration"`
	TakenAt      int64   `json:"taken_at"`
	Exif         string  `json:"-"`
	HasThumb     bool    `json:"-"`
	HasPreview   bool    `json:"-"`
	LiveID       string  `json:"-"`
	LiveVideo    string  `json:"-"`
	LiveOf       string  `json:"-"`
	Status       string  `json:"status"`
	UploadID     string  `json:"-"`
	Multipart    bool    `json:"-"`
	Uploader     string  `json:"uploader"`
	Device       string  `json:"-"`
	Link         string  `json:"-"`
	CreatedAt    int64   `json:"created_at"`
	TrashedAt    int64   `json:"trashed_at,omitempty"`
	Motion       int64   `json:"-"`
	Play         int64   `json:"-"`
}

const itemCols = `id, album_id, ym, kind, filename, s3key, size, mime, last_modified, sha256, verified, width, height,
 duration, taken_at, exif, has_thumb, has_preview, live_id, live_video, live_of, status, upload_id, multipart,
 uploader, device, link, created_at, trashed_at, motion, play`

type scanner interface{ Scan(...any) error }

func scanItem(r scanner) (*Item, error) {
	var it Item
	err := r.Scan(&it.ID, &it.AlbumID, &it.YM, &it.Kind, &it.Filename, &it.S3Key, &it.Size, &it.Mime, &it.LastModified,
		&it.SHA256, &it.Verified, &it.Width, &it.Height, &it.Duration, &it.TakenAt, &it.Exif, &it.HasThumb,
		&it.HasPreview, &it.LiveID, &it.LiveVideo, &it.LiveOf, &it.Status, &it.UploadID, &it.Multipart,
		&it.Uploader, &it.Device, &it.Link, &it.CreatedAt, &it.TrashedAt, &it.Motion, &it.Play)
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func getItem(id string) (*Item, error) {
	return scanItem(db.QueryRow(`SELECT `+itemCols+` FROM items WHERE id=?`, id))
}

func queryItems(where string, args ...any) ([]*Item, error) {
	rows, err := db.Query(`SELECT `+itemCols+` FROM items WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ---------- khóa S3: <prefix><loại>/<yyyy-mm>/<id>...
// o/<ym>/<id>/<tên gốc>   file gốc
// t/<ym>/<id>.jpg         thumbnail 640px
// p/<ym>/<id>.jpg         bản xem 2560px
// m/<ym>/<id>.mp4         video cắt từ Motion Photo
// h/<ym>/<id>.mp4         bản phát H.264
// db/mypic-<ngày>.db      sao lưu database (giữ 30 bản)

func objKey(kind string, it *Item, ext string) string {
	return cfg.S3.Prefix + kind + "/" + it.YM + "/" + it.ID + ext
}
func origKey(it *Item) string    { return cfg.S3.Prefix + "o/" + it.YM + "/" + it.ID + "/" + it.Filename }
func thumbKey(it *Item) string   { return objKey("t", it, ".jpg") }
func previewKey(it *Item) string { return objKey("p", it, ".jpg") }
func motionKey(it *Item) string  { return objKey("m", it, ".mp4") }
func playKey(it *Item) string    { return objKey("h", it, ".mp4") }
