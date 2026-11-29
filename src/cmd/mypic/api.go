package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func api(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me", needRole("", apiMe))
	// group + link: chỉ admin
	mux.HandleFunc("GET /api/groups", needRole("admin", apiGroups))
	mux.HandleFunc("POST /api/groups", needRole("admin", apiGroupCreate))
	mux.HandleFunc("POST /api/groups/update", needRole("admin", apiGroupUpdate))
	mux.HandleFunc("POST /api/groups/delete", needRole("admin", apiGroupDelete))
	mux.HandleFunc("GET /api/links", needRole("admin", apiLinks))
	mux.HandleFunc("POST /api/links", needRole("admin", apiLinkCreate))
	mux.HandleFunc("POST /api/links/delete", needRole("admin", apiLinkDelete))
	// album
	mux.HandleFunc("GET /api/albums", needRole("", apiAlbums))
	mux.HandleFunc("POST /api/albums", needRole("", needWrite(apiAlbumCreate)))
	mux.HandleFunc("POST /api/albums/rename", needRole("", needWrite(apiAlbumRename)))
	mux.HandleFunc("POST /api/albums/delete", needRole("", needWrite(apiAlbumDelete)))
	mux.HandleFunc("POST /api/albums/move", needRole("admin", apiAlbumMove))
	// ảnh
	mux.HandleFunc("GET /api/items", needRole("", apiItems))
	mux.HandleFunc("POST /api/items/move", needRole("", needWrite(apiItemsMove)))
	mux.HandleFunc("POST /api/items/trash", needRole("", needWrite(apiItemsTrash)))
	mux.HandleFunc("POST /api/items/restore", needRole("", needWrite(apiItemsRestore)))
	mux.HandleFunc("POST /api/items/purge", needRole("admin", apiItemsPurge))
	mux.HandleFunc("POST /api/items/derive", needRole("", apiDerive))
	mux.HandleFunc("POST /api/items/derived", needRole("", apiDerived))
	// upload
	mux.HandleFunc("POST /api/upload/init", needRole("", needWrite(apiUploadInit)))
	mux.HandleFunc("POST /api/upload/parts", needRole("", needWrite(apiUploadParts)))
	mux.HandleFunc("POST /api/upload/complete", needRole("", needWrite(apiUploadComplete)))
	mux.HandleFunc("POST /api/upload/abort", needRole("", needWrite(apiUploadAbort)))
	// tải về
	mux.HandleFunc("GET /api/zip", needRole("", apiZip))
	mux.HandleFunc("GET /api/export", needRole("admin", apiExport))
}

