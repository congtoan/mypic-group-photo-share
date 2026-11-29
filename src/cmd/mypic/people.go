package main

// people.go: biệt danh của người dùng ẩn danh.
//   - Danh tính = id ngẫu nhiên của trình duyệt (ctxUser.Device, header X-MyPic-Device), lưu ở items.device.
//     Quyết định ảnh nào "của mình". Không phải đăng nhập: quyền vẫn do link chia sẻ quyết định.
//   - Biệt danh = tên hiển thị (header X-MyPic-Name), đổi được bất cứ lúc nào. Không dùng làm khóa.
// Bảng people giữ biệt danh mới nhất của mỗi id, để đổi tên thì các ảnh đã gửi trước đó cũng hiện tên mới.

import (
	"sync"
	"time"
)

var nickCache sync.Map // device -> nickname đã lưu (đỡ ghi DB ở mỗi request)

// rememberNickname ghi biệt danh khi nó khác giá trị đã lưu cho id này.
func rememberNickname(u *ctxUser) {
	if u.Device == "" || u.Person == "" {
		return
	}
	if v, ok := nickCache.Load(u.Device); ok && v.(string) == u.Person {
		return
	}
	var cur string
	db.QueryRow(`SELECT nickname FROM people WHERE device=?`, u.Device).Scan(&cur)
	if cur != u.Person {
		db.Exec(`INSERT INTO people(device, nickname, updated_at) VALUES(?, ?, ?)
 ON CONFLICT(device) DO UPDATE SET nickname=excluded.nickname, updated_at=excluded.updated_at`, u.Device, u.Person, time.Now().Unix())
	}
	nickCache.Store(u.Device, u.Person)
}

// applyNicknames thay items[].Uploader (tên lúc upload) bằng biệt danh hiện tại của người gửi, nếu biết.
func applyNicknames(items []*Item) {
	names := map[string]string{}
	for _, it := range items {
		if it.Device == "" {
			continue
		}
		n, seen := names[it.Device]
		if !seen {
			db.QueryRow(`SELECT nickname FROM people WHERE device=?`, it.Device).Scan(&n)
			names[it.Device] = n
		}
		if n != "" {
			it.Uploader = n
		}
	}
}
