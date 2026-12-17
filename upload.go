package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Deploying a folder without Git: `npx oss-railway up` sends it as a .tar.gz, which is kept as
// the service's source until the next upload.

const (
	maxUpload   = 200 << 20 // compressed
	maxUnpacked = 1 << 30
	maxFiles    = 20000
)

func (a *App) uploadPath(service int64) string {
	return filepath.Join(a.cfg.DataDir, "uploads", strconv.FormatInt(service, 10)+".tar.gz")
}

func (a *App) unpackUpload(service int64, dir string) error {
	f, err := os.Open(a.uploadPath(service))
	if err != nil {
		return errors.New("nothing has been uploaded yet: run `npx oss-railway up` in the folder")
	}
	defer f.Close()
	return unpack(f, dir)
}

func (a *App) copyUpload(from, to int64) error {
	b, err := os.ReadFile(a.uploadPath(from))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(a.uploadPath(to), b, 0o600)
}

// unpack extracts a .tar.gz into dir. Only plain files and folders are written, never links, and
// nothing outside dir.
func unpack(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return errors.New("the upload is not a .tar.gz file")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var total int64
	for files := 0; ; files++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			if files == 0 {
				return errors.New("the upload is empty")
			}
			return nil
		}
		if err != nil {
			return errors.New("the upload is damaged")
		}
		if files >= maxFiles {
			return errors.New("the folder has more than 20,000 files; leave out build output and dependencies")
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if name == "." {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(name)) || strings.ContainsAny(name, `\:`) {
			return errors.New("the upload has a file outside the folder: " + h.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if total += h.Size; total > maxUnpacked {
				return errors.New("the folder is larger than 1 GB")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
			if err != nil {
				return errors.New("the upload lists a file twice: " + h.Name)
			}
			_, err = io.CopyN(out, tr, h.Size)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return errors.New("the upload is damaged")
			}
		}
	}
}

// POST /api/services/{id}/upload (body: a .tar.gz of the folder): saves it and deploys it.
func (a *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	if s.Source != "upload" {
		httpError(w, http.StatusConflict, s.Name+" deploys from "+s.Source+", not from an uploaded folder")
		return
	}
	a.mu.Lock()
	busy := a.building[s.ID]
	a.mu.Unlock()
	if busy {
		httpError(w, http.StatusConflict, errDeployRunning.Error())
		return
	}
	if err := os.MkdirAll(filepath.Dir(a.uploadPath(s.ID)), 0o700); err != nil {
		serverError(w, a, err)
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(a.uploadPath(s.ID)), ".part-")
	if err != nil {
		serverError(w, a, err)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := io.Copy(tmp, http.MaxBytesReader(w, r.Body, maxUpload)); err != nil {
		httpError(w, http.StatusRequestEntityTooLarge, "the upload is larger than 200 MB or was cut off")
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		serverError(w, a, err)
		return
	}
	// Unpack once now, so a bad archive is refused here and not in the middle of a deploy.
	check, err := os.MkdirTemp(filepath.Dir(tmp.Name()), ".check-")
	if err != nil {
		serverError(w, a, err)
		return
	}
	defer os.RemoveAll(check)
	if err := unpack(tmp, check); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	tmp.Close()
	if err := os.Rename(tmp.Name(), a.uploadPath(s.ID)); err != nil {
		serverError(w, a, err)
		return
	}
	id, err := a.deployAs(a.requester(r), s, "uploaded folder", "")
	if err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, map[string]int64{"deployment": id})
}
