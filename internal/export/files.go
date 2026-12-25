package export

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// WriteFile writes data to path atomically: a temporary file in the same
// directory, renamed over path once complete, so a reader never sees half
// a document and a failed write leaves the old file.
func WriteFile(path string, write func(w io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	err = write(tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

// SQLite writes a compacted copy of the whole store to path (replacing
// a file already there, atomically).
func SQLite(ctx context.Context, s *store.Store, path string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	tmp.Close() // VACUUM INTO accepts an empty file
	err = s.VacuumInto(ctx, name)
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

// IsURL reports whether a --bundle target is an HTTP(S) URL (else a path).
func IsURL(target string) bool {
	return strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")
}

// Bundle writes snapshot snap as a gzipped single-snapshot store
// (store.BundleSnapshot) to target: a file path (written atomically) or an
// HTTP(S) URL, sent as one PUT with Content-Type application/gzip; any
// status but 2xx is an error. The uncompressed copy is built in
// <root>/.coderefinery/work/ and removed (one file) when done. client nil
// means http.DefaultClient.
func Bundle(ctx context.Context, s *store.Store, snapID int64, target string, client *http.Client) error {
	work := filepath.Join(store.Dir(s.Root()), store.WorkDirName)
	if err := os.MkdirAll(work, 0o777); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(work, "bundle-*.db")
	if err != nil {
		return err
	}
	name := tmp.Name()
	tmp.Close()
	defer os.Remove(name)
	if err := s.BundleSnapshot(ctx, snapID, name); err != nil {
		return err
	}
	db, err := os.Open(name)
	if err != nil {
		return err
	}
	defer db.Close()
	compress := func(w io.Writer) error {
		zw := gzip.NewWriter(w)
		if _, err := io.Copy(zw, db); err != nil {
			return err
		}
		return zw.Close()
	}
	if !IsURL(target) {
		return WriteFile(target, compress)
	}
	var body bytes.Buffer
	if err := compress(&body); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/gzip")
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return fmt.Errorf("PUT %s: %s %s", redact(target), resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// redact drops a URL's user info and query (presigned URLs carry their
// credentials there) before it is printed.
func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "the bundle URL"
	}
	u.User = nil
	if u.RawQuery != "" {
		u.RawQuery = "…"
	}
	return u.String()
}

// ReadBundle is Bundle's reverse: it reads the gzipped single-snapshot
// store at source (a file path, or an HTTP(S) URL fetched with one GET;
// any status but 2xx is an error) and writes it, decompressed, to path
// (atomically; parent directories are created). The bundle's schema is checked when the store opens it.
// client nil means http.DefaultClient.
func ReadBundle(ctx context.Context, source, path string, client *http.Client) error {
	var in io.ReadCloser
	if IsURL(source) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return err
		}
		if client == nil {
			client = http.DefaultClient
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("GET %s: %v", redact(source), err)
		}
		if resp.StatusCode/100 != 2 {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
			resp.Body.Close()
			return fmt.Errorf("GET %s: %s %s", redact(source), resp.Status, strings.TrimSpace(string(msg)))
		}
		in = resp.Body
	} else {
		f, err := os.Open(source)
		if err != nil {
			return err
		}
		in = f
	}
	defer in.Close()
	zr, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("bundle %s: %v", redact(source), err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	return WriteFile(path, func(w io.Writer) error {
		if _, err := io.Copy(w, zr); err != nil {
			return fmt.Errorf("bundle %s: %v", redact(source), err)
		}
		return zr.Close()
	})
}
