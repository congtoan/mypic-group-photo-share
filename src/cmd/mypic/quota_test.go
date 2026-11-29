package main

// Kiểm tra cài đặt group: giới hạn dung lượng (quota) và group mở (xóa được ảnh của người khác).

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func groupOfAlbum(aid int64) int64 { g, _ := albumGroup(aid); return g }

func TestOpenGroupLetsMembersDeleteOthers(t *testing.T) {
	h, aid := setupTest(t)
	path := "/api/items?album=" + itoa(aid)
	// group thường: người khác không xóa được ảnh của devA
	it := firstItem(t, call(t, h, "GET", path, devB, "Lucky Owl", ""))
	if it["can_delete"] != false || it["mine"] != false {
		t.Fatalf("group thường: can_delete=%v mine=%v", it["can_delete"], it["mine"])
	}
	// group mở: được xóa, nhưng vẫn không phải "ảnh của mình"
	db.Exec(`UPDATE grp SET open=1 WHERE id=?`, groupOfAlbum(aid))
	it = firstItem(t, call(t, h, "GET", path, devB, "Lucky Owl", ""))
	if it["can_delete"] != true || it["mine"] != false {
		t.Fatalf("group mở: can_delete=%v mine=%v", it["can_delete"], it["mine"])
	}
	g := call(t, h, "GET", "/api/albums", devB, "Lucky Owl", "")["group"].(map[string]any)
	if g["open"] != true {
		t.Fatalf("api/albums không báo group mở: %v", g)
	}
}

func TestQuotaBlocksUploadOverLimit(t *testing.T) {
	h, aid := setupTest(t) // đã có 1 ảnh 10 byte
	db.Exec(`UPDATE grp SET quota=100 WHERE id=?`, groupOfAlbum(aid))
	init := func(size string) *httptest.ResponseRecorder {
		body := `{"album_id":` + itoa(aid) + `,"filename":"x.jpg","size":` + size + `,"mime":"image/jpeg","last_modified":1}`
		req := httptest.NewRequest("POST", "/api/upload/init", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-MyPic-Device", devA)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := init("95"); rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "đầy") {
		t.Fatalf("vượt giới hạn mà vẫn nhận: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if rec := init("80"); rec.Code != 200 {
		t.Fatalf("còn chỗ mà bị từ chối: HTTP %d %s", rec.Code, rec.Body.String())
	}
	// file đang upload dở cũng tính vào dung lượng: 10 + 80 đã chiếm, thêm 20 thì vượt 100
	if rec := init("20"); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("không tính file đang upload: HTTP %d", rec.Code)
	}
}
