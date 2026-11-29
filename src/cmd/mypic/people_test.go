package main

// Kiểm tra: biệt danh tách khỏi danh tính (id trình duyệt). Chạy: cd src && go test ./cmd/mypic/

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/congtoan/mypic-group-photo-share/internal/s3"
)

const (
	testToken = "0123456789abcdef0123456789abcdef"
	devA      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	devB      = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// setupTest: database tạm, 1 group + 1 album + 1 ảnh do devA gửi lúc tên là "Happy Fox", 1 link thành viên.
func setupTest(t *testing.T) (http.Handler, int64) {
	t.Helper()
	home = t.TempDir()
	for _, d := range []string{"data", "config/secrets"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cfg = Config{Domain: "mypic.example.com", PartSize: 16 << 20,
		S3: s3.Target{Endpoint: "https://s3.example.com", Region: "us-east-1", Bucket: "b", Prefix: "p/"}}
	var err error
	if s3c, err = s3.New(cfg.S3, "AK", "SK"); err != nil { // chỉ dùng để ký URL, không gọi mạng
		t.Fatal(err)
	}
	openDB()
	t.Cleanup(func() { db.Close() })
	now := time.Now().Unix()
	res, _ := db.Exec(`INSERT INTO grp(name, color, created_at) VALUES('Nhóm test', '#0a84ff', ?)`, now)
	gid, _ := res.LastInsertId()
	res, _ = db.Exec(`INSERT INTO albums(group_id, name, created_at) VALUES(?, 'Album', ?)`, gid, now)
	aid, _ := res.LastInsertId()
	if _, err := db.Exec(`INSERT INTO items(id, album_id, ym, kind, filename, s3key, size, status, uploader, device, link, created_at)
 VALUES('it1', ?, '2026-11', 'image', 'a.jpg', 'p/o/2026-11/it1/a.jpg', 10, 'ready', 'Happy Fox', ?, 'nhom', ?)`, aid, devA, now); err != nil {
		t.Fatal(err)
	}
	secrets = Secrets{SessionKey: "test-session-key", Links: []Link{{Name: "nhom", Role: "member", Group: gid, Token: testToken}}}
	saveSecrets()
	mux := http.NewServeMux()
	api(mux)
	return mux, aid
}

func call(t *testing.T, h http.Handler, method, path, dev, name, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-MyPic-Device", dev)
	req.Header.Set("X-MyPic-Name", url.PathEscape(name)) // giống encodeURIComponent của trình duyệt
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("%s %s: HTTP %d %s", method, path, rec.Code, rec.Body.String())
	}
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func firstItem(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	items, _ := out["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("muốn 1 ảnh, có %d", len(items))
	}
	return items[0].(map[string]any)
}

func TestNicknameChangeKeepsIdentityAndUpdatesAttribution(t *testing.T) {
	h, aid := setupTest(t)
	path := "/api/items?album=" + itoa(aid)

	it := firstItem(t, call(t, h, "GET", path, devA, "Happy Fox", ""))
	if it["uploader"] != "Happy Fox" || it["mine"] != true {
		t.Fatalf("trước khi đổi: uploader=%v mine=%v", it["uploader"], it["mine"])
	}
	// đổi biệt danh: cùng id thiết bị -> vẫn là ảnh của mình, ảnh cũ hiện tên mới
	it = firstItem(t, call(t, h, "GET", path, devA, "Curious Panda", ""))
	if it["uploader"] != "Curious Panda" || it["mine"] != true {
		t.Fatalf("sau khi đổi: uploader=%v mine=%v", it["uploader"], it["mine"])
	}
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM people WHERE device=?`, devA).Scan(&n)
	if n != 1 {
		t.Fatalf("đổi biệt danh tạo %d dòng people, muốn 1 (không tạo danh tính mới)", n)
	}
	// vẫn xóa được ảnh của mình sau khi đổi tên
	r := call(t, h, "POST", "/api/items/trash", devA, "Curious Panda", `{"ids":["it1"]}`)
	if r["n"] != float64(1) {
		t.Fatalf("chủ ảnh không xóa được sau khi đổi tên: %v", r)
	}
}

func TestNicknameIsNotIdentity(t *testing.T) {
	h, aid := setupTest(t)
	path := "/api/items?album=" + itoa(aid)
	call(t, h, "GET", path, devA, "Happy Fox", "")
	// người khác đặt TRÙNG biệt danh: không thành chủ ảnh, không đổi tên hiển thị của ảnh
	it := firstItem(t, call(t, h, "GET", path, devB, "Happy Fox", ""))
	if it["mine"] != false {
		t.Fatal("trùng biệt danh mà thành chủ ảnh")
	}
	r := call(t, h, "POST", "/api/items/trash", devB, "Happy Fox", `{"ids":["it1"]}`)
	if r["n"] != float64(0) || r["skipped"] != float64(1) {
		t.Fatalf("người khác xóa được ảnh: %v", r)
	}
	call(t, h, "GET", path, devB, "Lucky Owl", "")
	it = firstItem(t, call(t, h, "GET", path, devB, "Lucky Owl", ""))
	if it["uploader"] != "Happy Fox" {
		t.Fatalf("biệt danh của người khác ghi đè tên người gửi: %v", it["uploader"])
	}
}

func TestEmptyNameDoesNotOverwriteNickname(t *testing.T) {
	h, aid := setupTest(t)
	path := "/api/items?album=" + itoa(aid)
	call(t, h, "GET", path, devA, "Sunny Bee", "")
	it := firstItem(t, call(t, h, "GET", path, devA, "", ""))
	if it["uploader"] != "Sunny Bee" {
		t.Fatalf("request không có tên làm mất biệt danh: %v", it["uploader"])
	}
}

func TestUnknownDeviceFallsBackToUploadSnapshot(t *testing.T) {
	h, aid := setupTest(t)
	// devA chưa gửi request nào kể từ khi có bảng people (vd. ảnh cũ): hiện tên lúc upload
	it := firstItem(t, call(t, h, "GET", "/api/items?album="+itoa(aid), devB, "", ""))
	if it["uploader"] != "Happy Fox" {
		t.Fatalf("muốn tên lúc upload, có %v", it["uploader"])
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
