package internal

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// MaxArchiveSize caps a downloaded agent archive (compressed) and the total
// size of its extracted files.
const MaxArchiveSize = 100 << 20

// archiveHosts are the only hosts agent code is downloaded from.
var archiveHosts = map[string]bool{"github.com": true, "codeload.github.com": true}

// archiveClient is overridable in tests (GitHub redirects archive links to
// codeload.github.com).
var archiveClient = &http.Client{Timeout: 2 * time.Minute}

// AgentSource tells where an agent's code comes from.
type AgentSource struct {
	// URL of a .tar.gz archive of the repository.
	URL string `json:"url"`
	// Sha256 of the archive; empty when the source is not pinned (--repo).
	Sha256 string `json:"sha256,omitempty"`
	// Subdir is the agent's folder inside the repository ("" = root).
	Subdir string `json:"subdir,omitempty"`
}

// GitHubArchiveURL returns the archive of a repository's default branch.
func GitHubArchiveURL(ownerRepo string) string {
	return "https://codeload.github.com/" + ownerRepo + "/tar.gz/HEAD"
}

// CleanSubdir validates a folder inside a repository: a relative path that
// cannot escape the archive. "" and "/" mean the root.
func CleanSubdir(s string) (string, error) {
	p := strings.Trim(strings.TrimSpace(s), "/")
	if p == "" {
		return "", nil
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("sous-dossier invalide %q : chemin relatif attendu", s)
		}
	}
	return p, nil
}

// DownloadAgent downloads src, checks its sha256 when the source is pinned
// and extracts the agent's folder into dest, which must exist and be empty.
func DownloadAgent(src AgentSource, dest string) error {
	u, err := url.Parse(src.URL)
	if err != nil || u.Scheme != "https" || !archiveHosts[strings.ToLower(u.Host)] {
		return fmt.Errorf("source refusée %q : seules les archives GitHub en https sont acceptées", src.URL)
	}
	subdir, err := CleanSubdir(src.Subdir)
	if err != nil {
		return err
	}

	resp, err := archiveClient.Get(src.URL)
	if err != nil {
		return fmt.Errorf("téléchargement impossible : %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // lecture terminée, erreur de fermeture sans effet
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("téléchargement impossible : HTTP %d (%s)", resp.StatusCode, src.URL)
	}

	// Kept on disk until the checksum is known: nothing is extracted from an
	// archive that does not match what the registry published.
	tmp, err := os.CreateTemp("", "odin-agent-*.tar.gz")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // fichier temporaire, best-effort
	defer func() { _ = tmp.Close() }()           // déjà relu, erreur de fermeture sans effet

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, MaxArchiveSize+1))
	if err != nil {
		return fmt.Errorf("téléchargement interrompu : %w", err)
	}
	if n > MaxArchiveSize {
		return fmt.Errorf("archive trop volumineuse (plus de %d Mo)", MaxArchiveSize>>20)
	}
	if want := strings.ToLower(strings.TrimSpace(src.Sha256)); want != "" {
		if got := hex.EncodeToString(h.Sum(nil)); got != want {
			return fmt.Errorf("empreinte sha256 différente de celle publiée : archive modifiée ou corrompue (attendu %s, obtenu %s)", want, got)
		}
	}

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return ExtractAgent(tmp, subdir, dest)
}

// ExtractAgent extracts the files under subdir of a GitHub .tar.gz archive
// (whose entries all live under one top-level folder) into dest. Only
// regular files and folders are written: links are skipped and paths that
// would leave dest are refused.
func ExtractAgent(r io.Reader, subdir, dest string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("archive illisible : %w", err)
	}
	defer func() { _ = gz.Close() }() // lecture seule

	prefix := ""
	if subdir != "" {
		prefix = subdir + "/"
	}
	tr := tar.NewReader(gz)
	var total int64
	files := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("archive illisible : %w", err)
		}

		// Drop the "<repo>-<sha>/" folder GitHub wraps everything in.
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		_, rel, found := strings.Cut(name, "/")
		if !found {
			continue
		}
		if prefix != "" {
			if !strings.HasPrefix(rel+"/", prefix) {
				continue
			}
			rel = strings.TrimPrefix(strings.TrimPrefix(rel, subdir), "/")
		}
		if rel == "" {
			continue
		}
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("archive refusée : chemin %q hors du dossier de l'agent", hdr.Name)
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += hdr.Size
			if total > MaxArchiveSize {
				return fmt.Errorf("agent trop volumineux une fois extrait (plus de %d Mo)", MaxArchiveSize>>20)
			}
			if err := writeArchiveFile(target, tr, hdr); err != nil {
				return err
			}
			files++
		}
	}
	if files == 0 {
		if subdir != "" {
			return fmt.Errorf("dossier %q introuvable dans l'archive", subdir)
		}
		return errors.New("archive vide")
	}
	return nil
}

func writeArchiveFile(target string, r io.Reader, hdr *tar.Header) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if hdr.Mode&0o111 != 0 {
		mode = 0o755
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(r, hdr.Size)); err != nil {
		_ = f.Close() // l'erreur de copie est celle à remonter
		return err
	}
	return f.Close()
}
