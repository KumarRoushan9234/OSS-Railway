package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// The example from AWS's Signature Version 4 documentation for S3 ("GET Object").
func TestSignV4MatchesAWSExample(t *testing.T) {
	got := signV4("GET", "/test.txt", "", map[string]string{
		"host": "examplebucket.s3.amazonaws.com", "range": "bytes=0-9",
		"x-amz-content-sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"x-amz-date":           "20130524T000000Z",
	}, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "us-east-1",
		"AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "20130524T000000Z")
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=host;range;x-amz-content-sha256;x-amz-date,Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got != want {
		t.Errorf("signature:\n got %s\nwant %s", got, want)
	}
}

func TestBackupPlans(t *testing.T) {
	for source, ext := range map[string]string{"postgres": ".dump", "mysql": ".sql", "redis": ".rdb", "mongo": ".archive.gz"} {
		p, err := backupPlanFor(&Service{Name: "db", Source: source})
		if err != nil || p.ext != ext || p.args[0] != "exec" || p.args[1] != "ossr-db" {
			t.Errorf("%s: %+v %v", source, p, err)
		}
	}
	p, err := backupPlanFor(&Service{Name: "web", Source: "image", Volume: "/data"})
	if err != nil || p.ext != ".tar.gz" || !strings.Contains(strings.Join(p.args, " "), "ossr-web-files:/v:ro") {
		t.Errorf("app volume: %+v %v", p, err)
	}
	if _, err := backupPlanFor(&Service{Name: "web", Source: "image"}); err == nil {
		t.Error("an app without a volume has nothing to back up")
	}
	if canBackup(&Service{Source: "external", Volume: "/x"}) {
		t.Error("adopted containers are not backed up")
	}
	// No password may appear in a command line: they come from the container's own environment.
	for _, src := range []string{"mysql", "redis", "mongo"} {
		p, _ := backupPlanFor(&Service{Name: "db", Source: src})
		if !strings.Contains(strings.Join(p.args, " "), `"$`) {
			t.Errorf("%s should read its password from the container environment", src)
		}
	}
}

func TestValidVolumePath(t *testing.T) {
	for _, ok := range []string{"", "/data", "/app/uploads", "/var/lib/app", "/usr/share/nginx/html", "/home/node/.n8n"} {
		if err := validVolumePath(ok); err != nil {
			t.Errorf("%q should be allowed: %v", ok, err)
		}
	}
	for _, bad := range []string{"/", "data", "/data/", "/a/../etc", "/etc", "/etc/app", "/proc", "/dev/x", "/usr", "/my data", "/a:b", "/bin"} {
		if err := validVolumePath(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestErrorLineSkipsWarnings(t *testing.T) {
	out := "mysql: [Warning] Using a password on the command line interface can be insecure.\nERROR 1046 (3D000) at line 22: No database selected\n"
	if got := errorLine(out); got != "ERROR 1046 (3D000) at line 22: No database selected" {
		t.Errorf("got %q", got)
	}
	if errorLine("") != "" || errorLine("only a warning") != "only a warning" {
		t.Error("fallbacks")
	}
}

func TestBackupFileNamesNeverClash(t *testing.T) {
	a := testApp(t)
	a.cfg.DataDir = t.TempDir()
	os.MkdirAll(filepath.Join(a.cfg.DataDir, "backups"), 0o700)
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		name, f, err := a.newBackupFile("web", ".tar.gz")
		if err != nil || seen[name] {
			t.Fatalf("%q %v", name, err)
		}
		f.Close()
		seen[name] = true
	}
}

func TestAOFWritten(t *testing.T) {
	done := "aof_enabled:1\r\naof_rewrite_in_progress:0\r\naof_rewrite_scheduled:0\r\naof_last_bgrewrite_status:ok\r\n"
	if !aofWritten(done) {
		t.Error("finished rewrite not recognised")
	}
	if aofWritten(strings.Replace(done, "aof_rewrite_in_progress:0", "aof_rewrite_in_progress:1", 1)) {
		t.Error("a running rewrite is not finished")
	}
}

func TestS3PutSendsSignedObject(t *testing.T) {
	body := []byte("backup bytes")
	var gotPath, gotAuth, gotHash string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotHash = r.URL.EscapedPath(), r.Header.Get("Authorization"), r.Header.Get("x-amz-content-sha256")
		gotBody, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "web-20260101-000000.tar.gz")
	os.WriteFile(file, body, 0o600)
	tg := s3Target{endpoint: srv.URL, region: "auto", bucket: "my-backups", prefix: "ossr", accessKey: "AK", secretKey: "SK"}
	if err := tg.putFile(context.Background(), "ossr/web/web-20260101-000000.tar.gz", file); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if gotPath != "/my-backups/ossr/web/web-20260101-000000.tar.gz" || string(gotBody) != string(body) || gotHash != hex.EncodeToString(sum[:]) {
		t.Errorf("path %s body %q hash %s", gotPath, gotBody, gotHash)
	}
	if !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 Credential=AK/") || !strings.Contains(gotAuth, "/auto/s3/aws4_request") || strings.Contains(gotAuth, "SK") {
		t.Errorf("authorization: %s", gotAuth)
	}

	// Storage errors come back readable, with S3's own code.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `<?xml version="1.0"?><Error><Code>SignatureDoesNotMatch</Code><Message>Check your key.</Message></Error>`)
	}))
	defer bad.Close()
	tg.endpoint = bad.URL
	if err := tg.test(context.Background()); err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Errorf("error: %v", err)
	}
}

