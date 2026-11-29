// MyPic: trang upload/xem ảnh và video gốc, lưu trên S3 (mọi dịch vụ tương thích S3).
//
// Trình duyệt PUT thẳng file lên S3 bằng presigned URL (file không đi qua server, giữ nguyên byte).
// Server chỉ giữ metadata (SQLite), cấp chữ ký, ghép multipart, kiểm SHA-256 sau upload.
//
// Lệnh:
//
//	mypic serve               chạy web (HTTPS autocert + cổng local)
//	mypic link add <tên> admin                     link quản trị
//	mypic link add <tên> <member|viewer> <id group> link cho group (ghi vào config/secrets/links.txt)
//	mypic link list | link del <tên>
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/congtoan/mypic-group-photo-share/internal/s3"
)

type Config struct {
	Domain         string    `json:"domain"`           // mypic.example.com
	ListenHTTPS    string    `json:"listen_https"`     // ":443" (rỗng = tắt)
	ListenHTTP     string    `json:"listen_http"`      // ":80" ACME http-01 + chuyển https (rỗng = tắt)
	ListenLocal    string    `json:"listen_local"`     // "127.0.0.1:8791" HTTP thường để test
	ACMEEmail      string    `json:"acme_email"`       // có thể rỗng
	S3             s3.Target `json:"s3"`               // bucket, endpoint, region, prefix
	PartSize       int64     `json:"part_size"`        // byte, mặc định 16 MiB
	TrashPurgeDays int       `json:"trash_purge_days"` // 0 = không tự xóa hẳn
	DemoLink       string    `json:"demo_link"`        // tên link công khai của group demo: nút "Trải nghiệm" trên trang giới thiệu (rỗng = không có)
}

// Secrets: config/secrets/app.json (chmod 600).
type Secrets struct {
	SessionKey string `json:"session_key"`
	Links      []Link `json:"links"`
}

type Link struct {
	Name  string `json:"name"`
	Role  string `json:"role"`            // admin | member | viewer
	Group int64  `json:"group,omitempty"` // member / viewer: group của link
	Token string `json:"token"`
}

var (
	home    string
	cfg     Config
	secrets Secrets
	s3c     *s3.Client
)

func main() {
	home = os.Getenv("MYPIC_HOME")
	if home == "" {
		exe, _ := os.Executable()
		home = filepath.Dir(filepath.Dir(exe)) // bin/mypic -> home
	}
	log.SetFlags(log.LstdFlags)
	if len(os.Args) < 2 {
		fmt.Println("dùng: mypic serve | link add <tên> admin | link add <tên> <member|viewer> <id group> | link list | link del <tên>")
		os.Exit(2)
	}
	mustLoad()
	switch os.Args[1] {
	case "serve":
		serve()
	case "link":
		linkCmd(os.Args[2:])
	case "s3":
		s3Cmd(os.Args[2:])
	default:
		log.Fatalf("lệnh không rõ: %s", os.Args[1])
	}
}

func mustLoad() {
	b, err := os.ReadFile(filepath.Join(home, "config/config.json"))
	if err != nil {
		log.Fatalf("đọc config: %v", err)
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		log.Fatalf("config.json: %v", err)
	}
	if cfg.PartSize <= 0 {
		cfg.PartSize = 16 << 20
	}
	if !strings.HasSuffix(cfg.S3.Prefix, "/") {
		cfg.S3.Prefix += "/"
	}
	sp := filepath.Join(home, "config/secrets/app.json")
	if b, err := os.ReadFile(sp); err == nil {
		if err := json.Unmarshal(b, &secrets); err != nil {
			log.Fatalf("app.json: %v", err)
		}
	}
	if secrets.SessionKey == "" {
		secrets.SessionKey = randHex(32)
		saveSecrets()
	}
}

func saveSecrets() {
	b, _ := json.MarshalIndent(secrets, "", "  ")
	sp := filepath.Join(home, "config/secrets/app.json")
	if err := os.WriteFile(sp+".tmp", b, 0600); err != nil {
		log.Fatal(err)
	}
	if err := os.Rename(sp+".tmp", sp); err != nil {
		log.Fatal(err)
	}
	writeLinksFile()
}

// links.txt: để chủ site tự xem link (không in ra log/hội thoại).
func writeLinksFile() {
	var b strings.Builder
	for _, l := range secrets.Links {
		role := l.Role
		if l.Group > 0 {
			role += ":g" + strconv.FormatInt(l.Group, 10)
		}
		fmt.Fprintf(&b, "%-12s %-9s https://%s/k/%s\n", l.Name, role, cfg.Domain, l.Token)
	}
	os.WriteFile(filepath.Join(home, "config/secrets/links.txt"), []byte(b.String()), 0600)
}

func loadS3() {
	env := map[string]string{}
	b, err := os.ReadFile(filepath.Join(home, "config/secrets/s3.env"))
	if err != nil {
		log.Fatalf("thiếu config/secrets/s3.env: %v", err)
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(ln), "="); ok && !strings.HasPrefix(k, "#") {
			env[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	if env["S3_ACCESS_KEY"] == "" || env["S3_SECRET_KEY"] == "" {
		log.Fatal("s3.env thiếu S3_ACCESS_KEY / S3_SECRET_KEY")
	}
	c, err := s3.New(cfg.S3, env["S3_ACCESS_KEY"], env["S3_SECRET_KEY"])
	if err != nil {
		log.Fatal(err)
	}
	s3c = c
}

func linkCmd(a []string) {
	if len(a) == 0 {
		a = []string{"list"}
	}
	switch a[0] {
	case "list":
		for _, l := range secrets.Links {
			fmt.Printf("%-12s %s\n", l.Name, l.Role)
		}
		fmt.Println("(link đầy đủ trong config/secrets/links.txt)")
	case "add":
		var groupID int64
		if len(a) == 4 && (a[2] == "member" || a[2] == "viewer") {
			groupID, _ = strconv.ParseInt(a[3], 10, 64)
		}
		if !(len(a) == 3 && a[2] == "admin") && groupID <= 0 {
			log.Fatal("dùng: link add <tên> admin | link add <tên> <member|viewer> <id group>")
		}
		for _, l := range secrets.Links {
			if l.Name == a[1] {
				log.Fatalf("đã có link tên %s", a[1])
			}
		}
		secrets.Links = append(secrets.Links, Link{Name: a[1], Role: a[2], Group: groupID, Token: randHex(16)})
		saveSecrets()
		fmt.Printf("đã tạo link %s (%s); xem trong config/secrets/links.txt\n", a[1], a[2])
	case "del":
		if len(a) != 2 {
			log.Fatal("dùng: link del <tên>")
		}
		out := secrets.Links[:0]
		for _, l := range secrets.Links {
			if l.Name != a[1] {
				out = append(out, l)
			}
		}
		secrets.Links = out
		saveSecrets()
		fmt.Println("đã xóa (cookie cũ của link này hết hiệu lực)")
	default:
		log.Fatal("dùng: link add|list|del")
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

var bg = context.Background()
