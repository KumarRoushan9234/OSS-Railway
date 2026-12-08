//go:build integration

package main

// Real-Docker test of backups, restore and off-site copies. It needs a Docker daemon and must run
// inside the "ossr-it" network (container names are resolved by DNS), for example:
//
//	GOOS=linux CGO_ENABLED=0 go test -c -tags integration -o it.test .
//	docker network create ossr-it
//	docker run --rm --network ossr-it -v /var/run/docker.sock:/var/run/docker.sock -v $PWD:/it \
//	  --entrypoint /it/it.test ghcr.io/kumarroushan9234/oss-railway:latest -test.v -test.run Integration
//
// Everything it creates is named ossr-it* and removed at the end.

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const itNet = "ossr-it"

func itApp(t *testing.T) *App {
	a := testApp(t)
	a.cfg.Network = itNet
	a.cfg.DataDir = t.TempDir()
	os.MkdirAll(filepath.Join(a.cfg.DataDir, "backups"), 0o700)
	return a
}

func sh(t *testing.T, ctx context.Context, args ...string) string {
	t.Helper()
	out, err := docker(ctx, args...)
	if err != nil {
		t.Fatalf("docker %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out)
}

func TestIntegrationBackupRestore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	a := itApp(t)

	type kind struct {
		source        string
		write, remove string // shell run inside the database container
		read          string // prints the stored values
	}
	kinds := []kind{
		{"postgres",
			`psql -U postgres -d app -c "CREATE TABLE IF NOT EXISTS t(v text); INSERT INTO t VALUES ('before')"`,
			`psql -U postgres -d app -c "DELETE FROM t; INSERT INTO t VALUES ('after')"`,
			`psql -U postgres -d app -tAc "SELECT string_agg(v, ',') FROM t"`},
		{"mysql",
			`mysql -uroot -p"$MYSQL_ROOT_PASSWORD" app -e "CREATE TABLE IF NOT EXISTS t(v text); INSERT INTO t VALUES ('before')"`,
			`mysql -uroot -p"$MYSQL_ROOT_PASSWORD" app -e "DELETE FROM t; INSERT INTO t VALUES ('after')"`,
			`mysql -uroot -p"$MYSQL_ROOT_PASSWORD" app -N -e "SELECT GROUP_CONCAT(v) FROM t"`},
		{"redis",
			`redis-cli -a "$REDIS_PASSWORD" --no-auth-warning SET v before`,
			`redis-cli -a "$REDIS_PASSWORD" --no-auth-warning SET v after && redis-cli -a "$REDIS_PASSWORD" --no-auth-warning SET extra 1`,
			`echo "$(redis-cli -a "$REDIS_PASSWORD" --no-auth-warning GET v),extra=$(redis-cli -a "$REDIS_PASSWORD" --no-auth-warning EXISTS extra)"`},
		{"mongo",
			`mongosh --quiet -u mongo -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin app --eval 'db.t.insertOne({v:"before"})'`,
			`mongosh --quiet -u mongo -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin app --eval 'db.t.deleteMany({}); db.t.insertOne({v:"after"})'`,
			`mongosh --quiet -u mongo -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin app --eval 'print(db.t.find().toArray().map(d => d.v).join(","))'`},
	}
	want := map[string]string{"postgres": "before", "mysql": "before", "redis": "before,extra=0", "mongo": "before"}

	for _, k := range kinds {
		t.Run(k.source, func(t *testing.T) {
			name := "it" + k.source
			res, _ := a.db.Exec(`INSERT INTO services(name, source, created) VALUES(?, ?, 0)`, name, k.source)
			id, _ := res.LastInsertId()
			s, _ := a.service(id)
			t.Cleanup(func() {
				removeContainerQuiet(context.Background(), dbContainer(s))
				docker(context.Background(), "volume", "rm", dbVolume(s))
			})
			a.setEnv(id, dbTemplates[k.source].vars(dbContainer(s), "it-Pass-123"))
			if err := a.startDatabase(ctx, s, io.Discard); err != nil {
				t.Fatal(err)
			}
			exec := func(cmd string) string { return sh(t, ctx, "exec", dbContainer(s), "sh", "-c", cmd) }
			// A database can accept TCP a moment before it accepts queries.
			var err error
			for i := 0; i < 30; i++ {
				if _, err = docker(ctx, "exec", dbContainer(s), "sh", "-c", k.write); err == nil {
					break
				}
				time.Sleep(2 * time.Second)
			}
			if err != nil {
				t.Fatalf("write: %v", err)
			}
			bid, err := a.backup(ctx, s, "manual")
			if err != nil {
				t.Fatalf("backup: %v", err)
			}
			exec(k.remove)
			if err := a.restore(ctx, s, bid); err != nil {
				t.Fatalf("restore: %v", err)
			}
			got := ""
			for i := 0; i < 30; i++ { // Redis comes back from a restart
				if out, err := docker(ctx, "exec", dbContainer(s), "sh", "-c", k.read); err == nil {
					got = strings.TrimSpace(out)
					break
				}
				time.Sleep(2 * time.Second)
			}
			if got != want[k.source] {
				t.Errorf("after restore: %q, want %q", got, want[k.source])
			}
			var notes string
			a.db.QueryRow(`SELECT group_concat(note) FROM (SELECT note FROM backups WHERE service_id = ? ORDER BY id)`, id).Scan(&notes)
			if notes != "manual,before restore" {
				t.Errorf("backups taken: %q (the data before the restore must be kept)", notes)
			}
			t.Logf("%s: backup, change, restore -> %q", k.source, got)
		})
	}

	t.Run("app volume", func(t *testing.T) {
		res, _ := a.db.Exec(`INSERT INTO services(name, source, image, volume, created) VALUES('itweb', 'image', 'nginx:alpine', '/data', 0)`)
		id, _ := res.LastInsertId()
		s, _ := a.service(id)
		t.Cleanup(func() { docker(context.Background(), "volume", "rm", appVolume(s)) })
		vol := func(cmd string) string {
			return sh(t, ctx, "run", "--rm", "-v", appVolume(s)+":/v", helperImage, "sh", "-c", cmd)
		}
		vol("echo before > /v/f.txt && mkdir -p /v/sub && echo keep > /v/sub/k.txt")
		bid, err := a.backup(ctx, s, "manual")
		if err != nil {
			t.Fatal(err)
		}
		vol("echo after > /v/f.txt && echo new > /v/extra.txt")
		if err := a.restore(ctx, s, bid); err != nil {
			t.Fatal(err)
		}
		if got := vol("cat /v/f.txt /v/sub/k.txt; ls /v"); got != "before\nkeep\nf.txt\nsub" {
			t.Errorf("after restore: %q", got)
		}
	})

	t.Run("off-site copy to S3 (SeaweedFS)", func(t *testing.T) {
		bg := context.Background()
		t.Cleanup(func() { removeContainerQuiet(bg, "ossr-its3") })
		// SeaweedFS checks Signature V4 like AWS does. MinIO no longer publishes images.
		cfg := `{"identities":[{"name":"it","credentials":[{"accessKey":"itaccess","secretKey":"it-secret-123"}],"actions":["Admin","Read","Write","List","Tagging"]}]}`
		sh(t, ctx, "run", "-d", "--name", "ossr-its3", "--network", itNet, "-e", "CFG="+cfg, "--entrypoint", "sh", "chrislusf/seaweedfs",
			"-c", `echo "$CFG" > /etc/s3.json && exec weed server -dir=/data -s3 -s3.port=8333 -s3.config=/etc/s3.json`)
		var err error
		for i := 0; i < 60; i++ {
			if _, err = docker(ctx, "exec", "ossr-its3", "sh", "-c", `echo "s3.bucket.create -name it-backups" | weed shell 2>&1 | grep -qv -i error`); err == nil {
				break
			}
			time.Sleep(2 * time.Second)
		}
		if err != nil {
			t.Fatalf("seaweedfs: %v", err)
		}
		a.setSetting("s3_endpoint", "http://ossr-its3:8333")
		a.setSetting("s3_bucket", "it-backups")
		a.setSetting("s3_prefix", "panel1")
		a.setSetting("s3_access_key", "itaccess")
		a.setSecretSetting("s3_secret", "it-secret-123")
		if err := a.s3Target().test(ctx); err != nil {
			t.Fatalf("connection test: %v", err)
		}
		a.setSecretSetting("s3_secret", "wrong")
		if err := a.s3Target().test(ctx); err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
			t.Errorf("a wrong secret must fail clearly: %v", err)
		}
		a.setSecretSetting("s3_secret", "it-secret-123")

		res, _ := a.db.Exec(`INSERT INTO services(name, source, image, volume, created) VALUES('itfiles', 'image', 'nginx:alpine', '/data', 0)`)
		id, _ := res.LastInsertId()
		s, _ := a.service(id)
		t.Cleanup(func() { docker(bg, "volume", "rm", appVolume(s)) })
		sh(t, ctx, "run", "--rm", "-v", appVolume(s)+":/v", helperImage, "sh", "-c", "echo hello > /v/a.txt")
		bid, err := a.backup(ctx, s, "manual")
		if err != nil {
			t.Fatal(err)
		}
		var offsite, file string
		for i := 0; i < 60 && offsite == ""; i++ {
			a.db.QueryRow(`SELECT offsite, file FROM backups WHERE id = ?`, bid).Scan(&offsite, &file)
			time.Sleep(time.Second)
		}
		if offsite != "ok" {
			t.Fatalf("off-site copy: %q", offsite)
		}
		local, _ := os.Stat(filepath.Join(a.cfg.DataDir, "backups", file))
		// Read it back with a signed GET and compare the size.
		tg := a.s3Target()
		key := "panel1/itfiles/" + file
		req, _ := http.NewRequest("GET", tg.objectURL(key), nil)
		amz := time.Now().UTC().Format("20060102T150405Z")
		empty := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
		req.Header.Set("x-amz-date", amz)
		req.Header.Set("x-amz-content-sha256", empty)
		req.Header.Set("Authorization", signV4("GET", req.URL.EscapedPath(), "", map[string]string{"host": req.URL.Host, "x-amz-date": amz, "x-amz-content-sha256": empty}, empty, tg.region, tg.accessKey, tg.secretKey, amz))
		res2, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(res2.Body)
		res2.Body.Close()
		if res2.StatusCode != 200 || int64(len(got)) != local.Size() {
			t.Errorf("object in the bucket: %d, %d bytes, want %d", res2.StatusCode, len(got), local.Size())
		}
		t.Logf("off-site copy: %s, %d bytes", key, len(got))
	})
}

