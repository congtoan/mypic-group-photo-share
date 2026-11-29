package main

// groups.go: quản trị theo Group.
//   - admin: thấy mọi group (kể cả "Lưu trữ"), tạo / sửa / xóa group, tạo / thu hồi link.
//   - member (thành viên): trong group của link: xem, upload, tạo / đổi tên album, chuyển ảnh giữa album,
//     xóa album rỗng, bỏ vào thùng rác / khôi phục ẢNH CỦA MÌNH (theo thiết bị).
//   - viewer (chỉ xem): trong group của link: xem và tải về.
// Cả nhóm dùng chung 1 link; tên người gửi do trình duyệt hỏi lần đầu (header X-MyPic-Name),
// thiết bị nhận biết bằng id ngẫu nhiên (X-MyPic-Device).

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (u *ctxUser) admin() bool    { return u.Role == "admin" }
func (u *ctxUser) canWrite() bool { return u.Role == "admin" || u.Role == "member" }

// who: tên hiển thị của người đang dùng (tên tự đặt, không có thì tên link).
func (u *ctxUser) who() string {
	if u.Person != "" {
		return u.Person
	}
	return u.Name
}

func albumGroup(id int64) (int64, bool) {
	var g int64
	if db.QueryRow(`SELECT group_id FROM albums WHERE id=?`, id).Scan(&g) != nil {
		return 0, false
	}
	return g, true
}

func (u *ctxUser) okAlbum(id int64) bool {
	g, ok := albumGroup(id)
	return ok && (u.admin() || g == u.Group)
}

// okGroup: group có tồn tại và người này được xem.
func (u *ctxUser) okGroup(id int64) bool {
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM grp WHERE id=?`, id).Scan(&n)
	return n > 0 && (u.admin() || id == u.Group)
}

// ownItem: admin, hoặc ảnh được upload từ chính thiết bị này.
func (u *ctxUser) ownItem(it *Item) bool {
	return u.admin() || (u.Device != "" && it.Device == u.Device)
}

// pickItems: lọc id được phép (cùng group; own=true thì chỉ ảnh của mình), thêm video Live Photo đi kèm.
func (u *ctxUser) pickItems(ids []string, own bool) (ok []string, skipped int) {
	for _, id := range withLive(ids) {
		it, err := getItem(id)
		if err != nil || !u.okAlbum(it.AlbumID) || (own && !u.canDelete(it)) {
			skipped++
			continue
		}
		ok = append(ok, id)
	}
	return
}

// reqGroup: group đang xem. Admin chọn bằng ?group=, người khác luôn là group của link.
func (u *ctxUser) reqGroup(r *http.Request) (int64, bool) {
	if !u.admin() {
		return u.Group, true
	}
	g, _ := strconv.ParseInt(r.URL.Query().Get("group"), 10, 64)
	return g, u.okGroup(g)
}

// needWrite: link "chỉ xem" không được thay đổi gì.
func needWrite(h authedHandler) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, u *ctxUser) {
		if !u.canWrite() {
			jsonErr(w, http.StatusForbidden, "link chỉ xem, không thay đổi được")
			return
		}
		h(w, r, u)
	}
}

// ---------- group

type groupOut struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Archive bool   `json:"archive,omitempty"`
	Albums  int    `json:"albums"`
	Items   int    `json:"items"`
	Size    int64  `json:"size"`
	Links   int    `json:"links"`
	Cover   string `json:"cover,omitempty"`
	Quota   int64  `json:"quota"` // byte, 0 = không giới hạn
	Open    bool   `json:"open"`  // group mở: xóa được ảnh của người khác, xóa là xóa hẳn
}

var palette = []string{"#0a84ff", "#30d158", "#ff9f0a", "#ff375f", "#bf5af2", "#64d2ff", "#ffd60a", "#ac8e68"}
var reColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func groupInfo(id int64) (name, color string, archive bool) {
	db.QueryRow(`SELECT name, color, archive FROM grp WHERE id=?`, id).Scan(&name, &color, &archive)
	return
}

func coverURL(id, ym string) string {
	return urlGet(thumbKey(&Item{ID: id, YM: ym}), map[string]string{"response-cache-control": "private, max-age=172800"})
}

func apiGroups(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	links := map[int64]int{}
	for _, l := range allLinks() {
		links[l.Group]++
	}
	rows, err := db.Query(`
SELECT g.id, g.name, g.color, g.archive, g.quota, g.open,
  (SELECT COUNT(*) FROM albums a WHERE a.group_id=g.id),
  (SELECT COUNT(*) FROM items i JOIN albums a ON a.id=i.album_id WHERE a.group_id=g.id AND i.status='ready' AND i.live_of=''),
  (SELECT COALESCE(SUM(i.size),0) FROM items i JOIN albums a ON a.id=i.album_id WHERE a.group_id=g.id AND i.status IN ('ready','trashed')),
  (SELECT i.id || '|' || i.ym FROM items i JOIN albums a ON a.id=i.album_id WHERE a.group_id=g.id AND i.status='ready'
     AND i.has_thumb=1 AND i.live_of='' ORDER BY i.created_at DESC LIMIT 1)
FROM grp g ORDER BY g.archive, g.name COLLATE NOCASE`)
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	list := []groupOut{}
	for rows.Next() {
		var g groupOut
		var cover sql.NullString
		rows.Scan(&g.ID, &g.Name, &g.Color, &g.Archive, &g.Quota, &g.Open, &g.Albums, &g.Items, &g.Size, &cover)
		g.Links = links[g.ID]
		if id, ym, ok := strings.Cut(cover.String, "|"); ok {
			g.Cover = coverURL(id, ym)
		}
		list = append(list, g)
	}
	jsonOut(w, map[string]any{"groups": list})
}

func apiGroupCreate(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		Name, Color string
		QuotaGB     float64 `json:"quota_gb"`
		Open        bool
	}
	if readJSON(r, &in) != nil || cleanName(in.Name) == "" || in.QuotaGB < 0 {
		jsonErr(w, 400, "tên group trống")
		return
	}
	if !reColor.MatchString(in.Color) {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM grp`).Scan(&n)
		in.Color = palette[n%len(palette)]
	}
	res, err := db.Exec(`INSERT INTO grp(name, color, quota, open, created_at) VALUES(?, ?, ?, ?, ?)`, cleanName(in.Name), in.Color,
		int64(in.QuotaGB*(1<<30)), in.Open, time.Now().Unix())
	if err != nil {
		jsonErr(w, 409, "đã có group tên này")
		return
	}
	id, _ := res.LastInsertId()
	log.Printf("group: %s tạo %q (%d)", u.Name, cleanName(in.Name), id)
	jsonOut(w, map[string]any{"id": id})
}

