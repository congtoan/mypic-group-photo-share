// Package s3 là client S3 tối giản (PUT/HEAD/DELETE object, LIST, DeleteObjects theo lô) tự ký AWS SigV4,
// chỉ dùng thư viện chuẩn. Dùng cho Linode Object Storage (path-style URL).
//
// Vì sao không dùng aws-sdk-go-v2: chỉ cần 3 thao tác, tránh hàng chục module phụ thuộc,
// binary nhỏ, và kiểm soát được hành vi mạng:
//   - Giữ kết nối keep-alive, mỗi đích một Transport riêng (MaxIdleConnsPerHost = số worker).
//   - KHÔNG gửi "Expect: 100-continue" (boto3 có gửi, làm mỗi PUT tốn thêm 1 RTT, đo 27/11).
//   - Gửi Content-MD5 và so ETag trả về với MD5 nội dung (S3 PUT một phần: ETag = md5 hex).
package s3

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Target là một đích S3 (một bucket ở một region).
type Target struct {
	ID       string `json:"id"`       // tên ngắn, ví dụ "ord", "fra"
	Endpoint string `json:"endpoint"` // https://us-ord-1.linodeobjects.com
	Region   string `json:"region"`   // us-ord-1 (Linode dùng tên cluster làm region khi ký)
	Bucket   string `json:"bucket"`
	Prefix   string `json:"prefix"`  // ví dụ "_cache_html/"
	Workers  int    `json:"workers"` // số PUT song song tới đích này
}

// Client gửi request đã ký tới một Target.
type Client struct {
	T         Target
	accessKey string
	secretKey string
	http      *http.Client
	stream    *http.Client // không giới hạn thời gian tổng: GET file lớn (zip, kiểm hash)
	host      string
	scheme    string
}

func New(t Target, accessKey, secretKey string) (*Client, error) {
	u, err := url.Parse(t.Endpoint)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("endpoint không hợp lệ %q", t.Endpoint)
	}
	if t.Workers <= 0 {
		t.Workers = 8
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          t.Workers * 2,
		MaxIdleConnsPerHost:   t.Workers * 2,
		MaxConnsPerHost:       t.Workers * 2,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ForceAttemptHTTP2:     false, // HTTP/1.1, nhiều kết nối song song: dễ đo, dễ đoán
	}
	return &Client{
		T: t, accessKey: accessKey, secretKey: secretKey,
		http:   &http.Client{Transport: tr, Timeout: 60 * time.Second},
		stream: &http.Client{Transport: tr},
		host:   u.Host, scheme: u.Scheme,
	}, nil
}

// PutResult là kết quả một lần PUT.
type PutResult struct {
	Status   int
	ETag     string
	Duration time.Duration
}

