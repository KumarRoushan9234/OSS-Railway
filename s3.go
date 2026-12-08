package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Off-site copies of backups to any S3-compatible storage: AWS S3, Cloudflare R2, Backblaze B2, MinIO.
// Requests are signed with AWS Signature V4 and use path-style URLs (endpoint/bucket/key), which all of them accept.

type s3Target struct {
	endpoint, region, bucket, prefix, accessKey, secretKey string
}

var bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func (a *App) s3Target() s3Target {
	t := s3Target{
		endpoint: strings.TrimRight(a.setting("s3_endpoint"), "/"), region: a.setting("s3_region"), bucket: a.setting("s3_bucket"),
		prefix: strings.Trim(a.setting("s3_prefix"), "/"), accessKey: a.setting("s3_access_key"), secretKey: a.secretSetting("s3_secret"),
	}
	if t.region == "" {
		t.region = "us-east-1" // R2 and MinIO accept it too
	}
	return t
}

func (a *App) offsiteConfigured() bool {
	return a.setting("s3_endpoint") != "" && a.setting("s3_bucket") != "" && a.setting("s3_access_key") != "" && a.setting("s3_secret") != ""
}

func validS3Endpoint(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.User == nil
}

// uploadOffsite copies one backup file and records the result on its row.
func (a *App) uploadOffsite(backupID int64, service, path string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	t := a.s3Target()
	key := strings.TrimPrefix(t.prefix+"/"+service+"/"+fileName(path), "/")
	result := "ok"
	if err := t.putFile(ctx, key, path); err != nil {
		result = firstLine(err.Error())
		a.notify("backup_failed", 0, "Off-site copy of a "+service+" backup failed: "+result)
	}
	a.db.Exec(`UPDATE backups SET offsite = ? WHERE id = ?`, result, backupID)
}

func fileName(path string) string { return path[strings.LastIndexAny(path, `/\`)+1:] }

func (t s3Target) objectURL(key string) string {
	segs := strings.Split(key, "/")
	for i, s := range segs {
		segs[i] = s3Escape(s)
	}
	return t.endpoint + "/" + s3Escape(t.bucket) + "/" + strings.Join(segs, "/")
}

func (t s3Target) putFile(ctx context.Context, key, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return t.do(ctx, http.MethodPut, key, f, size, hex.EncodeToString(h.Sum(nil)))
}

// test writes and deletes a small object, so a wrong key, bucket or endpoint shows up at once.
func (t s3Target) test(ctx context.Context) error {
	key := strings.TrimPrefix(t.prefix+"/oss-railway-test.txt", "/")
	body := []byte("OSS Railway can write here.\n")
	sum := sha256.Sum256(body)
	if err := t.do(ctx, http.MethodPut, key, bytes.NewReader(body), int64(len(body)), hex.EncodeToString(sum[:])); err != nil {
		return err
	}
	empty := sha256.Sum256(nil)
	return t.do(ctx, http.MethodDelete, key, nil, 0, hex.EncodeToString(empty[:]))
}

func (t s3Target) do(ctx context.Context, method, key string, body io.Reader, size int64, payloadHash string) error {
	req, err := http.NewRequestWithContext(ctx, method, t.objectURL(key), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	amzDate := time.Now().UTC().Format("20060102T150405Z")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	headers := map[string]string{"host": req.URL.Host, "x-amz-date": amzDate, "x-amz-content-sha256": payloadHash}
	req.Header.Set("Authorization", signV4(method, req.URL.EscapedPath(), "", headers, payloadHash, t.region, t.accessKey, t.secretKey, amzDate))
	res, err := (&http.Client{Timeout: 30 * time.Minute}).Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach %s: %w", req.URL.Host, err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		var e struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		}
		xml.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e)
		if e.Code == "" {
			return fmt.Errorf("storage answered %s", res.Status)
		}
		return fmt.Errorf("storage answered %s: %s %s", res.Status, e.Code, e.Message)
	}
	return nil
}

// signV4 returns the Authorization header for AWS Signature Version 4 (service s3).
// headers holds every header to sign, with lowercase names.
func signV4(method, path, query string, headers map[string]string, payloadHash, region, accessKey, secretKey, amzDate string) string {
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canon strings.Builder
	for _, k := range names {
		canon.WriteString(k + ":" + strings.TrimSpace(headers[k]) + "\n")
	}
	signed := strings.Join(names, ";")
	request := strings.Join([]string{method, path, query, canon.String(), signed, payloadHash}, "\n")
	day := amzDate[:8]
	scope := day + "/" + region + "/s3/aws4_request"
	sum := sha256.Sum256([]byte(request))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	key := hmacSHA256([]byte("AWS4"+secretKey), day)
	for _, part := range []string{region, "s3", "aws4_request"} {
		key = hmacSHA256(key, part)
	}
	sig := hex.EncodeToString(hmacSHA256(key, toSign))
	return "AWS4-HMAC-SHA256 Credential=" + accessKey + "/" + scope + ",SignedHeaders=" + signed + ",Signature=" + sig
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// s3Escape percent-encodes one path segment the way S3 expects (RFC 3986 unreserved characters kept).
func s3Escape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// POST /api/settings/test-s3
func (a *App) handleTestS3(w http.ResponseWriter, r *http.Request) {
	if !a.offsiteConfigured() {
		httpError(w, http.StatusBadRequest, "fill in the endpoint, bucket, access key and secret first")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := a.s3Target().test(ctx); err != nil {
		httpError(w, http.StatusBadGateway, firstLine(err.Error()))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