func readJSON(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func apiMe(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	gn, gc, _ := groupInfo(u.Group)
	jsonOut(w, map[string]any{"name": u.Name, "role": u.Role, "person": u.Person, "group": u.Group,
		"group_name": gn, "color": gc, "part_size": cfg.PartSize, "demo": cfg.DemoLink != "" && u.Name == cfg.DemoLink})
}

// ---------- URL đã ký

// Mốc ký cố định theo ngày UTC: URL không đổi trong ngày nên trình duyệt cache được.
func signEpoch() time.Time { return time.Now().UTC().Truncate(24 * time.Hour) }

const signTTL = 48 * time.Hour

func urlGet(key string, extra map[string]string) string {
	return s3c.Presign(http.MethodGet, key, extra, signEpoch(), signTTL)
}

func dispo(kind, name string) string {
	// RFC 6266: filename ASCII dự phòng + filename* UTF-8
	ascii := strings.Map(func(r rune) rune {
		if r < 32 || r > 126 || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return kind + `; filename="` + ascii + `"; filename*=UTF-8''` + url.PathEscape(name)
}

type itemOut struct {
	*Item
	Thumb     string         `json:"thumb,omitempty"`
	Preview   string         `json:"preview,omitempty"`
	View      string         `json:"view"`     // file gốc, inline (video phát trực tiếp)
	Download  string         `json:"download"` // file gốc, attachment
	Live      *liveOut       `json:"live,omitempty"`
	ExifObj   map[string]any `json:"exif"`
	Mine      bool           `json:"mine"`       // ảnh do chính người đang xem gửi
	CanDelete bool           `json:"can_delete"` // được xóa (của mình, hoặc group mở)
}

type liveOut struct {
	ID       string `json:"id"`
	View     string `json:"view"`
	Download string `json:"download"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	Embedded bool   `json:"embedded,omitempty"` // Motion Photo: video nằm trong file ảnh
}

func viewType(it *Item) string {
	// .mov của iPhone là ISO-BMFF: báo video/mp4 để Chrome chịu phát (file vẫn nguyên gốc)
	if it.Kind == "video" && (it.Mime == "video/quicktime" || strings.HasSuffix(strings.ToLower(it.Filename), ".mov")) {
		return "video/mp4"
	}
	return it.Mime
}

var cache2d = map[string]string{"response-cache-control": "private, max-age=172800"}

func out(it *Item) itemOut {
	o := itemOut{Item: it}
	if it.HasThumb {
		o.Thumb = urlGet(thumbKey(it), cache2d)
	}
	if it.HasPreview {
		o.Preview = urlGet(previewKey(it), cache2d)
	}
	q := map[string]string{"response-content-disposition": dispo("inline", it.Filename)}
	if vt := viewType(it); vt != "" {
		q["response-content-type"] = vt
	}
	o.View = urlGet(it.S3Key, q)
	o.Download = urlGet(it.S3Key, map[string]string{"response-content-disposition": dispo("attachment", it.Filename)})
	json.Unmarshal([]byte(it.Exif), &o.ExifObj)
	return o
}

// ---------- album

type albumOut struct {
	ID      int64  `json:"id"`
	GroupID int64  `json:"group_id"`
	Name    string `json:"name"`
	Count   int    `json:"count"`
	Size    int64  `json:"size"`
	Cover   string `json:"cover,omitempty"`
	Updated int64  `json:"updated"`
	By      string `json:"created_by,omitempty"`
}

// GET /api/albums[?group=]: album của group đang xem + số mục trong thùng rác (của mình, admin: tất cả).
func apiAlbums(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	g, ok := u.reqGroup(r)
	if !ok {
		jsonErr(w, 404, "không có group")
		return
	}
	rows, err := db.Query(`
SELECT a.id, a.group_id, a.name, a.created_by, a.created_at,
  (SELECT COUNT(*) FROM items i WHERE i.album_id=a.id AND i.status='ready' AND i.live_of=''),
  (SELECT COALESCE(SUM(size),0) FROM items i WHERE i.album_id=a.id AND i.status='ready'),
  (SELECT COALESCE(MAX(created_at),0) FROM items i WHERE i.album_id=a.id AND i.status='ready'),
  (SELECT id || '|' || ym FROM items i WHERE i.album_id=a.id AND i.status='ready' AND i.has_thumb=1 AND i.live_of=''
     ORDER BY created_at DESC LIMIT 1)
FROM albums a WHERE a.group_id=? ORDER BY a.name COLLATE NOCASE`, g)
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	list := []albumOut{}
	for rows.Next() {
		var a albumOut
		var created int64
		var cover sql.NullString
		rows.Scan(&a.ID, &a.GroupID, &a.Name, &a.By, &created, &a.Count, &a.Size, &a.Updated, &cover)
		if a.Updated == 0 {
			a.Updated = created
		}
		if id, ym, ok := strings.Cut(cover.String, "|"); ok {
			a.Cover = coverURL(id, ym)
		}
		list = append(list, a)
	}
	rows.Close()
	var trash int
	if u.canWrite() {
		db.QueryRow(`SELECT COUNT(*) FROM items i JOIN albums a ON a.id=i.album_id
 WHERE a.group_id=? AND i.status='trashed' AND i.live_of='' AND (?=1 OR i.device=?)`, g, b2i(u.admin()), u.Device).Scan(&trash)
	}
	jsonOut(w, map[string]any{"albums": list, "trash": trash, "group": groupMeta(g)})
}

func cleanName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return -1
		}
		return r
	}, s))
	if len([]rune(s)) > 100 {
		s = string([]rune(s)[:100])
	}
	return s
}

func apiAlbumCreate(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		Name    string
		GroupID int64 `json:"group_id"`
	}
	if readJSON(r, &in) != nil || cleanName(in.Name) == "" {
		jsonErr(w, 400, "tên album trống")
		return
	}
	g := u.Group
	if u.admin() {
		g = in.GroupID
	}
	if !u.okGroup(g) {
		jsonErr(w, 404, "không có group")
		return
	}
	res, err := db.Exec(`INSERT INTO albums(group_id, name, created_by, created_at) VALUES(?, ?, ?, ?)`, g, cleanName(in.Name), u.who(), time.Now().Unix())
	if err != nil {
		jsonErr(w, 409, "group đã có album tên này")
		return
	}
	id, _ := res.LastInsertId()
	jsonOut(w, map[string]any{"id": id})
}

func apiAlbumRename(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		ID   int64
		Name string
	}
	if readJSON(r, &in) != nil || cleanName(in.Name) == "" {
		jsonErr(w, 400, "tên album trống")
		return
	}
	if !u.okAlbum(in.ID) {
		jsonErr(w, 404, "không có album")
		return
	}
	if _, err := db.Exec(`UPDATE albums SET name=? WHERE id=?`, cleanName(in.Name), in.ID); err != nil {
		jsonErr(w, 409, "group đã có album tên này")
		return
	}
	jsonOut(w, map[string]any{"ok": true})
}

// Chỉ xóa được album rỗng (kể cả thùng rác).
func apiAlbumDelete(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct{ ID int64 }
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	if !u.okAlbum(in.ID) {
		jsonErr(w, 404, "không có album")
		return
	}
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM items WHERE album_id=?`, in.ID).Scan(&n)
	if n > 0 {
		jsonErr(w, 409, "album còn ảnh (kể cả trong thùng rác)")
		return
	}
	db.Exec(`DELETE FROM albums WHERE id=?`, in.ID)
	jsonOut(w, map[string]any{"ok": true})
}

// Admin: chuyển cả album sang group khác (vd. lấy album từ "Lưu trữ" ra).
func apiAlbumMove(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		ID      int64
		GroupID int64 `json:"group_id"`
	}
	if readJSON(r, &in) != nil || !u.okAlbum(in.ID) || !u.okGroup(in.GroupID) {
		jsonErr(w, 404, "không có album / group")
		return
	}
	if _, err := db.Exec(`UPDATE albums SET group_id=? WHERE id=?`, in.GroupID, in.ID); err != nil {
		jsonErr(w, 409, "group đích đã có album tên này, đổi tên trước")
		return
	}
	jsonOut(w, map[string]any{"ok": true})
}

// ---------- item

func apiItems(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var items []*Item
	var err error
	extra := map[string]any{}
	if r.URL.Query().Get("trash") == "1" {
		g, ok := u.reqGroup(r)
		if !ok {
			jsonErr(w, 404, "không có group")
			return
		}
		if !u.canWrite() {
			jsonOut(w, map[string]any{"items": []itemOut{}})
			return
		}
		items, err = queryItems(`status='trashed' AND album_id IN (SELECT id FROM albums WHERE group_id=?) AND (?=1 OR device=?)
 ORDER BY trashed_at DESC`, g, b2i(u.admin()), u.Device)
	} else {
		aid, _ := strconv.ParseInt(r.URL.Query().Get("album"), 10, 64)
		if !u.okAlbum(aid) {
			jsonErr(w, 404, "không có album")
			return
		}
		items, err = queryItems(`album_id=? AND status='ready' ORDER BY CASE WHEN taken_at>0 THEN taken_at ELSE created_at END DESC, filename`, aid)
		var a albumOut
		db.QueryRow(`SELECT id, group_id, name, created_by FROM albums WHERE id=?`, aid).Scan(&a.ID, &a.GroupID, &a.Name, &a.By)
		extra["album"] = a
		extra["group"] = groupMeta(a.GroupID)
	}
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	applyNicknames(items) // hiện biệt danh mới nhất của người gửi
	byID := map[string]*Item{}
	for _, it := range items {
		byID[it.ID] = it
	}
	list := []itemOut{}
	for _, it := range items {
		if it.LiveOf != "" && byID[it.LiveOf] != nil {
			continue // video của Live Photo: đi kèm ảnh, không hiện riêng
		}
		o := out(it)
		o.Mine = u.canWrite() && u.ownItem(it)
		o.CanDelete = u.canDelete(it)
		if it.LiveVideo != "" {
			v := byID[it.LiveVideo]
			if v == nil {
				v, _ = getItem(it.LiveVideo)
			}
			if v != nil && v.Status == it.Status {
				vo := out(v)
				if v.Play > 0 { // bản H.264: trình duyệt nào cũng phát được
					vo.View = urlGet(playKey(v), map[string]string{"response-content-type": "video/mp4", "response-cache-control": "private, max-age=172800"})
				}
				o.Live = &liveOut{ID: v.ID, View: vo.View, Download: vo.Download, Filename: v.Filename, Size: v.Size}
			}
		}
		if o.Live == nil && it.Motion > 0 {
			base := strings.TrimSuffix(it.Filename, path.Ext(it.Filename))
			mk := motionKey(it)
			if it.Play > 0 {
				mk = playKey(it)
			}
			o.Live = &liveOut{ID: it.ID, Filename: base + "_motion.mp4", Size: it.Motion, Embedded: true,
				View:     urlGet(mk, map[string]string{"response-content-type": "video/mp4", "response-cache-control": "private, max-age=172800"}),
				Download: urlGet(motionKey(it), map[string]string{"response-content-disposition": dispo("attachment", base+"_motion.mp4")})}
		}
		list = append(list, o)
	}
	extra["items"] = list
	jsonOut(w, extra)
}

// withLive: thêm video đi kèm của Live Photo vào danh sách id.
func withLive(ids []string) []string {
	seen := map[string]bool{}
	var res []string
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		res = append(res, id)
		var lv string
		db.QueryRow(`SELECT live_video FROM items WHERE id=?`, id).Scan(&lv)
		if lv != "" && !seen[lv] {
			seen[lv] = true
			res = append(res, lv)
		}
	}
	return res
}