func apiGroupUpdate(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		ID          int64
		Name, Color string
		QuotaGB     float64 `json:"quota_gb"`
		Open        bool
	}
	if readJSON(r, &in) != nil || cleanName(in.Name) == "" || !reColor.MatchString(in.Color) || in.QuotaGB < 0 {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	if _, err := db.Exec(`UPDATE grp SET name=?, color=?, quota=?, open=? WHERE id=? AND archive=0`, cleanName(in.Name), in.Color,
		int64(in.QuotaGB*(1<<30)), in.Open, in.ID); err != nil {
		jsonErr(w, 409, "đã có group tên này")
		return
	}
	jsonOut(w, map[string]any{"ok": true})
}

// Xóa group: thu hồi mọi link của group, album (và ảnh) chuyển vào "Lưu trữ" (trùng tên thì thêm tên group).
func apiGroupDelete(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct{ ID int64 }
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	name, _, archive := groupInfo(in.ID)
	if name == "" {
		jsonErr(w, 404, "không có group")
		return
	}
	if archive {
		jsonErr(w, 409, "không xóa được group Lưu trữ")
		return
	}
	revoked := 0
	if err := mutateSecrets(func(s *Secrets) error {
		out := s.Links[:0]
		for _, l := range s.Links {
			if l.Group == in.ID && l.Role != "admin" {
				revoked++
				continue
			}
			out = append(out, l)
		}
		s.Links = out
		return nil
	}); err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	rows, _ := db.Query(`SELECT id, name FROM albums WHERE group_id=?`, in.ID)
	type al struct {
		id   int64
		name string
	}
	var albums []al
	for rows.Next() {
		var a al
		rows.Scan(&a.id, &a.name)
		albums = append(albums, a)
	}
	rows.Close()
	for _, a := range albums {
		for i := 0; ; i++ {
			n := a.name
			if i > 0 {
				n = fmt.Sprintf("%s (%s)", a.name, name)
			}
			if i > 1 {
				n = fmt.Sprintf("%s (%s %d)", a.name, name, i)
			}
			if _, err := db.Exec(`UPDATE albums SET group_id=?, name=? WHERE id=?`, archiveGroup, n, a.id); err == nil {
				break
			}
		}
	}
	db.Exec(`DELETE FROM grp WHERE id=?`, in.ID)
	log.Printf("group: %s xóa %q: %d album chuyển vào Lưu trữ, thu hồi %d link", u.Name, name, len(albums), revoked)
	jsonOut(w, map[string]any{"ok": true, "albums": len(albums), "links": revoked})
}

