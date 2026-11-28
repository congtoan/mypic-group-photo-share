package s3

// Phần bổ sung cho MyPic: presigned URL (trình duyệt PUT/GET thẳng với S3),
// multipart upload (video lớn), copy, GET dạng stream.

import (
	"context"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Presign tạo URL đã ký (SigV4 query string), chỉ ký header host, payload UNSIGNED-PAYLOAD.
// at là thời điểm ký: truyền một mốc cố định (ví dụ đầu ngày UTC) để URL giống nhau trong
// cả ngày, nhờ vậy trình duyệt cache được thumbnail. expires tối đa 7 ngày.
func (c *Client) Presign(method, key string, query map[string]string, at time.Time, expires time.Duration) string {
	at = at.UTC()
	amzDate := at.Format("20060102T150405Z")
	date := at.Format("20060102")
	scope := date + "/" + c.T.Region + "/s3/aws4_request"
	q := map[string]string{}
	for k, v := range query {
		q[k] = v
	}
	q["X-Amz-Algorithm"] = "AWS4-HMAC-SHA256"
	q["X-Amz-Credential"] = c.accessKey + "/" + scope
	q["X-Amz-Date"] = amzDate
	q["X-Amz-Expires"] = strconv.Itoa(int(expires.Seconds()))
	q["X-Amz-SignedHeaders"] = "host"
	canonURI := "/" + c.T.Bucket + "/" + encodePath(key)
	cq := canonQuery(q)
	canonReq := strings.Join([]string{method, canonURI, cq, "host:" + c.host + "\n", "host", "UNSIGNED-PAYLOAD"}, "\n")
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonReq))
	k := hmacSHA256([]byte("AWS4"+c.secretKey), date)
	k = hmacSHA256(k, c.T.Region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	return c.scheme + "://" + c.host + canonURI + "?" + cq + "&X-Amz-Signature=" + sig
}

// Get mở object dạng stream (người gọi phải Close). Trả lỗi nếu khác 200.
func (c *Client) Get(ctx context.Context, key string) (*http.Response, error) {
	resp, err := c.doQC(ctx, c.stream, http.MethodGet, key, nil, nil, map[string]string{})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: HTTP %d %s", key, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

// HeadSize trả về kích thước object (status != 200 thì lỗi).
func (c *Client) HeadSize(ctx context.Context, key string) (int64, error) {
	resp, err := c.do(ctx, http.MethodHead, key, nil, map[string]string{})
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HEAD %s: HTTP %d", key, resp.StatusCode)
	}
	return resp.ContentLength, nil
}

// CreateMultipart bắt đầu multipart upload, trả UploadId.
func (c *Client) CreateMultipart(ctx context.Context, key, contentType string) (string, error) {
	h := map[string]string{}
	if contentType != "" {
		h["content-type"] = contentType
	}
	resp, err := c.doQ(ctx, http.MethodPost, key, map[string]string{"uploads": ""}, nil, h)
	if err != nil {
		return "", err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("CreateMultipart %s: HTTP %d %.200s", key, resp.StatusCode, raw)
	}
	var r struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(raw, &r); err != nil || r.UploadID == "" {
		return "", fmt.Errorf("CreateMultipart: không đọc được UploadId: %.200s", raw)
	}
	return r.UploadID, nil
}

// Part là một phần đã upload.
type Part struct {
	Number int    `xml:"PartNumber"`
	ETag   string `xml:"ETag"`
	Size   int64  `xml:"Size"`
}

// ListParts liệt kê các phần đã upload (dùng thay cho việc trình duyệt đọc ETag,
// vì CORS của bucket không expose header ETag).
func (c *Client) ListParts(ctx context.Context, key, uploadID string) ([]Part, error) {
	var all []Part
	marker := ""
	for {
		q := map[string]string{"uploadId": uploadID, "max-parts": "1000"}
		if marker != "" {
			q["part-number-marker"] = marker
		}
		resp, err := c.doQ(ctx, http.MethodGet, key, q, nil, map[string]string{})
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("ListParts %s: HTTP %d %.200s", key, resp.StatusCode, raw)
		}
		var r struct {
			Parts       []Part `xml:"Part"`
			IsTruncated bool   `xml:"IsTruncated"`
			Next        string `xml:"NextPartNumberMarker"`
		}
		if err := xml.Unmarshal(raw, &r); err != nil {
			return nil, fmt.Errorf("ListParts: XML lỗi: %w", err)
		}
		all = append(all, r.Parts...)
		if !r.IsTruncated || r.Next == "" {
			break
		}
		marker = r.Next
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Number < all[j].Number })
	return all, nil
}

// CompleteMultipart ghép các phần thành một object duy nhất.
func (c *Client) CompleteMultipart(ctx context.Context, key, uploadID string, parts []Part) error {
	var b strings.Builder
	b.WriteString("<CompleteMultipartUpload>")
	for _, p := range parts {
		fmt.Fprintf(&b, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", p.Number, xmlEsc(p.ETag))
	}
	b.WriteString("</CompleteMultipartUpload>")
	resp, err := c.doQC(ctx, c.stream, http.MethodPost, key, map[string]string{"uploadId": uploadID}, []byte(b.String()),
		map[string]string{"content-type": "application/xml"})
	if err != nil {
		return err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	// S3 có thể trả 200 kèm <Error> trong body
	if resp.StatusCode != http.StatusOK || strings.Contains(string(raw), "<Error>") {
		return fmt.Errorf("CompleteMultipart %s: HTTP %d %.300s", key, resp.StatusCode, raw)
	}
	return nil
}

// AbortMultipart hủy multipart upload dở dang (giải phóng các phần đã gửi).
func (c *Client) AbortMultipart(ctx context.Context, key, uploadID string) error {
	resp, err := c.doQ(ctx, http.MethodDelete, key, map[string]string{"uploadId": uploadID}, nil, map[string]string{})
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("AbortMultipart %s: HTTP %d", key, resp.StatusCode)
	}
	return nil
}

func xmlEsc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}