// Chuyển ảnh giữa các album trong cùng group (admin: mọi album).
func apiItemsMove(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		IDs     []string
		AlbumID int64 `json:"album_id"`
	}
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	if !u.okAlbum(in.AlbumID) {
		jsonErr(w, 404, "không có album")
		return
	}
	ids, skipped := u.pickItems(in.IDs, false)
	for _, id := range ids {
		db.Exec(`UPDATE items SET album_id=? WHERE id=?`, in.AlbumID, id)
	}
	jsonOut(w, map[string]any{"ok": true, "n": len(ids), "skipped": skipped})
}

// Thùng rác: thành viên chỉ xóa / khôi phục được ảnh của mình.
// Group mở (vd. Demo): xóa được ảnh của bất kỳ ai và xóa là XÓA HẲN khỏi S3, để có chỗ cho ảnh mới.
func apiItemsTrash(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct{ IDs []string }
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	ids, skipped := u.pickItems(in.IDs, true)
	now := time.Now().Unix()
	purged := 0
	for _, id := range ids {
		it, err := getItem(id)
		if err != nil || it.Status != "ready" {
			continue
		}
		if itemGroupOpen(it) {
			if err := purgeItem(it); err != nil {
				jsonErr(w, 502, err.Error())
				return
			}
			purged++
			log.Printf("open-group delete %s %s by %s [%s]", it.ID, it.Filename, u.who(), u.Name)
			continue
		}
		db.Exec(`UPDATE items SET status='trashed', trashed_at=? WHERE id=? AND status='ready'`, now, id)
	}
	jsonOut(w, map[string]any{"ok": true, "n": len(ids), "purged": purged, "skipped": skipped})
}

