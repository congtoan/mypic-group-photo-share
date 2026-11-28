// mypic-pull: tải toàn bộ ảnh/video gốc từ MyPic về máy, theo thư mục <Group>/<Album>.
// Chạy lại bao nhiêu lần cũng được: file đã có (đúng dung lượng) thì bỏ qua.
//
//	mypic-pull -url https://mypic.example.com -token <admin-token> -out D:\MyPic
//
// Có thể đặt token trong biến môi trường MYPIC_TOKEN, hoặc dán nguyên link admin vào -token.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type item struct {
	ID       string `json:"id"`
	Group    string `json:"group"`
	Album    string `json:"album"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	TakenAt  int64  `json:"taken_at"`
	Created  int64  `json:"created_at"`
	URL      string `json:"url"`
}

func main() {
	base := flag.String("url", os.Getenv("MYPIC_URL"), "địa chỉ MyPic, vd. https://mypic.example.com (hoặc biến MYPIC_URL)")
	token := flag.String("token", os.Getenv("MYPIC_TOKEN"), "token admin (hoặc dán cả link /k/...)")
	outDir := flag.String("out", "MyPic", "thư mục lưu")
	group := flag.String("group", "", "chỉ tải group này (để trống = tất cả)")
	album := flag.String("album", "", "chỉ tải album này (để trống = tất cả)")
	jobs := flag.Int("j", 4, "số file tải song song")
	noVerify := flag.Bool("no-verify", false, "không kiểm SHA-256 sau khi tải")
	flag.Parse()

	if *base == "" {
		die("thiếu -url (địa chỉ MyPic, vd. https://mypic.example.com)")
	}
	tok := *token
	if i := strings.Index(tok, "/k/"); i >= 0 {
		tok = tok[i+3:]
	}
	if tok == "" {
		fmt.Print("Dán link admin hoặc token: ")
		s, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		tok = strings.TrimSpace(s)
		if i := strings.Index(tok, "/k/"); i >= 0 {
			tok = tok[i+3:]
		}
	}
	req, _ := http.NewRequest("GET", strings.TrimRight(*base, "/")+"/api/export", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		die("không kết nối được: %v", err)
	}
	if resp.StatusCode != 200 {
		die("server trả HTTP %d (token sai?)", resp.StatusCode)
	}
	var list struct{ Items []item }
	json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()

	var todo []item
	var todoBytes int64
	used := map[string]bool{}
	for _, it := range list.Items {
		if (*group != "" && it.Group != *group) || (*album != "" && it.Album != *album) {
			continue
		}
		p := uniq(used, filepath.Join(*outDir, safe(it.Group), safe(it.Album), safe(it.Filename)))
		if st, err := os.Stat(p); err == nil && st.Size() == it.Size {
			continue
		}
		it.Filename = p // dùng làm đường dẫn đích
		todo = append(todo, it)
		todoBytes += it.Size
	}
	fmt.Printf("%d file trên server, cần tải %d file (%s)\n", len(list.Items), len(todo), human(todoBytes))
	if len(todo) == 0 {
		return
	}

	var done, failed int32
	var bytes int64
	start := time.Now()
	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(2 * time.Second)
		for {
			select {
			case <-t.C:
				b := atomic.LoadInt64(&bytes)
				sp := float64(b) / time.Since(start).Seconds()
				fmt.Printf("\r  %d/%d file  %s / %s  %s/s     ", atomic.LoadInt32(&done), len(todo), human(b), human(todoBytes), human(int64(sp)))
			case <-stop:
				return
			}
		}
	}()
	ch := make(chan item)
	var wg sync.WaitGroup
	for i := 0; i < *jobs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range ch {
				var err error
				for try := 1; try <= 4; try++ {
					if err = fetch(it, &bytes, !*noVerify); err == nil {
						break
					}
					time.Sleep(time.Duration(try*try) * time.Second)
				}
				if err != nil {
					atomic.AddInt32(&failed, 1)
					fmt.Printf("\nLỖI %s: %v\n", it.Filename, err)
				}
				atomic.AddInt32(&done, 1)
			}
		}()
	}
	for _, it := range todo {
		ch <- it
	}
	close(ch)
	wg.Wait()
	close(stop)
	fmt.Printf("\nXong: %d file, %s trong %s. Lỗi: %d\n", len(todo)-int(failed), human(atomic.LoadInt64(&bytes)), time.Since(start).Round(time.Second), failed)
	if failed > 0 {
		fmt.Println("Chạy lại lệnh để tải tiếp các file lỗi.")
		os.Exit(1)
	}
}

func fetch(it item, counter *int64, verify bool) error {
	if err := os.MkdirAll(filepath.Dir(it.Filename), 0755); err != nil {
		return err
	}
	resp, err := http.Get(it.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp := it.Filename + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h, countW{counter}), resp.Body)
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if n != it.Size {
		os.Remove(tmp)
		return fmt.Errorf("thiếu dữ liệu %d/%d", n, it.Size)
	}
	if verify && it.SHA256 != "" && hex.EncodeToString(h.Sum(nil)) != it.SHA256 {
		os.Remove(tmp)
		return fmt.Errorf("SHA-256 không khớp")
	}
	if err := os.Rename(tmp, it.Filename); err != nil {
		return err
	}
	t := it.TakenAt
	if t == 0 {
		t = it.Created
	}
	os.Chtimes(it.Filename, time.Unix(t, 0), time.Unix(t, 0))
	return nil
}

type countW struct{ n *int64 }

func (c countW) Write(p []byte) (int, error) { atomic.AddInt64(c.n, int64(len(p))); return len(p), nil }

func safe(s string) string {
	r := strings.NewReplacer("<", "_", ">", "_", ":", "_", "\"", "_", "/", "_", "\\", "_", "|", "_", "?", "_", "*", "_")
	s = strings.TrimRight(r.Replace(s), ". ")
	if s == "" {
		s = "_"
	}
	return s
}

func uniq(used map[string]bool, p string) string {
	k := strings.ToLower(p)
	if !used[k] {
		used[k] = true
		return p
	}
	ext := filepath.Ext(p)
	b := strings.TrimSuffix(p, ext)
	for i := 2; ; i++ {
		c := fmt.Sprintf("%s (%d)%s", b, i, ext)
		if !used[strings.ToLower(c)] {
			used[strings.ToLower(c)] = true
			return c
		}
	}
}

func human(b int64) string {
	f := float64(b)
	for _, u := range []string{"B", "KB", "MB", "GB"} {
		if f < 1024 {
			return fmt.Sprintf("%.1f %s", f, u)
		}
		f /= 1024
	}
	return fmt.Sprintf("%.1f TB", f)
}

func die(f string, a ...any) {
	fmt.Fprintf(os.Stderr, f+"\n", a...)
	os.Exit(1)
}
