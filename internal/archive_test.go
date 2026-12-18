package internal

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type entry struct {
	name, body, link string
	typ              byte
	mode             int64
}

// tarGz builds a GitHub-like archive: every entry under "repo-sha/".
func tarGz(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ, mode := e.typ, e.mode
		if typ == 0 {
			typ = tar.TypeReg
		}
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{Name: e.name, Typeflag: typ, Mode: mode, Size: int64(len(e.body)), Linkname: e.link}
		if typ != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var monorepo = []entry{
	{name: "repo-sha/", typ: tar.TypeDir},
	{name: "repo-sha/README.md", body: "root"},
	{name: "repo-sha/doc-sync/", typ: tar.TypeDir},
	{name: "repo-sha/doc-sync/manifest.toml", body: "name = \"doc-sync\"\n"},
	{name: "repo-sha/doc-sync/run.sh", body: "#!/bin/sh\n", mode: 0o755},
	{name: "repo-sha/doc-sync/lib/util.py", body: "x = 1\n"},
	{name: "repo-sha/doc-sync-other/evil.py", body: "nope"},
	{name: "repo-sha/doc-sync/link", typ: tar.TypeSymlink, link: "/etc/passwd"},
}

func TestExtractAgent_Subdir(t *testing.T) {
	dest := t.TempDir()
	if err := ExtractAgent(bytes.NewReader(tarGz(t, monorepo)), "doc-sync", dest); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"manifest.toml", "run.sh", "lib/util.py"} {
		if _, err := os.Stat(filepath.Join(dest, f)); err != nil {
			t.Errorf("%s not extracted: %v", f, err)
		}
	}
	for _, f := range []string{"README.md", "evil.py", "link", "doc-sync"} {
		if _, err := os.Lstat(filepath.Join(dest, f)); err == nil {
			t.Errorf("%s should not be extracted", f)
		}
	}
	info, err := os.Stat(filepath.Join(dest, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("executable bit lost: %v", info.Mode())
	}
}

func TestExtractAgent_Root(t *testing.T) {
	dest := t.TempDir()
	if err := ExtractAgent(bytes.NewReader(tarGz(t, monorepo)), "", dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "doc-sync", "manifest.toml")); err != nil {
		t.Errorf("root extraction lost files: %v", err)
	}
}

func TestExtractAgent_Refuses(t *testing.T) {
	cases := map[string]struct {
		entries []entry
		subdir  string
		want    string
	}{
		"traversal":      {[]entry{{name: "../../evil", body: "x"}}, "", "hors du dossier"},
		"missing subdir": {monorepo, "absent", "introuvable"},
		"empty archive":  {[]entry{{name: "repo-sha/", typ: tar.TypeDir}}, "", "vide"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := ExtractAgent(bytes.NewReader(tarGz(t, c.entries)), c.subdir, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("expected error containing %q, got %v", c.want, err)
			}
		})
	}
}

// serveArchive serves data over TLS and lets DownloadAgent reach it.
func serveArchive(t *testing.T, data []byte) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	prevClient, prevHosts := archiveClient, archiveHosts
	archiveClient, archiveHosts = srv.Client(), map[string]bool{u.Host: true}
	t.Cleanup(func() { archiveClient, archiveHosts = prevClient, prevHosts })
	return srv.URL + "/archive.tar.gz"
}

func TestDownloadAgent_ChecksSha256(t *testing.T) {
	data := tarGz(t, monorepo)
	sum := sha256.Sum256(data)
	link := serveArchive(t, data)

	dest := t.TempDir()
	if err := DownloadAgent(AgentSource{URL: link, Sha256: strings.ToUpper(hex.EncodeToString(sum[:])), Subdir: "doc-sync"}, dest); err != nil {
		t.Fatalf("matching checksum refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "manifest.toml")); err != nil {
		t.Error("agent not extracted")
	}

	dest = t.TempDir()
	err := DownloadAgent(AgentSource{URL: link, Sha256: strings.Repeat("0", 64), Subdir: "doc-sync"}, dest)
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("expected a checksum error, got %v", err)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 0 {
		t.Errorf("nothing must be extracted from a tampered archive, got %d entries", len(entries))
	}
}

func TestDownloadAgent_RefusesOtherHosts(t *testing.T) {
	for _, link := range []string{
		"http://github.com/a/b/archive/x.tar.gz",
		"https://evil.example/a.tar.gz",
		"file:///etc/passwd",
	} {
		if err := DownloadAgent(AgentSource{URL: link}, t.TempDir()); err == nil {
			t.Errorf("%s should be refused", link)
		}
	}
}

func TestCleanSubdir(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", " /a/b/ ": "a/b", "doc-sync": "doc-sync"} {
		if got, err := CleanSubdir(in); err != nil || got != want {
			t.Errorf("CleanSubdir(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"..", "a/../b", "a//b", "./a"} {
		if _, err := CleanSubdir(bad); err == nil {
			t.Errorf("CleanSubdir(%q) should fail", bad)
		}
	}
}