func apiItemsRestore(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct{ IDs []string }
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	ids, skipped := u.pickItems(in.IDs, true)
	for _, id := range ids {
		db.Exec(`UPDATE items SET status='ready', trashed_at=0 WHERE id=? AND status='trashed'`, id)
	}
	jsonOut(w, map[string]any{"ok": true, "n": len(ids), "skipped": skipped})
}

// Xóa hẳn (chỉ admin, chỉ item đang trong thùng rác).
func apiItemsPurge(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct{ IDs []string }
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	n := 0
	for _, id := range withLive(in.IDs) {
		it, err := getItem(id)
		if err != nil || it.Status != "trashed" {
			continue
		}
		if err := purgeItem(it); err != nil {
			jsonErr(w, 502, err.Error())
			return
		}
		n++
	}
	jsonOut(w, map[string]any{"purged": n})
}

func purgeItem(it *Item) error {
	keys := []string{it.S3Key, thumbKey(it), previewKey(it), motionKey(it), playKey(it)}
	failed, err := s3c.DeleteMany(bg, keys)
	if err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("xóa S3 lỗi: %v", failed)
	}
	_, err = db.Exec(`DELETE FROM items WHERE id=?`, it.ID)
	log.Printf("purge %s %s (%d byte)", it.ID, it.Filename, it.Size)
	return err
}

