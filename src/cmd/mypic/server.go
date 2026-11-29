package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

//go:embed web
var webFS embed.FS

type ctxUser struct {
	Name   string // tên link
	Role   string // admin | member | viewer
	Group  int64  // group của link (admin: 0 = mọi group)
	Person string // tên người dùng tự đặt (header X-MyPic-Name)
	Device string // id ngẫu nhiên của trình duyệt (header X-MyPic-Device)
}

var reDevice = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

func userFrom(l *Link, r *http.Request) *ctxUser {
	u := &ctxUser{Name: l.Name, Role: l.Role, Group: l.Group}
	if l.Role == "uploader" { // link cũ
		u.Role = "member"
	}
	if p, err := url.QueryUnescape(r.Header.Get("X-MyPic-Name")); err == nil {
		p = cleanName(p)
		if len([]rune(p)) > 40 {
			p = string([]rune(p)[:40])
		}
		u.Person = p
	}
	if d := strings.ToLower(r.Header.Get("X-MyPic-Device")); reDevice.MatchString(d) {
		u.Device = d
	} else if c, err := r.Cookie("mpdev"); err == nil && reDevice.MatchString(c.Value) {
		u.Device = c.Value // tải zip / file bằng link thường không gửi được header
	}
	return u
}

func serve() {
	mime.AddExtensionType(".webmanifest", "application/manifest+json") // bộ favicon (site.webmanifest)
	loadS3()
	openDB()
	go workers()

	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	fileSrv := http.FileServer(http.FS(static))
	mux.HandleFunc("GET /k/{token}", handleLogin)
	mux.HandleFunc("GET /logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "mypic", Value: "", Path: "/", MaxAge: -1})
		http.Redirect(w, r, "/", http.StatusFound)
	})
	mux.Handle("GET /vendor/", cacheLong(fileSrv))
	mux.Handle("GET /images/", cacheLong(fileSrv))
	// trang giới thiệu dạng bài viết: ai cũng xem được (kể cả người đã vào bằng link), để chia sẻ
	mux.HandleFunc("GET /introduce", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/introduce/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /introduce/{$}", func(w http.ResponseWriter, r *http.Request) {
		serveHTML(w, r, "landing.html")
	})
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// SPA: mọi đường dẫn khác trả app (index.html, app.js, style.css...)
		if r.URL.Path != "/" && !strings.Contains(r.URL.Path[1:], "/") {
			if p := r.URL.Path[1:]; p == "landing.html" || p == "index.html" {
				serveHTML(w, r, p)
				return
			}
			if _, err := fs.Stat(static, r.URL.Path[1:]); err == nil {
				w.Header().Set("Cache-Control", "no-cache")
				fileSrv.ServeHTTP(w, r)
				return
			}
		}
		if currentUser(r) == nil {
			// chưa có link: trang giới thiệu (không chứa dữ liệu nào)
			serveHTML(w, r, "landing.html")
			return
		}
		serveHTML(w, r, "index.html")
	}))
	api(mux)
	mux.HandleFunc("GET /dl/{file}", needRole("admin", func(w http.ResponseWriter, r *http.Request, u *ctxUser) {
		f := filepath.Base(r.PathValue("file"))
		if !strings.HasPrefix(f, "mypic-pull") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+f+`"`)
		http.ServeFile(w, r, filepath.Join(home, "bin/dl", f))
	}))

	h := secHeaders(mux)
	if cfg.ListenLocal != "" {
		go func() {
			log.Printf("local http://%s", cfg.ListenLocal)
			log.Fatal(http.ListenAndServe(cfg.ListenLocal, h))
		}()
	}
	if cfg.ListenHTTPS == "" {
		select {}
	}
	m := &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(cfg.Domain),
		Cache:      autocert.DirCache(filepath.Join(home, "data/autocert")),
		Email:      cfg.ACMEEmail,
	}
	if cfg.ListenHTTP != "" {
		go func() {
			log.Fatal(http.ListenAndServe(cfg.ListenHTTP, m.HTTPHandler(nil)))
		}()
	}
	srv := &http.Server{
		Addr:              cfg.ListenHTTPS,
		Handler:           h,
		TLSConfig:         &tls.Config{GetCertificate: m.GetCertificate, NextProtos: []string{"h2", "http/1.1", "acme-tls/1"}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 20 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Printf("https://%s (%s)", cfg.Domain, cfg.ListenHTTPS)
	log.Fatal(srv.ListenAndServeTLS("", ""))
}

// serveHTML trả trang HTML nhúng, thay %ORIGIN% bằng địa chỉ gốc của site:
// thẻ og:image (ảnh khi chia sẻ lên mạng xã hội) cần URL tuyệt đối.
func serveHTML(w http.ResponseWriter, r *http.Request, name string) {
	b, err := webFS.ReadFile("web/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	origin := "https://" + cfg.Domain
	if cfg.Domain == "" {
		origin = "http://" + r.Host
		if r.TLS != nil {
			origin = "https://" + r.Host
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	b = bytes.ReplaceAll(b, []byte("%ORIGIN%"), []byte(origin))
	// link group demo công khai (config demo_link): lấy từ cấu hình, không ghi cứng trong mã nguồn
	demo, quota := "", "không giới hạn"
	if cfg.DemoLink != "" {
		if l := findLink(func(l Link) bool { return l.Name == cfg.DemoLink && l.Role != "admin" }); l != nil {
			demo = "/k/" + l.Token
			if q := groupSettings(l.Group).Quota; q > 0 {
				quota = humanBytes(q)
			}
		}
	}
	b = bytes.ReplaceAll(b, []byte("%DEMO_QUOTA%"), []byte(quota))
	w.Write(bytes.ReplaceAll(b, []byte("%DEMO_URL%"), []byte(demo)))
}

func cacheLong(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=604800")
		h.ServeHTTP(w, r)
	})
}

func secHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		h.ServeHTTP(w, r)
	})
}