// ---------- link (lưu trong config/secrets/app.json)

func allLinks() []Link {
	reloadSecretsIfChanged()
	secMu.Lock()
	defer secMu.Unlock()
	return append([]Link(nil), secrets.Links...)
}

// mutateSecrets: sửa danh sách link an toàn (khóa, đọc bản mới nhất, ghi file tạm rồi đổi tên).
func mutateSecrets(fn func(s *Secrets) error) error {
	reloadSecretsIfChanged()
	secMu.Lock()
	defer secMu.Unlock()
	s := secrets
	s.Links = append([]Link(nil), secrets.Links...)
	if err := fn(&s); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	sp := filepath.Join(home, "config/secrets/app.json")
	if err := os.WriteFile(sp+".tmp", b, 0600); err != nil {
		return err
	}
	if err := os.Rename(sp+".tmp", sp); err != nil {
		return err
	}
	secrets = s
	if st, err := os.Stat(sp); err == nil {
		secMtime = st.ModTime()
	}
	writeLinksFile()
	return nil
}

type linkOut struct {
	Name      string `json:"name"`
	Role      string `json:"role"`
	Group     int64  `json:"group,omitempty"`
	GroupName string `json:"group_name,omitempty"`
	URL       string `json:"url"`
}

func linkURL(r *http.Request, tok string) string {
	host := cfg.Domain
	if host == "" {
		host = r.Host
	}
	return "https://" + host + "/k/" + tok
}

// GET /api/links?group=<id>: link của 1 group; group=0: link admin.
func apiLinks(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	g, _ := strconv.ParseInt(r.URL.Query().Get("group"), 10, 64)
	list := []linkOut{}
	for _, l := range allLinks() {
		if l.Group != g {
			continue
		}
		gn, _, _ := groupInfo(l.Group)
		list = append(list, linkOut{Name: l.Name, Role: l.Role, Group: l.Group, GroupName: gn, URL: linkURL(r, l.Token)})
	}
	jsonOut(w, map[string]any{"links": list, "me": u.Name})
}

func apiLinkCreate(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		Name    string
		Role    string
		GroupID int64 `json:"group_id"`
	}
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	name := strings.Join(strings.Fields(cleanName(in.Name)), "-")
	if name == "" || strings.Contains(name, "|") {
		jsonErr(w, 400, "tên link trống hoặc có dấu |")
		return
	}
	switch in.Role {
	case "member", "viewer":
		gn, _, archive := groupInfo(in.GroupID)
		if gn == "" || archive {
			jsonErr(w, 404, "không có group (group Lưu trữ không tạo link được)")
			return
		}
	case "admin":
		in.GroupID = 0
	default:
		jsonErr(w, 400, "quyền không hợp lệ")
		return
	}
	l := Link{Name: name, Role: in.Role, Group: in.GroupID, Token: randHex(16)}
	err := mutateSecrets(func(s *Secrets) error {
		for _, x := range s.Links {
			if strings.EqualFold(x.Name, name) {
				return fmt.Errorf("đã có link tên %q", name)
			}
		}
		s.Links = append(s.Links, l)
		return nil
	})
	if err != nil {
		jsonErr(w, 409, err.Error())
		return
	}
	gn, _, _ := groupInfo(l.Group)
	log.Printf("link: %s tạo %s (%s, group %d)", u.Name, name, in.Role, in.GroupID)
	jsonOut(w, linkOut{Name: l.Name, Role: l.Role, Group: l.Group, GroupName: gn, URL: linkURL(r, l.Token)})
}

func apiLinkDelete(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct{ Name string }
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	if in.Name == u.Name {
		jsonErr(w, 409, "không thu hồi được link bạn đang dùng")
		return
	}
	found := false
	if err := mutateSecrets(func(s *Secrets) error {
		out := s.Links[:0]
		for _, x := range s.Links {
			if x.Name == in.Name {
				found = true
				continue
			}
			out = append(out, x)
		}
		s.Links = out
		return nil
	}); err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	if !found {
		jsonErr(w, 404, "không có link")
		return
	}
	log.Printf("link: %s thu hồi %s", u.Name, in.Name)
	jsonOut(w, map[string]any{"ok": true})
}
