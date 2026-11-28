package main

// play.go: bản phát H.264 (h/<id>.mp4) cho video Live Photo (MOV iPhone) và Motion Photo.
// Các video này thường là HEVC, Firefox và máy cũ không phát được. ffmpeg đọc thẳng từ S3
// qua presigned URL, encode 1 luồng, ưu tiên thấp (nice), cạnh dài tối đa 1280px.
// File gốc không đổi. Video đã là H.264 thì bỏ qua (trình duyệt nào cũng phát được).
//
// Cột items.play: 0 = chưa xử lý, >0 = dung lượng bản H.264, -1 = không cần, -2 = lỗi tạm.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const playMaxSrc = 300 << 20

func playPending() {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return
	}
	for {
		items, err := queryItems(`play=0 AND status IN ('ready','trashed') AND ((kind='image' AND motion>0) OR (kind='video' AND live_of<>'')) ORDER BY created_at LIMIT 1`)
		if err != nil || len(items) == 0 {
			return
		}
		it := items[0]
		n, err := playMake(it)
		if err != nil {
			log.Printf("h264 %s %s: %v", it.ID, it.Filename, err)
			n = -2
		}
		db.Exec(`UPDATE items SET play=? WHERE id=?`, n, it.ID)
	}
}

func playMake(it *Item) (int64, error) {
	src, size := it.S3Key, it.Size
	if it.Kind == "image" {
		src, size = motionKey(it), it.Motion
	}
	if size > playMaxSrc {
		return -1, nil
	}
	url := s3c.Presign(http.MethodGet, src, nil, time.Now(), 2*time.Hour)
	ctx, cancel := context.WithTimeout(bg, 15*time.Minute)
	defer cancel()

	pr, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_name,pix_fmt", "-of", "csv=p=0", url).Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe: %v", err)
	}
	if p := strings.TrimSpace(string(pr)); p == "h264,yuv420p" {
		return -1, nil
	}

	tmp := filepath.Join(os.TempDir(), "mypic-h264-"+it.ID+".mp4")
	defer os.Remove(tmp)
	start := time.Now()
	cmd := exec.CommandContext(ctx, "nice", "-n", "15", "ffmpeg", "-v", "error", "-y", "-threads", "1",
		"-i", url, "-map", "0:v:0", "-map", "0:a:0?",
		"-vf", "scale=w='min(1280,iw)':h='min(1280,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p", "-profile:v", "high",
		"-c:a", "aac", "-b:a", "96k", "-movflags", "+faststart", "-map_metadata", "-1", tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		o := strings.TrimSpace(string(out))
		if len(o) > 400 {
			o = o[len(o)-400:]
		}
		return 0, fmt.Errorf("ffmpeg: %v: %s", err, o)
	}
	b, err := os.ReadFile(tmp)
	if err != nil || len(b) == 0 {
		return 0, fmt.Errorf("đọc bản H.264: %v", err)
	}
	if _, err := s3c.Put(ctx, playKey(it), b, map[string]string{"Content-Type": "video/mp4"}); err != nil {
		return 0, err
	}
	log.Printf("h264 %s %s: %d → %d byte (%s)", it.ID, it.Filename, size, len(b), time.Since(start).Round(100*time.Millisecond))
	return int64(len(b)), nil
}

// ---------- HEIC: trình duyệt giải mã (libheif WASM) rồi gửi thumbnail + bản xem lên S3

func apiDerive(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct{ ID string }
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	it, err := getItem(in.ID)
	if err != nil || it.Kind != "image" || it.Status == "uploading" || !u.okAlbum(it.AlbumID) {
		jsonErr(w, 404, "không có ảnh")
		return
	}
	if it.HasThumb && it.HasPreview {
		jsonOut(w, map[string]any{"done": true})
		return
	}
	jsonOut(w, map[string]any{
		"thumb_put":   s3c.Presign(http.MethodPut, thumbKey(it), nil, time.Now(), time.Hour),
		"preview_put": s3c.Presign(http.MethodPut, previewKey(it), nil, time.Now(), time.Hour),
	})
}

func apiDerived(w http.ResponseWriter, r *http.Request, u *ctxUser) {
	var in struct {
		ID            string
		Width, Height int
	}
	if readJSON(r, &in) != nil {
		jsonErr(w, 400, "sai dữ liệu")
		return
	}
	it, err := getItem(in.ID)
	if err != nil || it.Kind != "image" || !u.okAlbum(it.AlbumID) {
		jsonErr(w, 404, "không có ảnh")
		return
	}
	_, e1 := s3c.HeadSize(bg, thumbKey(it))
	_, e2 := s3c.HeadSize(bg, previewKey(it))
	if e1 != nil || e2 != nil {
		jsonErr(w, 409, "S3 chưa có thumbnail / bản xem")
		return
	}
	db.Exec(`UPDATE items SET has_thumb=1, has_preview=1,
 width=CASE WHEN width=0 THEN ? ELSE width END, height=CASE WHEN height=0 THEN ? ELSE height END WHERE id=?`,
		in.Width, in.Height, it.ID)
	log.Printf("heic %s %s: đã có thumbnail + bản xem (giải mã trên trình duyệt, by %s)", it.ID, it.Filename, u.Name)
	jsonOut(w, map[string]any{"ok": true})
}