// Put ghi object. headers thêm (Content-Type, Cache-Control, x-amz-acl...) đều được ký.
// Trả lỗi nếu HTTP khác 200 hoặc ETag khác MD5 nội dung.
func (c *Client) Put(ctx context.Context, key string, body []byte, headers map[string]string) (PutResult, error) {
	sum := md5.Sum(body)
	h := map[string]string{"content-md5": base64.StdEncoding.EncodeToString(sum[:])}
	for k, v := range headers {
		h[strings.ToLower(k)] = v
	}
	start := time.Now()
	resp, err := c.do(ctx, http.MethodPut, key, body, h)
	r := PutResult{Duration: time.Since(start)}
	if err != nil {
		return r, err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	r.Status = resp.StatusCode
	r.ETag = strings.Trim(resp.Header.Get("ETag"), `"`)
	if resp.StatusCode != http.StatusOK {
		return r, fmt.Errorf("PUT %s: HTTP %d %s", key, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if want := hex.EncodeToString(sum[:]); r.ETag != want {
		return r, fmt.Errorf("PUT %s: ETag %s khác md5 %s", key, r.ETag, want)
	}
	return r, nil
}

// Delete xóa object (dùng để dọn object test).
func (c *Client) Delete(ctx context.Context, key string) error {
	resp, err := c.do(ctx, http.MethodDelete, key, nil, map[string]string{})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("DELETE %s: HTTP %d", key, resp.StatusCode)
	}
	return nil
}

// Head trả HTTP status và ETag của object (404 nếu không có).
func (c *Client) Head(ctx context.Context, key string) (int, string, error) {
	resp, err := c.do(ctx, http.MethodHead, key, nil, map[string]string{})
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, strings.Trim(resp.Header.Get("ETag"), `"`), nil
}

// ---------------------------------------------------------------------------------------
// AWS Signature Version 4

// ListResult: một object trong danh sách.
type ListResult struct {
	Key  string
	Size int64
}

// List liệt kê mọi object có prefix (ListObjectsV2, 1.000 object mỗi trang), gọi fn cho từng object.
// Dùng để biết object nào thật sự có trên S3 trước khi xóa (server và S3 có thể lệch nhau).
func (c *Client) List(ctx context.Context, prefix string, fn func(ListResult)) error {
	token := ""
	for {
		q := map[string]string{"list-type": "2", "max-keys": "1000", "prefix": prefix}
		if token != "" {
			q["continuation-token"] = token
		}
		resp, err := c.doQ(ctx, http.MethodGet, "", q, nil, map[string]string{})
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("LIST %s: HTTP %d %.200s", prefix, resp.StatusCode, raw)
		}
		var r struct {
			Contents []struct {
				Key  string `xml:"Key"`
				Size int64  `xml:"Size"`
			} `xml:"Contents"`
			IsTruncated bool   `xml:"IsTruncated"`
			NextToken   string `xml:"NextContinuationToken"`
		}
		if err := xml.Unmarshal(raw, &r); err != nil {
			return fmt.Errorf("LIST: XML lỗi: %w", err)
		}
		for _, o := range r.Contents {
			fn(ListResult{Key: o.Key, Size: o.Size})
		}
		if !r.IsTruncated || r.NextToken == "" {
			return nil
		}
		token = r.NextToken
	}
}

// DeleteMany xóa tối đa 1.000 object trong một request (DeleteObjects, chế độ Quiet).
// Trả về các key bị lỗi kèm lý do.
func (c *Client) DeleteMany(ctx context.Context, keys []string) (map[string]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	if len(keys) > 1000 {
		return nil, fmt.Errorf("DeleteMany: tối đa 1000 key, nhận %d", len(keys))
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Delete><Quiet>true</Quiet>`)
	for _, k := range keys {
		b.WriteString("<Object><Key>")
		xml.EscapeText(&b, []byte(k))
		b.WriteString("</Key></Object>")
	}
	b.WriteString("</Delete>")
	body := b.Bytes()
	sum := md5.Sum(body)
	resp, err := c.doQ(ctx, http.MethodPost, "", map[string]string{"delete": ""}, body,
		map[string]string{"content-md5": base64.StdEncoding.EncodeToString(sum[:]), "content-type": "application/xml"})
	if err != nil {
		return nil, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("DeleteObjects: HTTP %d %.200s", resp.StatusCode, raw)
	}
	var r struct {
		Errors []struct {
			Key     string `xml:"Key"`
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		} `xml:"Error"`
	}
	xml.Unmarshal(raw, &r)
	failed := map[string]string{}
	for _, e := range r.Errors {
		failed[e.Key] = e.Code + " " + e.Message
	}
	return failed, nil
}

func (c *Client) do(ctx context.Context, method, key string, body []byte, h map[string]string) (*http.Response, error) {
	return c.doQ(ctx, method, key, nil, body, h)
}

// canonQuery: query string chuẩn của SigV4 (sắp theo tên, mã hóa RFC 3986, "delete" thành "delete=").
func canonQuery(q map[string]string) string {
	if len(q) == 0 {
		return ""
	}
	ks := make([]string, 0, len(q))
	for k := range q {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	parts := make([]string, len(ks))
	for i, k := range ks {
		parts[i] = encodePath(k) + "=" + strings.ReplaceAll(encodePath(q[k]), "/", "%2F")
	}
	return strings.Join(parts, "&")
}

func (c *Client) doQ(ctx context.Context, method, key string, query map[string]string, body []byte, h map[string]string) (*http.Response, error) {
	return c.doQC(ctx, c.http, method, key, query, body, h)
}

func (c *Client) doQC(ctx context.Context, hc *http.Client, method, key string, query map[string]string, body []byte, h map[string]string) (*http.Response, error) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	payloadHash := sha256Hex(body)

	h["host"] = c.host
	h["x-amz-date"] = amzDate
	h["x-amz-content-sha256"] = payloadHash

	canonURI := "/" + c.T.Bucket + "/" + encodePath(key)

	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		ch.WriteString(k + ":" + strings.TrimSpace(h[k]) + "\n")
	}
	signed := strings.Join(names, ";")
	cq := canonQuery(query)
	canonReq := strings.Join([]string{method, canonURI, cq, ch.String(), signed, payloadHash}, "\n")

	scope := date + "/" + c.T.Region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonReq))
	k := hmacSHA256([]byte("AWS4"+c.secretKey), date)
	k = hmacSHA256(k, c.T.Region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	auth := "AWS4-HMAC-SHA256 Credential=" + c.accessKey + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + sig

	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	u := c.scheme + "://" + c.host + canonURI
	if cq != "" {
		u += "?" + cq
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	for _, k := range names {
		if k == "host" {
			continue
		}
		req.Header.Set(k, h[k])
	}
	req.Header.Set("Authorization", auth)
	if body != nil {
		req.ContentLength = int64(len(body))
	}
	return hc.Do(req)
}

// encodePath mã hóa từng đoạn của key theo RFC 3986 (giữ "/"), đúng yêu cầu ký của S3.
func encodePath(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		var b strings.Builder
		for _, c := range []byte(p) {
			if ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, "%%%02X", c)
			}
		}
		parts[i] = b.String()
	}
	return strings.Join(parts, "/")
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}
