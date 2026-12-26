// virtagent-fetch downloads a file over http/https with optional SHA-256
// verification. It is a small static helper used by virtagent-update on the
// target system, where BusyBox wget lacks HTTPS support.
package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	rawURL := flag.String("url", "", "http/https URL to download")
	outPath := flag.String("o", "", "output file path")
	wantSHA := flag.String("sha256", "", "expected SHA-256 hex digest (optional)")
	timeoutSec := flag.Int("timeout", 120, "download timeout in seconds")
	insecure := flag.Bool("insecure-skip-verify", false, "skip TLS certificate verification (testing only)")
	flag.Parse()
	if err := run(*rawURL, *outPath, *wantSHA, *timeoutSec, *insecure); err != nil {
		fmt.Fprintln(os.Stderr, "virtagent-fetch:", err.Error())
		os.Exit(1)
	}
}

func run(rawURL, outPath, wantSHA string, timeoutSec int, insecure bool) error {
	rawURL = strings.TrimSpace(rawURL)
	outPath = strings.TrimSpace(outPath)
	if rawURL == "" {
		return errors.New("缺少 -url")
	}
	if outPath == "" {
		return errors.New("缺少 -o 输出路径")
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("仅支持 http/https URL: %q", rawURL)
	}
	wantSHA = strings.ToLower(strings.TrimSpace(wantSHA))
	if wantSHA != "" {
		if len(wantSHA) != 64 {
			return errors.New("sha256 必须为 64 位十六进制字符串")
		}
		if _, err := hex.DecodeString(wantSHA); err != nil {
			return errors.New("sha256 格式无效")
		}
	}
	if timeoutSec <= 0 {
		timeoutSec = 120
	}
	client := &http.Client{Timeout: time.Duration(timeoutSec) * time.Second}
	if insecure {
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // #nosec G402 -- explicit testing flag
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "virtagent-fetch/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	tmp := outPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), resp.Body)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		if copyErr != nil {
			return fmt.Errorf("写入失败: %w", copyErr)
		}
		return closeErr
	}
	got := hex.EncodeToString(h.Sum(nil))
	if wantSHA != "" && got != wantSHA {
		_ = os.Remove(tmp)
		return fmt.Errorf("SHA-256 校验失败: 期望 %s，实际 %s", wantSHA, got)
	}
	if err := os.Rename(tmp, outPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	fmt.Printf("DOWNLOADED %s %d\n", got, mustSize(outPath))
	return nil
}

func mustSize(path string) int64 {
	if fi, err := os.Stat(path); err == nil {
		return fi.Size()
	}
	return 0
}
