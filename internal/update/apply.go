package update

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	maxArchiveBytes = 200 << 20
	maxBinaryBytes  = 300 << 20
	maxSumsBytes    = 1 << 20
)

// apply downloads the release archive for this platform, verifies it
// against the release's checksums.txt, swaps the running binary for
// the new one and restarts into it. The previous binary is kept beside
// it as "gnat.old" so a bad release can be rolled back by hand.
func (m *Manager) apply(ctx context.Context, rel *release) error {
	exe, err := executablePath()
	if err != nil {
		return err
	}

	name := assetName(rel.TagName)
	archive := rel.asset(name)
	if archive == nil {
		return fmt.Errorf("release %s has no download for %s/%s", rel.TagName, runtime.GOOS, runtime.GOARCH)
	}
	sums := rel.asset("checksums.txt")
	if sums == nil {
		return fmt.Errorf("release %s doesn't publish checksums.txt, so the download can't be verified; install it manually", rel.TagName)
	}

	dctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	want, err := m.fetchChecksum(dctx, sums.URL, name)
	if err != nil {
		return err
	}
	archivePath, got, err := m.download(dctx, archive.URL)
	if err != nil {
		return err
	}
	defer os.Remove(archivePath)
	if !strings.EqualFold(got, want) {
		return errors.New("checksum mismatch: the download was corrupted or altered, so it was discarded")
	}

	newPath := siblingPath(exe, ".new")
	if err := extractBinary(archivePath, newPath); err != nil {
		os.Remove(newPath)
		return err
	}
	if err := smokeTest(ctx, newPath, rel.TagName); err != nil {
		os.Remove(newPath)
		return err
	}

	backup := siblingPath(exe, ".old")
	os.Remove(backup)
	if err := os.Rename(exe, backup); err != nil {
		os.Remove(newPath)
		return fmt.Errorf("can't replace %s (does Gnat have write access to that folder?): %w", exe, err)
	}
	if err := os.Rename(newPath, exe); err != nil {
		_ = os.Rename(backup, exe) // put the working binary back
		os.Remove(newPath)
		return fmt.Errorf("can't install the new binary: %w", err)
	}
	log.Printf("update: installed %s, previous version kept as %s", rel.TagName, backup)

	os.Setenv(loopGuardEnv, rel.TagName)
	if err := restart(exe); err != nil {
		if errors.Is(err, errRestartRequired) {
			return err
		}
		return fmt.Errorf("%w: %v", errRestartRequired, err)
	}
	return nil
}

// executablePath is the real path of the running binary, symlinks
// resolved, so the swap replaces the file and not a link to it.
func executablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("can't locate the running binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

// siblingPath puts a suffix before the extension on Windows ("gnat.exe"
// becomes "gnat.new.exe", which stays runnable) and after the name
// everywhere else.
func siblingPath(exe, suffix string) string {
	if runtime.GOOS == "windows" {
		ext := filepath.Ext(exe)
		return strings.TrimSuffix(exe, ext) + suffix + ext
	}
	return exe + suffix
}

func (m *Manager) get(ctx context.Context, rawURL string) (*http.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return nil, fmt.Errorf("refusing to download from %q", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gnat/"+m.cfg.Current)
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("download failed: %s", resp.Status)
	}
	return resp, nil
}

// fetchChecksum finds the SHA-256 for one archive in a sha256sum-format
// checksums.txt ("<hex>  <file>" per line).
func (m *Manager) fetchChecksum(ctx context.Context, sumsURL, name string) (string, error) {
	resp, err := m.get(ctx, sumsURL)
	if err != nil {
		return "", fmt.Errorf("couldn't fetch checksums.txt: %w", err)
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(io.LimitReader(resp.Body, maxSumsBytes))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", name)
}

// download saves the archive to a temp file, returning its path and
// SHA-256 computed while streaming.
func (m *Manager) download(ctx context.Context, rawURL string) (path, sum string, err error) {
	resp, err := m.get(ctx, rawURL)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	f, err := os.CreateTemp("", "gnat-update-*")
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxArchiveBytes+1))
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil && n > maxArchiveBytes {
		err = errors.New("download is larger than expected")
	}
	if err != nil {
		os.Remove(f.Name())
		return "", "", err
	}
	return f.Name(), hex.EncodeToString(h.Sum(nil)), nil
}

// extractBinary copies the gnat executable out of a release archive.
// Only the file's contents are used; nothing in the archive decides
// where anything is written.
func extractBinary(archivePath, dest string) error {
	binName := "gnat"
	if runtime.GOOS == "windows" {
		binName = "gnat.exe"
	}

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("can't write next to the running binary (does Gnat have write access to its folder?): %w", err)
	}
	defer out.Close()

	var found bool
	if runtime.GOOS == "windows" {
		found, err = copyFromZip(archivePath, binName, out)
	} else {
		found, err = copyFromTarGz(archivePath, binName, out)
	}
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("the archive doesn't contain %s", binName)
	}
	return out.Close()
}

func copyFromTarGz(archivePath, binName string, out io.Writer) (bool, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return false, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false, fmt.Errorf("unreadable archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("unreadable archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || path.Base(hdr.Name) != binName {
			continue
		}
		return true, copyLimited(out, tr)
	}
}

func copyFromZip(archivePath, binName string, out io.Writer) (bool, error) {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return false, fmt.Errorf("unreadable archive: %w", err)
	}
	defer zr.Close()

	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() || path.Base(zf.Name) != binName {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return false, err
		}
		defer rc.Close()
		return true, copyLimited(out, rc)
	}
	return false, nil
}

func copyLimited(dst io.Writer, src io.Reader) error {
	n, err := io.Copy(dst, io.LimitReader(src, maxBinaryBytes+1))
	if err != nil {
		return err
	}
	if n > maxBinaryBytes {
		return errors.New("binary is larger than expected")
	}
	return nil
}

// smokeTest runs the new binary with --version before anything is
// replaced, so a build for the wrong platform or a damaged file is
// caught while the working binary is still in place. It runs in an
// empty directory with an empty environment: a .env file or database
// settings must never reach an unvetted binary, and a release that
// predates the --version flag then just fails its config check and
// exits, which still proves the file executes.
func smokeTest(ctx context.Context, binPath, tag string) error {
	dir, err := os.MkdirTemp("", "gnat-smoke-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cctx, binPath, "--version")
	cmd.Dir = dir
	cmd.Env = []string{}
	if runtime.GOOS == "windows" {
		cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}
	}
	out, err := cmd.CombinedOutput()

	if err == nil {
		if strings.Contains(string(out), tag) {
			return nil
		}
		return fmt.Errorf("the downloaded binary reports %q instead of %s", strings.TrimSpace(string(out)), tag)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && cctx.Err() == nil {
		return nil // it ran, it just doesn't know --version (an older release)
	}
	return fmt.Errorf("the downloaded binary can't run on this machine: %w", err)
}