func TestS3Settings(t *testing.T) {
	for _, ok := range []string{"https://abc.r2.cloudflarestorage.com", "https://s3.eu-west-1.amazonaws.com", "http://minio:9000"} {
		if !validS3Endpoint(ok) {
			t.Errorf("%s should be allowed", ok)
		}
	}
	for _, bad := range []string{"", "ftp://x", "https://x/bucket", "https://u:p@x", "https://x?a=1", "not a url"} {
		if validS3Endpoint(bad) {
			t.Errorf("%s should be refused", bad)
		}
	}
	if !bucketRe.MatchString("my-backups") || bucketRe.MatchString("My_Bucket") || bucketRe.MatchString("a") {
		t.Error("bucket names")
	}
	if s3Escape("a b+c/é") != "a%20b%2Bc%2F%C3%A9" {
		t.Errorf("escape: %s", s3Escape("a b+c/é"))
	}
}

func TestVolumeAndRestoreAPI(t *testing.T) {
	a := testApp(t)
	a.db.Exec(`INSERT INTO users(id, email, pass_hash, created) VALUES(1, 'a@b.c', 'x', 0)`)
	a.db.Exec(`INSERT INTO api_tokens(name, token_hash, scope, created) VALUES('r', ?, 'read', 0), ('f', ?, 'full', 0)`, sha256Hex("ossr_read"), sha256Hex("ossr_full"))
	srv := httptest.NewServer(a.routes(fstest.MapFS{"index.html": {Data: []byte("ok")}}))
	defer srv.Close()
	call := func(token, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := call("ossr_full", "POST", "/api/services", `{"name":"web","source":"git","repo":"https://github.com/o/r","volume":"/etc"}`); code != 400 || !strings.Contains(body, "system folder") {
		t.Errorf("a system folder as volume: %d %s", code, body)
	}
	if code, body := call("ossr_full", "POST", "/api/services", `{"name":"web","source":"git","repo":"https://github.com/o/r","volume":"/data"}`); code != 200 && code != 201 {
		t.Fatalf("create with volume: %d %s", code, body)
	}
	if code, body := call("ossr_full", "POST", "/api/services", `{"name":"pg","source":"postgres","volume":"/data"}`); code != 400 {
		t.Errorf("a database with a volume: %d %s", code, body)
	}
	var id int64
	a.db.QueryRow(`SELECT id FROM services WHERE name = 'web'`).Scan(&id)
	s, _ := a.service(id)
	if s.Volume != "/data" {
		t.Fatalf("volume not saved: %q", s.Volume)
	}
	sid := strconv.FormatInt(id, 10)
	if code, _ := call("ossr_full", "PATCH", "/api/services/"+sid, `{"volume":"/proc"}`); code != 400 {
		t.Errorf("PATCH to a system folder: %d", code)
	}
	if code, body := call("ossr_full", "PATCH", "/api/services/"+sid, `{"volume":"/srv/files"}`); code != 200 || !strings.Contains(body, `"volume":"/srv/files"`) {
		t.Errorf("PATCH volume: %d %s", code, body)
	}
	a.db.Exec(`INSERT INTO backups(id, service_id, file, size, status, created, note) VALUES(5, ?, 'web-1.tar.gz', 10, 'failed', 0, 'daily'), (6, 999, 'other-1.tar.gz', 10, 'ok', 0, '')`, id)
	if code, _ := call("ossr_read", "POST", "/api/services/"+sid+"/backups/5/restore", ``); code != 403 {
		t.Errorf("a read-only token must not restore: %d", code)
	}
	if code, body := call("ossr_full", "POST", "/api/services/"+sid+"/backups/5/restore", ``); code != 400 || !strings.Contains(body, "failed") {
		t.Errorf("restoring a failed backup: %d %s", code, body)
	}
	if code, body := call("ossr_full", "POST", "/api/services/"+sid+"/backups/6/restore", ``); code != 400 || !strings.Contains(body, "does not belong") {
		t.Errorf("restoring another service's backup: %d %s", code, body)
	}
	if code, body := call("ossr_read", "GET", "/api/services/"+sid+"/backups", ``); code != 200 || !strings.Contains(body, `"note":"daily"`) || !strings.Contains(body, `"offsite":""`) {
		t.Errorf("backup list: %d %s", code, body)
	}
}
