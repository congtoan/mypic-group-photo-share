package main

// backup.go: mỗi ngày sao lưu database (group, album, người gửi, EXIF... không nằm trên S3)
// lên S3 <prefix>db/mypic-YYYY-MM-DD.db, giữ 30 bản mới nhất. Chạy trong housekeeping (mỗi giờ),
// ngày nào đã có bản thì bỏ qua. Dùng VACUUM INTO: bản chụp nhất quán khi server đang chạy.
//
// Khôi phục: systemctl stop mypic; tải bản .db về data/mypic.db (xóa mypic.db-wal, -shm); systemctl start mypic.

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/congtoan/mypic-group-photo-share/internal/s3"
)

const dbBackupKeep = 30

// mypic s3 ls: thống kê object trên S3 theo <loại>/<yyyy-mm> (chỉ đọc).
func s3Cmd(a []string) {
	if len(a) == 0 || a[0] != "ls" {
		log.Fatal("dùng: mypic s3 ls")
	}
	loadS3()
	type agg struct {
		n  int
		sz int64
	}
	m := map[string]*agg{}
	err := s3c.List(bg, cfg.S3.Prefix, func(r s3.ListResult) {
		p := strings.SplitN(strings.TrimPrefix(r.Key, cfg.S3.Prefix), "/", 3)
		k := p[0] + "/"
		if len(p) > 2 {
			k += p[1] + "/"
		}
		if m[k] == nil {
			m[k] = &agg{}
		}
		m[k].n++
		m[k].sz += r.Size
	})
	if err != nil {
		log.Fatal(err)
	}
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	log.SetFlags(0)
	log.Printf("%s/%s", cfg.S3.Bucket, cfg.S3.Prefix)
	for _, k := range ks {
		log.Printf("  %-12s %6d object %14d byte", k, m[k].n, m[k].sz)
	}
	if len(ks) == 0 {
		log.Printf("  (trống)")
	}
}

func dbBackupPrefix() string { return cfg.S3.Prefix + "db/" }

func dbBackup() {
	key := dbBackupPrefix() + "mypic-" + time.Now().Format("2006-01-02") + ".db"
	if _, err := s3c.HeadSize(bg, key); err == nil {
		return // hôm nay đã sao lưu
	}
	tmp := filepath.Join(os.TempDir(), "mypic-backup.db")
	os.Remove(tmp)
	defer os.Remove(tmp)
	if _, err := db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		log.Printf("backup db: %v", err)
		return
	}
	b, err := os.ReadFile(tmp)
	if err != nil {
		log.Printf("backup db: %v", err)
		return
	}
	if _, err := s3c.Put(bg, key, b, map[string]string{"Content-Type": "application/vnd.sqlite3"}); err != nil {
		log.Printf("backup db: %v", err)
		return
	}
	var keys []string
	s3c.List(bg, dbBackupPrefix(), func(r s3.ListResult) {
		if strings.HasSuffix(r.Key, ".db") {
			keys = append(keys, r.Key)
		}
	})
	sort.Strings(keys) // tên theo ngày: cũ trước
	var old []string
	if len(keys) > dbBackupKeep {
		old = keys[:len(keys)-dbBackupKeep]
		if failed, err := s3c.DeleteMany(bg, old); err != nil || len(failed) > 0 {
			log.Printf("backup db: xóa bản cũ lỗi: %v %v", err, failed)
		}
	}
	log.Printf("backup db: %s (%d byte), giữ %d bản, xóa %d bản cũ", key, len(b), min(len(keys), dbBackupKeep), len(old))
}