// ---------- upload

func newID() string {
	// thời gian (sắp xếp được) + ngẫu nhiên
	return strconv.FormatInt(time.Now().UnixMilli(), 36) + randHex(5)
}

func safeFilename(s string) string {
	s = path.Base(strings.ReplaceAll(s, "\\", "/"))
	s = cleanName(s)
	if s == "" || s == "." || s == ".." {
		s = "file"
	}
	return s
}

func kindOf(mime, name string) string {
	ext := strings.ToLower(path.Ext(name))
	if strings.HasPrefix(mime, "video/") || ext == ".mov" || ext == ".mp4" || ext == ".m4v" {
		return "video"
	}
	return "image"
}

type initIn struct {
	AlbumID      int64  `json:"album_id"`
	Filename     string `json:"filename"`
	Size         int64  `json:"size"`
	Mime         string `json:"mime"`
	LastModified int64  `json:"last_modified"`
	Force        bool   `json:"force"` // upload dù đã có file trùng tên + dung lượng
}

func apiUploadInit(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in initIn
	if readJSON(r, &in) != nil || in.Size <= 0 {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	if in.Size > 50<<30 {
		jsonErr(w, 413, "file quá lớn (tối đa 50 GB)")
		return
	}
	g, ok := albumGroup(in.AlbumID)
	if !ok || !u.okAlbum(in.AlbumID) {
		jsonErr(w, 404, "không có album")
		return
	}
	name := safeFilename(in.Filename)
	pres := func(it *Item) map[string]any {
		return map[string]any{
			"thumb_put":   s3c.Presign(http.MethodPut, thumbKey(it), nil, time.Now(), 6*time.Hour),
			"preview_put": s3c.Presign(http.MethodPut, previewKey(it), nil, time.Now(), 6*time.Hour),
		}
	}
	// Trùng: cùng tên + dung lượng đã có trong group (không tính thùng rác)
	if !in.Force {
		if dup, _ := queryItems(`filename=? AND size=? AND status='ready' AND album_id IN (SELECT id FROM albums WHERE group_id=?) LIMIT 1`,
			name, in.Size, g); len(dup) > 0 {
			jsonOut(w, map[string]any{"duplicate": true, "id": dup[0].ID})
			return
		}
	}
	// Tiếp tục upload dở (multipart) của cùng file, cùng thiết bị
	if prev, _ := queryItems(`filename=? AND size=? AND last_modified=? AND status='uploading' AND multipart=1 AND link=? AND device=?
 ORDER BY created_at DESC LIMIT 1`, name, in.Size, in.LastModified, u.Name, u.Device); len(prev) > 0 {
		it := prev[0]
		parts, err := s3c.ListParts(bg, it.S3Key, it.UploadID)
		if err == nil {
			done := []int{}
			for _, p := range parts {
				if p.Size == partLen(it.Size, p.Number) {
					done = append(done, p.Number)
				}
			}
			db.Exec(`UPDATE items SET album_id=? WHERE id=?`, in.AlbumID, it.ID)
			res := pres(it)
			res["id"], res["mode"], res["part_size"], res["done_parts"] = it.ID, "multi", cfg.PartSize, done
			jsonOut(w, res)
			return
		}
		db.Exec(`DELETE FROM items WHERE id=?`, it.ID) // upload cũ không còn trên S3
	}

	// giới hạn dung lượng của group (vd. Group Demo 2 GB)
	if s := groupSettings(g); s.Quota > 0 {
		if used := groupUsed(g); used+in.Size > s.Quota {
			jsonErr(w, 413, fmt.Sprintf("Group đã đầy: đang dùng %s / %s. Xóa bớt ảnh, video để có chỗ.", humanBytes(used), humanBytes(s.Quota)))
			return
		}
	}
	it := &Item{ID: newID(), AlbumID: in.AlbumID, YM: time.Now().Format("2006-01"), Filename: name, Size: in.Size, Mime: in.Mime,
		LastModified: in.LastModified, Kind: kindOf(in.Mime, name), Uploader: u.who(), Device: u.Device, Link: u.Name, Status: "uploading"}
	it.S3Key = origKey(it)
	res := pres(it)
	res["id"] = it.ID
	if in.Size > cfg.PartSize {
		uid, err := s3c.CreateMultipart(bg, it.S3Key, in.Mime)
		if err != nil {
			jsonErr(w, 502, err.Error())
			return
		}
		it.UploadID, it.Multipart = uid, true
		res["mode"], res["part_size"], res["done_parts"] = "multi", cfg.PartSize, []int{}
	} else {
		res["mode"] = "single"
		res["put"] = s3c.Presign(http.MethodPut, it.S3Key, nil, time.Now(), 6*time.Hour)
	}
	_, err := db.Exec(`INSERT INTO items(id, album_id, ym, kind, filename, s3key, size, mime, last_modified, status, upload_id, multipart,
 uploader, device, link, created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, it.ID, it.AlbumID, it.YM, it.Kind, it.Filename, it.S3Key,
		it.Size, it.Mime, it.LastModified, it.Status, it.UploadID, it.Multipart, it.Uploader, it.Device, it.Link, time.Now().Unix())
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	jsonOut(w, res)
}

func numParts(size int64) int { return int((size + cfg.PartSize - 1) / cfg.PartSize) }

func partLen(size int64, n int) int64 {
	if n < numParts(size) {
		return cfg.PartSize
	}
	return size - int64(n-1)*cfg.PartSize
}

func apiUploadParts(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		ID    string
		Parts []int
	}
	if readJSON(r, &in) != nil || len(in.Parts) > 200 {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	it, err := getItem(in.ID)
	if err != nil || it.Status != "uploading" || !it.Multipart || !u.okAlbum(it.AlbumID) {
		jsonErr(w, 404, "không có upload")
		return
	}
	urls := map[int]string{}
	for _, n := range in.Parts {
		if n < 1 || n > numParts(it.Size) {
			continue
		}
		urls[n] = s3c.Presign(http.MethodPut, it.S3Key, map[string]string{"partNumber": strconv.Itoa(n), "uploadId": it.UploadID}, time.Now(), 6*time.Hour)
	}
	jsonOut(w, map[string]any{"urls": urls})
}

type completeIn struct {
	ID         string         `json:"id"`
	SHA256     string         `json:"sha256"`
	Width      int            `json:"width"`
	Height     int            `json:"height"`
	Duration   float64        `json:"duration"`
	TakenAt    int64          `json:"taken_at"`
	Exif       map[string]any `json:"exif"`
	HasThumb   bool           `json:"has_thumb"`
	HasPreview bool           `json:"has_preview"`
	LiveID     string         `json:"live_id"`
}

func apiUploadComplete(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in completeIn
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	it, err := getItem(in.ID)
	if err != nil || it.Status != "uploading" || !u.okAlbum(it.AlbumID) {
		jsonErr(w, 404, "không có upload")
		return
	}
	if it.Multipart {
		parts, err := s3c.ListParts(bg, it.S3Key, it.UploadID)
		if err != nil {
			jsonErr(w, 502, err.Error())
			return
		}
		want := numParts(it.Size)
		if len(parts) != want {
			jsonErr(w, 409, fmt.Sprintf("thiếu phần: có %d/%d", len(parts), want))
			return
		}
		for i, p := range parts {
			if p.Number != i+1 || p.Size != partLen(it.Size, p.Number) {
				jsonErr(w, 409, fmt.Sprintf("phần %d sai kích thước", p.Number))
				return
			}
		}
		if err := s3c.CompleteMultipart(bg, it.S3Key, it.UploadID, parts); err != nil {
			jsonErr(w, 502, err.Error())
			return
		}
	}
	size, err := s3c.HeadSize(bg, it.S3Key)
	if err != nil {
		jsonErr(w, 409, "S3 chưa có file: "+err.Error())
		return
	}
	if size != it.Size {
		jsonErr(w, 409, fmt.Sprintf("dung lượng trên S3 %d khác file %d", size, it.Size))
		return
	}
	exif, _ := json.Marshal(in.Exif)
	if len(exif) > 64<<10 {
		exif = []byte("{}")
	}
	sha := strings.ToLower(in.SHA256)
	if len(sha) != 64 {
		sha = ""
	}
	_, err = db.Exec(`UPDATE items SET status='ready', upload_id='', sha256=?, width=?, height=?, duration=?, taken_at=?,
 exif=?, has_thumb=?, has_preview=?, live_id=? WHERE id=?`, sha, in.Width, in.Height, in.Duration, in.TakenAt, string(exif),
		in.HasThumb, in.HasPreview, cleanName(in.LiveID), it.ID)
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	pairLive(it.ID)
	log.Printf("upload %s %s %s (%d byte) by %s [%s]", it.ID, it.Kind, it.Filename, it.Size, it.Uploader, it.Link)
	notifyVerify()
	jsonOut(w, map[string]any{"ok": true})
}

func apiUploadAbort(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct{ ID string }
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	it, err := getItem(in.ID)
	if err != nil || it.Status != "uploading" || !u.okAlbum(it.AlbumID) {
		jsonOut(w, map[string]any{"ok": true})
		return
	}
	if err := abortUpload(it); err != nil {
		jsonErr(w, 502, err.Error())
		return
	}
	jsonOut(w, map[string]any{"ok": true})
}

// abortUpload: dọn upload chưa hoàn tất (phần đã gửi, thumbnail tạm).
func abortUpload(it *Item) error {
	if it.Multipart && it.UploadID != "" {
		if err := s3c.AbortMultipart(bg, it.S3Key, it.UploadID); err != nil {
			return err
		}
	}
	s3c.DeleteMany(bg, []string{it.S3Key, thumbKey(it), previewKey(it)})
	_, err := db.Exec(`DELETE FROM items WHERE id=? AND status='uploading'`, it.ID)
	return err
}

// pairLive ghép ảnh + video của Live Photo: theo content identifier, hoặc cùng tên gốc
// (IMG_1234.HEIC + IMG_1234.MOV) trong cùng album.
func pairLive(id string) {
	it, err := getItem(id)
	if err != nil || it.LiveVideo != "" || it.LiveOf != "" {
		return
	}
	otherKind := "video"
	if it.Kind == "video" {
		otherKind = "image"
	}
	var cands []*Item
	if it.LiveID != "" {
		cands, _ = queryItems(`live_id=? AND kind=? AND album_id=? AND status='ready' AND live_video='' AND live_of='' AND id<>?`, it.LiveID, otherKind, it.AlbumID, it.ID)
	}
	if len(cands) == 0 {
		base := strings.TrimSuffix(it.Filename, path.Ext(it.Filename))
		all, _ := queryItems(`album_id=? AND kind=? AND status='ready' AND live_video='' AND live_of='' AND id<>? AND filename LIKE ?`,
			it.AlbumID, otherKind, it.ID, base+".%")
		for _, c := range all {
			if strings.EqualFold(strings.TrimSuffix(c.Filename, path.Ext(c.Filename)), base) &&
				(it.LiveID == "" || c.LiveID == "" || c.LiveID == it.LiveID) {
				// video Live Photo luôn ngắn (< 6 giây)
				v := c
				if it.Kind == "video" {
					v = it
				}
				if v.Duration > 0 && v.Duration < 6 {
					cands = append(cands, c)
				}
			}
		}
	}
	if len(cands) == 0 {
		return
	}
	img, vid := it, cands[0]
	if it.Kind == "video" {
		img, vid = cands[0], it
	}
	db.Exec(`UPDATE items SET live_video=? WHERE id=?`, vid.ID, img.ID)
	db.Exec(`UPDATE items SET live_of=?, album_id=? WHERE id=?`, img.ID, img.AlbumID, vid.ID)
	log.Printf("live photo: %s + %s", img.Filename, vid.Filename)
}
