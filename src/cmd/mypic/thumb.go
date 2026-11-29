package main

// thumb.go: thumbnail dự phòng cho video. Bình thường trình duyệt người gửi tự trích một khung hình làm
// thumbnail. Có trường hợp trình duyệt đọc được thông tin (kích thước, thời lượng) nhưng không vẽ được
// khung hình (hay gặp ở Safari trên iPhone), video vẫn upload đủ nhưng không có thumbnail.
// Worker này lấy 1 khung bằng ffmpeg (đọc thẳng từ S3 qua presigned URL) và lưu vào t/<ym>/<id>.jpg.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var thumbFailed sync.Map // id video đã thử nhưng lỗi: không thử lại tới lần khởi động sau

func thumbPending() {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return
	}
	items, err := queryItems(`kind='video' AND has_thumb=0 AND live_of='' AND status IN ('ready','trashed') AND verified<>0 ORDER BY created_at`)
	if err != nil {
		return
	}
	for _, it := range items {
		if _, bad := thumbFailed.Load(it.ID); bad {
			continue
		}
		if err := videoThumb(it); err != nil {
			log.Printf("thumb %s %s: %v", it.ID, it.Filename, err)
			thumbFailed.Store(it.ID, true)
			continue
		}
		db.Exec(`UPDATE items SET has_thumb=1 WHERE id=?`, it.ID)
	}
}

func videoThumb(it *Item) error {
	ctx, cancel := context.WithTimeout(bg, 5*time.Minute)
	defer cancel()
	url := s3c.Presign(http.MethodGet, it.S3Key, nil, time.Now(), time.Hour)
	ss := "0.5"
	if it.Duration > 0 && it.Duration < 1.5 {
		ss = "0"
	}
	tmp := filepath.Join(os.TempDir(), "mypic-thumb-"+it.ID+".jpg")
	defer os.Remove(tmp)
	start := time.Now()
	// ffmpeg tự xoay theo metadata (video dọc của iPhone), cạnh dài tối đa 640px như thumbnail của trình duyệt
	cmd := exec.CommandContext(ctx, "nice", "-n", "15", "ffmpeg", "-v", "error", "-y", "-threads", "1",
		"-ss", ss, "-i", url, "-frames:v", "1",
		"-vf", "scale=w='min(640,iw)':h='min(640,ih)':force_original_aspect_ratio=decrease", "-q:v", "4", tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		o := strings.TrimSpace(string(out))
		if len(o) > 300 {
			o = o[len(o)-300:]
		}
		return fmt.Errorf("ffmpeg: %v: %s", err, o)
	}
	b, err := os.ReadFile(tmp)
	if err != nil || len(b) == 0 {
		return fmt.Errorf("không có khung hình: %v", err)
	}
	if _, err := s3c.Put(ctx, thumbKey(it), b, map[string]string{"Content-Type": "image/jpeg"}); err != nil {
		return err
	}
	log.Printf("thumb %s %s: tạo thumbnail video trên server (%d byte, %s)", it.ID, it.Filename, len(b), time.Since(start).Round(100*time.Millisecond))
	return nil
}
