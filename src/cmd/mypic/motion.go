package main

// motion.go: Motion Photo (Google / Samsung / Xiaomi / tool motionphoto.py):
// ảnh JPEG hoặc HEIC có video MP4 nối ở cuối file. Worker đọc file từ S3, tìm video,
// cắt ra m/<id>.mp4 (giữ nguyên byte, không encode lại) để trình duyệt phát như Live Photo.
// File gốc trên S3 không bị đụng tới.
//
// Cột items.motion: 0 = chưa kiểm, -1 = không có video, >0 = dung lượng video đã cắt.

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log"
	"regexp"
	"strconv"
	"time"
)

const motionMaxFile = 48 << 20 // ảnh lớn hơn thì bỏ qua (giữ RAM dưới MemoryMax)

var (
	reMotionFlag = regexp.MustCompile(`(?:MotionPhoto|MicroVideo)(?:="1"|>1<)`)
	reMicroOff   = regexp.MustCompile(`MicroVideoOffset(?:="|>)(\d+)`)
	reCItem      = regexp.MustCompile(`(?s)<Container:Item\b(.*?)(?:/>|</Container:Item>)`)
	reIAttr      = regexp.MustCompile(`Item:(\w+)(?:="([^"]*)"|>([^<]*)<)`)
	samsungMark  = []byte("MotionPhoto_Data")
)

// findMotionVideo trả về [start, end) của MP4 nhúng, hoặc -1 nếu không có.
func findMotionVideo(d []byte) (int, int) {
	head := d
	if len(head) > 1<<20 {
		head = head[:1<<20]
	}
	var cands []int
	if reMotionFlag.Match(head) {
		// Google Motion Photo v1 / Samsung mới: Container:Directory, video = các item tính từ cuối file
		items := reCItem.FindAllSubmatch(head, -1)
		vidIdx, lens, pads := -1, make([]int, len(items)), make([]int, len(items))
		for i, m := range items {
			for _, a := range reIAttr.FindAllSubmatch(m[1], -1) {
				v := string(a[2]) + string(a[3])
				switch string(a[1]) {
				case "Semantic":
					if v == "MotionPhoto" && vidIdx < 0 {
						vidIdx = i
					}
				case "Length":
					lens[i], _ = strconv.Atoi(v)
				case "Padding":
					pads[i], _ = strconv.Atoi(v)
				}
			}
		}
		if vidIdx > 0 {
			tail, tailPad := 0, 0
			for i := vidIdx; i < len(items); i++ {
				tail += lens[i]
				tailPad += lens[i] + pads[i]
			}
			if tail > 0 {
				cands = append(cands, len(d)-tail, len(d)-tailPad)
			}
		}
		// Google MicroVideo (bản cũ): offset tính từ cuối file
		if m := reMicroOff.FindSubmatch(head); m != nil {
			if off, _ := strconv.Atoi(string(m[1])); off > 0 {
				cands = append(cands, len(d)-off)
			}
		}
	}
	// Samsung bản cũ: "MotionPhoto_Data" rồi tới video
	if i := bytes.LastIndex(d, samsungMark); i > 0 {
		cands = append(cands, i+len(samsungMark))
	}
	for _, s := range cands {
		// chấp nhận lệch vài byte (padding), video phải bắt đầu bằng box ftyp
		for k := s; k >= 0 && k < s+64 && k+8 <= len(d); k++ {
			if string(d[k+4:k+8]) == "ftyp" {
				if end := mp4End(d, k); end > k {
					return k, end
				}
			}
		}
	}
	return -1, -1
}

// mp4End đi qua các box cấp cao nhất, dừng ở phần không phải MP4 (vd. trailer SEFT của Samsung).
func mp4End(d []byte, start int) int {
	p, hasMoov := start, false
	for p+8 <= len(d) {
		sz := int64(binary.BigEndian.Uint32(d[p:]))
		typ := d[p+4 : p+8]
		for _, c := range typ {
			if c < 0x20 || c > 0x7e {
				goto done
			}
		}
		if sz == 1 && p+16 <= len(d) {
			sz = int64(binary.BigEndian.Uint64(d[p+8:]))
		} else if sz == 0 {
			sz = int64(len(d) - p)
		}
		if sz < 8 || int64(p)+sz > int64(len(d)) {
			break
		}
		if string(typ) == "moov" {
			hasMoov = true
		}
		p += int(sz)
	}
done:
	if !hasMoov {
		return -1
	}
	return p
}

// motionPending kiểm tra ảnh đã upload (và đã verify) xem có video nhúng không.
func motionPending() {
	for {
		items, err := queryItems(`kind='image' AND motion=0 AND status IN ('ready','trashed') AND verified<>0 ORDER BY created_at LIMIT 1`)
		if err != nil || len(items) == 0 {
			return
		}
		it := items[0]
		n, err := motionCheck(it)
		if err != nil {
			log.Printf("motion %s %s: %v", it.ID, it.Filename, err)
			n = -2 // lỗi tạm: housekeeping cho thử lại
		}
		db.Exec(`UPDATE items SET motion=? WHERE id=?`, n, it.ID)
	}
}

func motionCheck(it *Item) (int64, error) {
	if it.Size > motionMaxFile {
		return -1, nil
	}
	ctx, cancel := context.WithTimeout(bg, 5*time.Minute)
	defer cancel()
	resp, err := s3c.Get(ctx, it.S3Key)
	if err != nil {
		return 0, err
	}
	d, err := io.ReadAll(io.LimitReader(resp.Body, motionMaxFile+1))
	resp.Body.Close()
	if err != nil {
		return 0, err
	}
	s, e := findMotionVideo(d)
	if s < 0 {
		return -1, nil
	}
	if _, err := s3c.Put(ctx, motionKey(it), d[s:e], map[string]string{"Content-Type": "video/mp4"}); err != nil {
		return 0, err
	}
	log.Printf("motion %s %s: video nhúng %d byte (offset %d)", it.ID, it.Filename, e-s, s)
	return int64(e - s), nil
}
