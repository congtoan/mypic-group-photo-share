package main

// quota.go: cài đặt riêng của từng group (admin đặt trong "Sửa group"):
//   - quota: giới hạn tổng dung lượng (byte, 0 = không giới hạn). Tính mọi file trong group
//     (đang có, đang upload, trong thùng rác), vì chúng đều đang nằm trên S3.
//   - open (group mở, vd. Group Demo công khai): thành viên xóa được ảnh / video của BẤT KỲ AI,
//     và xóa là XÓA HẲN khỏi S3 (không qua thùng rác) để lấy lại dung lượng ngay.

import (
	"fmt"
	"strings"
)

type groupSet struct {
	Quota int64
	Open  bool
}

func groupSettings(id int64) (s groupSet) {
	db.QueryRow(`SELECT quota, open FROM grp WHERE id=?`, id).Scan(&s.Quota, &s.Open)
	return
}

func groupUsed(id int64) (n int64) {
	db.QueryRow(`SELECT COALESCE(SUM(i.size),0) FROM items i JOIN albums a ON a.id=i.album_id
 WHERE a.group_id=? AND i.status IN ('ready','uploading','trashed')`, id).Scan(&n)
	return
}

func itemGroupOpen(it *Item) bool {
	g, ok := albumGroup(it.AlbumID)
	return ok && groupSettings(g).Open
}

// canDelete: được bỏ ảnh này vào thùng rác / xóa (group mở: xóa hẳn).
func (u *ctxUser) canDelete(it *Item) bool {
	return u.canWrite() && (u.ownItem(it) || itemGroupOpen(it))
}

// groupMeta: thông tin group gửi cho giao diện (tên, màu, giới hạn, đã dùng).
func groupMeta(g int64) map[string]any {
	gn, gc, ga := groupInfo(g)
	s := groupSettings(g)
	m := map[string]any{"id": g, "name": gn, "color": gc, "archive": ga, "open": s.Open, "quota": s.Quota}
	if s.Quota > 0 || s.Open {
		m["used"] = groupUsed(g)
	}
	return m
}

func humanBytes(b int64) string {
	const u = 1024
	if b < u {
		return fmt.Sprintf("%d B", b)
	}
	f, i := float64(b)/u, 0
	for f >= u && i < 3 {
		f /= u
		i++
	}
	s := strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0") // 2 GB, 1.5 GB
	return s + " " + []string{"KB", "MB", "GB", "TB"}[i]
}