// ---- phiên đăng nhập: cookie = name|issued|hmac. Link bị xóa thì cookie hết hiệu lực.

var secMu sync.Mutex
var secMtime time.Time

func reloadSecretsIfChanged() {
	secMu.Lock()
	defer secMu.Unlock()
	sp := filepath.Join(home, "config/secrets/app.json")
	st, err := os.Stat(sp)
	if err != nil || st.ModTime().Equal(secMtime) {
		return
	}
	b, err := os.ReadFile(sp)
	if err != nil {
		return
	}
	var s Secrets
	if json.Unmarshal(b, &s) == nil && s.SessionKey != "" {
		secrets = s
		secMtime = st.ModTime()
	}
}

func findLink(pred func(Link) bool) *Link {
	reloadSecretsIfChanged()
	secMu.Lock()
	defer secMu.Unlock()
	for _, l := range secrets.Links {
		if pred(l) {
			l := l
			return &l
		}
	}
	return nil
}

func sign(s string) string {
	m := hmac.New(sha256.New, []byte(secrets.SessionKey))
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))
}

func handleLogin(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("token")
	l := findLink(func(l Link) bool { return subtle.ConstantTimeCompare([]byte(l.Token), []byte(tok)) == 1 })
	if l == nil {
		time.Sleep(time.Second)
		http.Redirect(w, r, "/?link=invalid", http.StatusFound) // trang giới thiệu báo link sai / đã thu hồi
		return
	}
	// tên link có thể có dấu tiếng Việt: mã hóa để cookie chỉ có ký tự ASCII
	v := url.QueryEscape(l.Name) + "|" + strconv.FormatInt(time.Now().Unix(), 10)
	http.SetCookie(w, &http.Cookie{Name: "mypic", Value: v + "|" + sign(v+"|"+l.Token), Path: "/",
		MaxAge: 400 * 86400, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusFound)
}

func currentUser(r *http.Request) *ctxUser {
	// công cụ tải hàng loạt: Authorization: Bearer <token>
	if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
		tok := strings.TrimPrefix(a, "Bearer ")
		if l := findLink(func(l Link) bool { return subtle.ConstantTimeCompare([]byte(l.Token), []byte(tok)) == 1 }); l != nil {
			return userFrom(l, r)
		}
		return nil
	}
	c, err := r.Cookie("mypic")
	if err != nil {
		return nil
	}
	p := strings.Split(c.Value, "|")
	if len(p) != 3 {
		return nil
	}
	name, err := url.QueryUnescape(p[0])
	if err != nil {
		return nil
	}
	l := findLink(func(l Link) bool { return l.Name == name })
	if l == nil {
		return nil
	}
	if !hmac.Equal([]byte(sign(p[0]+"|"+p[1]+"|"+l.Token)), []byte(p[2])) {
		return nil
	}
	return userFrom(l, r)
}

type authedHandler func(http.ResponseWriter, *http.Request, *ctxUser)

// needRole: "" = mọi người đã đăng nhập; "admin" = chỉ admin.
func needRole(role string, h authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		if u == nil {
			jsonErr(w, http.StatusUnauthorized, "chưa đăng nhập")
			return
		}
		if role == "admin" && u.Role != "admin" {
			jsonErr(w, http.StatusForbidden, "cần quyền admin")
			return
		}
		if r.Method == http.MethodPost {
			// chống CSRF: chỉ nhận JSON từ chính site
			if o := r.Header.Get("Origin"); o != "" && o != "https://"+r.Host && o != "http://"+r.Host {
				jsonErr(w, http.StatusForbidden, "origin không hợp lệ")
				return
			}
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				jsonErr(w, http.StatusUnsupportedMediaType, "cần JSON")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		rememberNickname(u)
		h(w, r, u)
	}
}

func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
