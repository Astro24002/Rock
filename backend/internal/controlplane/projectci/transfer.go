package projectci

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"
)

const maxTransferBytes = 64 << 20

func transferKey(r Run) string {
	return fmt.Sprintf("runs/v1/%s/%s/%s/context.tar.gz", r.TeamID, r.ProjectID, r.ID)
}

// Only the trusted download container sees the short-lived GET capability.
func FetchContext(ctx context.Context) error {
	url, err := os.ReadFile("/transfer/url")
	if err != nil {
		return err
	}
	defer clear(url)
	sum, err := os.ReadFile("/transfer/sha256")
	if err != nil {
		return err
	}
	f, err := os.OpenFile("/source/part00", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	err = downloadContext(ctx, string(url), string(sum), f)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func PrepareContext(ctx context.Context) error {
	if err := FetchContext(ctx); err != nil {
		return err
	}
	sum, err := os.ReadFile("/transfer/sha256")
	if err != nil {
		return err
	}
	return os.WriteFile("/source/context.sha256", sum, 0644)
}

func CheckContext() error {
	f, err := os.Open("/source/part00")
	if err != nil {
		return err
	}
	defer f.Close()
	sum := os.Getenv("CONTEXT_SHA256")
	if err = checkContext(f, sum); err != nil {
		return err
	}
	return os.WriteFile("/tmp/checked.sha256", []byte(sum), 0644)
}

// Inspect the handoff without extracting files or executing the Dockerfile.
func checkContext(src io.Reader, expected string) error {
	if !artifactDigest.MatchString("sha256:" + expected) {
		return ErrInvalid
	}
	h := sha256.New()
	limited := &io.LimitedReader{R: src, N: maxTransferBytes + 1}
	stream := io.TeeReader(limited, h)
	gz, err := gzip.NewReader(stream)
	if err != nil {
		return ErrInvalid
	}
	defer gz.Close()
	expanded := &io.LimitedReader{R: gz, N: (1 << 30) + (64 << 20)}
	archive := tar.NewReader(expanded)
	found, last := false, ""
	var size int64
	for count := 0; ; count++ {
		entry, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil || count >= 50000 || entry.Typeflag != tar.TypeReg || entry.Name <= last || !fs.ValidPath(entry.Name) || entry.Name == "." || strings.Contains(entry.Name, "\\") || entry.Size < 0 || entry.Size > 128<<20 {
			return ErrInvalid
		}
		size += entry.Size
		if size > 1<<30 {
			return ErrInvalid
		}
		last = entry.Name
		if last == "Dockerfile" {
			found = entry.Size > 0
		}
	}
	if n, err := io.Copy(io.Discard, expanded); err != nil || n != 0 || !found || expanded.N == 0 || limited.N == 0 || fmt.Sprintf("%x", h.Sum(nil)) != expected {
		return ErrInvalid
	}
	return nil
}

func downloadContext(ctx context.Context, url, expected string, out io.Writer) error {
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil || req.URL.User != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return ErrInvalid
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return ErrRemote
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxTransferBytes {
		return ErrRemote
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(resp.Body, maxTransferBytes+1))
	if err != nil || n == 0 || n > maxTransferBytes || fmt.Sprintf("%x", hash.Sum(nil)) != expected {
		return ErrInvalid
	}
	return nil
}
