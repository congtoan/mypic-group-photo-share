package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

var verifyKick = make(chan struct{}, 1)

func notifyVerify() {
	select {
	case verifyKick <- struct{}{}:
	default:
	}
}

func workers() {
	go func() {
		for {
			verifyPending()
			motionPending()
			playPending()
			thumbPending()
			select {
			case <-verifyKick:
			case <-time.After(10 * time.Minute):
			}
		}
	}()
	for {
		housekeeping()
		time.Sleep(time.Hour)
	}
}

// verifyPending đọc lại từng file vừa upload từ S3, tính SHA-256 và so với giá trị
// trình duyệt đã tính trên file gốc trong máy. Khớp = file trên S3 đúng từng byte.
func verifyPending() {
	for {
		items, err := queryItems(`status IN ('ready','trashed') AND verified=0 AND sha256<>'' ORDER BY created_at LIMIT 1`)
		if err != nil || len(items) == 0 {
			return
		}
		it := items[0]
		start := time.Now()
		resp, err := s3c.Get(bg, it.S3Key)
		if err != nil {
			log.Printf("verify %s: %v", it.ID, err)
			db.Exec(`UPDATE items SET verified=-2 WHERE id=?`, it.ID) // lỗi đọc: thử lại ở lần dọn sau
			continue
		}
		h := sha256.New()
		n, err := io.Copy(h, resp.Body)
		resp.Body.Close()
		if err != nil {
			log.Printf("verify %s: đọc lỗi: %v", it.ID, err)
			db.Exec(`UPDATE items SET verified=-2 WHERE id=?`, it.ID)
			continue
		}
		got := hex.EncodeToString(h.Sum(nil))
		v := 1
		if got != it.SHA256 || n != it.Size {
			v = -1
			log.Printf("verify %s %s: LỆCH sha256 s3=%s browser=%s size=%d/%d", it.ID, it.Filename, got, it.SHA256, n, it.Size)
		} else {
			log.Printf("verify %s %s OK (%d byte, %s)", it.ID, it.Filename, n, time.Since(start).Round(time.Millisecond))
		}
		db.Exec(`UPDATE items SET verified=? WHERE id=?`, v, it.ID)
	}
}

func housekeeping() {
	// file đọc lỗi lần trước: thử lại
	db.Exec(`UPDATE items SET verified=0 WHERE verified=-2`)
	db.Exec(`UPDATE items SET motion=0 WHERE motion=-2`)
	db.Exec(`UPDATE items SET play=0 WHERE play=-2`)
	notifyVerify()
	dbBackup()
	// upload bỏ dở quá 3 ngày: hủy multipart, xóa phần đã gửi
	old, _ := queryItems(`status='uploading' AND created_at<?`, time.Now().Add(-72*time.Hour).Unix())
	for _, it := range old {
		if err := abortUpload(it); err != nil {
			log.Printf("dọn upload dở %s: %v", it.ID, err)
		} else {
			log.Printf("đã dọn upload dở %s %s", it.ID, it.Filename)
		}
	}
	// thùng rác: chỉ tự xóa hẳn khi bật trash_purge_days trong config
	if cfg.TrashPurgeDays > 0 {
		exp, _ := queryItems(`status='trashed' AND trashed_at>0 AND trashed_at<?`,
			time.Now().Add(-time.Duration(cfg.TrashPurgeDays)*24*time.Hour).Unix())
		for _, it := range exp {
			if err := purgeItem(it); err != nil {
				log.Printf("dọn thùng rác %s: %v", it.ID, err)
			}
		}
	}
}

// ---------- zip: lưu nguyên (Store, không nén lại), stream thẳng từ S3

func apiZip(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	q := r.URL.Query()
	var items []*Item
	name := "mypic"
	if ids := q.Get("ids"); ids != "" {
		list, _ := u.pickItems(strings.Split(ids, ","), false)
		if len(list) > 5000 {
			jsonErr(w, 400, "quá nhiều file")
			return
		}
		for _, id := range list {
			if it, err := getItem(id); err == nil && it.Status == "ready" {
				items = append(items, it)
			}
		}
	} else {
		aid, _ := strconv.ParseInt(q.Get("album"), 10, 64)
		if !u.okAlbum(aid) {
			jsonErr(w, 404, "không có album")
			return
		}
		db.QueryRow(`SELECT name FROM albums WHERE id=?`, aid).Scan(&name)
		items, _ = queryItems(`album_id=? AND status='ready' ORDER BY taken_at, filename`, aid)
	}
	if len(items) == 0 {
		jsonErr(w, 404, "không có file")
		return
	}
	albums := map[int64]string{}
	rows, _ := db.Query(`SELECT id, name FROM albums`)
	for rows.Next() {
		var id int64
		var n string
		rows.Scan(&id, &n)
		albums[id] = n
	}
	rows.Close()

	var total int64
	for _, it := range items {
		total += it.Size
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", dispo("attachment", name+".zip"))
	zw := zip.NewWriter(w)
	used := map[string]bool{}
	for _, it := range items {
		fn := uniqueName(used, albums[it.AlbumID]+"/"+it.Filename)
		mt := time.Unix(it.CreatedAt, 0)
		if it.TakenAt > 0 {
			mt = time.Unix(it.TakenAt, 0)
		}
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: fn, Method: zip.Store, Modified: mt})
		if err != nil {
			return
		}
		resp, err := s3c.Get(r.Context(), it.S3Key)
		if err != nil {
			log.Printf("zip %s: %v", it.ID, err)
			return // cắt kết nối: zip lỗi rõ ràng, không lặng lẽ thiếu file
		}
		_, err = io.Copy(fw, resp.Body)
		resp.Body.Close()
		if err != nil {
			return
		}
	}
	zw.Close()
	log.Printf("zip %q: %d file, %d byte, by %s", name, len(items), total, u.Name)
}

func uniqueName(used map[string]bool, n string) string {
	if !used[strings.ToLower(n)] {
		used[strings.ToLower(n)] = true
		return n
	}
	ext := path.Ext(n)
	base := strings.TrimSuffix(n, ext)
	for i := 2; ; i++ {
		c := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if !used[strings.ToLower(c)] {
			used[strings.ToLower(c)] = true
			return c
		}
	}
}

// ---------- export: danh sách cho công cụ tải hàng loạt (mypic-pull)

func apiExport(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	albums, groups := map[int64]string{}, map[int64]string{}
	rows, _ := db.Query(`SELECT a.id, a.name, g.name FROM albums a JOIN grp g ON g.id=a.group_id`)
	for rows.Next() {
		var id int64
		var n, gn string
		rows.Scan(&id, &n, &gn)
		albums[id], groups[id] = n, gn
	}
	rows.Close()
	items, err := queryItems(`status='ready' ORDER BY album_id, taken_at, filename`)
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	type ex struct {
		ID       string `json:"id"`
		Group    string `json:"group"`
		Album    string `json:"album"`
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
		SHA256   string `json:"sha256"`
		TakenAt  int64  `json:"taken_at"`
		Created  int64  `json:"created_at"`
		URL      string `json:"url"`
	}
	list := []ex{}
	for _, it := range items {
		list = append(list, ex{it.ID, groups[it.AlbumID], albums[it.AlbumID], it.Filename, it.Size, it.SHA256, it.TakenAt, it.CreatedAt,
			s3c.Presign(http.MethodGet, it.S3Key, nil, time.Now(), 12*time.Hour)})
	}
	jsonOut(w, map[string]any{"items": list})
}