func TestIntegrationCron(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	a := itApp(t)
	a.db.Exec(`INSERT INTO services(id, name, source, image, volume, created) VALUES(1, 'itcron', 'image', 'alpine:3.20', '/data', 0)`)
	a.db.Exec(`INSERT INTO deployments(service_id, status, image, created) VALUES(1, 'live', 'alpine:3.20', 0)`)
	a.setEnv(1, map[string]string{"GREETING": "hello from cron", "SECRET_TOKEN": "s3cr3t-value"})
	s, _ := a.service(1)
	t.Cleanup(func() { docker(context.Background(), "volume", "rm", appVolume(s)) })
	a.db.Exec(`INSERT INTO cron_jobs(id, service_id, name, schedule, command, created) VALUES(1, 1, 'greet', '* * * * *', 'echo "$GREETING" | tee /data/out.txt', 0), (2, 1, 'fail', '@daily', 'echo about to fail; exit 3', 0)`)
	wait := func(job int64) cronRun {
		var r cronRun
		poll(ctx, 2*time.Minute, func() bool {
			a.db.QueryRow(`SELECT status, exit_code, output, trigger FROM cron_runs WHERE job_id = ? ORDER BY id DESC LIMIT 1`, job).Scan(&r.Status, &r.ExitCode, &r.Output, &r.Trigger)
			return r.Status == "ok" || r.Status == "failed"
		})
		return r
	}
	// The scheduler starts a job whose schedule matches the minute.
	a.runDueCron(time.Now())
	r := wait(1)
	if r.Status != "ok" || strings.TrimSpace(r.Output) != "hello from cron" || r.Trigger != "schedule" {
		t.Fatalf("scheduled run: %+v", r)
	}
	if got := sh(t, ctx, "run", "--rm", "-v", appVolume(s)+":/v", helperImage, "cat", "/v/out.txt"); got != "hello from cron" {
		t.Errorf("the job wrote to the app's volume: %q", got)
	}
	if _, err := a.runCron(2, "manual"); err != nil {
		t.Fatal(err)
	}
	r = wait(2)
	if r.Status != "failed" || r.ExitCode != 3 || !strings.Contains(r.Output, "about to fail") {
		t.Errorf("failing run: %+v", r)
	}
	var alerts int
	a.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE kind = 'cron_failed' AND message LIKE '%fail%exit code 3%'`).Scan(&alerts)
	if alerts != 1 {
		t.Errorf("a failed run raises one alert, got %d", alerts)
	}
	out, _ := docker(ctx, "ps", "-a", "--filter", "label=ossr.cron", "--format", "{{.Names}}")
	if strings.TrimSpace(out) != "" {
		t.Errorf("cron containers must be removed after a run: %s", out)
	}
	t.Logf("cron: scheduled run ok, failing run recorded with exit 3 and an alert")
}
