package codelab

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The TypeScript compiler (a self-contained native program since version 7) answers navigation in
// TypeScript. It is downloaded only when the user asks for it, from the npm registry, with the
// version and checksums fixed here. Like every program of this machine it is not synced.

const (
	tsVersion     = "7.0.2"
	tsMaxArchive  = 64 << 20
	tsMaxUnpacked = 256 << 20
)

// SHA-512 of the published archives, as listed by the registry.
var tsArchives = map[string]string{
	"linux-x64":    "EYdf2cNg7rgCWJnxCdJ+F3V39O8ihb37eHAu1LK8oAFizgTQbPOK7zHHXbPt8rX24COqODXeI3sIf0fCXG7H/A==",
	"linux-arm64":  "Qh4eU4/y3yDjnfjjyPYihMj5/ODIlmt+Bzu17OI+fiSRDW57QmU5SiN63exPRNJPKUzcc1INa1NXdrJ+MqHjUQ==",
	"darwin-x64":   "SZ9xZInqApNlNGc9s0W1VSsktYSOe9cFqNOIqmN1Gs8SmkjKZYFt017G4VwPxASInODuAdbTW7sXiFUf893RgA==",
	"darwin-arm64": "gowzar9MwS/aRWp6f3a4KUqzRjAZjOsmGNCM6LcTgXum+dBfgsBVMN+AgvOCCbguXyick6LJhpBszxMebJ8syA==",
}

var tsRegistry = "https://registry.npmjs.org" // replaced in tests

func tsPlatform() string {
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	return runtime.GOOS + "-" + arch
}

func (m *Module) tsDir() string { return filepath.Join(m.DataDir, "bin", "typescript-"+tsVersion) }

func (m *Module) tsBinary() string { return filepath.Join(m.tsDir(), "lib", "tsc") }

type tsStatus struct {
	Supported  bool   `json:"supported"`
	Reason     string `json:"reason,omitempty"`
	Installed  bool   `json:"installed"`
	Installing bool   `json:"installing"`
	Error      string `json:"error,omitempty"`
	Version    string `json:"version"`
}

func (m *Module) tsStatus() tsStatus {
	s := tsStatus{Version: tsVersion, Supported: true}
	if !m.localAllowed() {
		s.Supported, s.Reason = false, "服务器模式没有开放在本机运行程序，TypeScript 跳转不可用"
	} else if tsArchives[tsPlatform()] == "" {
		s.Supported, s.Reason = false, "没有适用于 "+tsPlatform()+" 的 TypeScript 程序"
	}
	if fi, err := os.Stat(m.tsBinary()); err == nil && fi.Mode().IsRegular() {
		s.Installed = true
	}
	m.tsInstallMu.Lock()
	s.Installing, s.Error = m.tsInstalling, m.tsInstallErr
	m.tsInstallMu.Unlock()
	return s
}

func (m *Module) handleTSStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, m.tsStatus())
}

func (m *Module) handleTSInstall(w http.ResponseWriter, _ *http.Request) {
	s := m.tsStatus()
	if !s.Supported {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": s.Reason})
		return
	}
	m.tsInstallMu.Lock()
	start := !s.Installed && !m.tsInstalling
	if start {
		m.tsInstalling, m.tsInstallErr = true, ""
	}
	m.tsInstallMu.Unlock()
	if start {
		go func() {
			ctx, cancel := context.WithTimeout(m.ctx, 10*time.Minute)
			defer cancel()
			err := m.installTS(ctx, tsArchives[tsPlatform()])
			m.tsInstallMu.Lock()
			m.tsInstalling = false
			if err != nil {
				m.tsInstallErr = err.Error()
			}
			m.tsInstallMu.Unlock()
		}()
	}
	writeJSON(w, http.StatusAccepted, m.tsStatus())
}

func (m *Module) installTS(ctx context.Context, sum string) error {
	name := "typescript-" + tsPlatform()
	url := fmt.Sprintf("%s/@typescript/%s/-/%s-%s.tgz", tsRegistry, name, name, tsVersion)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败: %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, tsMaxArchive+1))
	if err != nil {
		return fmt.Errorf("下载中断: %w", err)
	}
	if len(raw) > tsMaxArchive {
		return errors.New("下载的文件过大")
	}
	if got := sha512.Sum512(raw); base64.StdEncoding.EncodeToString(got[:]) != sum {
		return errors.New("校验不一致，已丢弃下载的文件")
	}
	parent := filepath.Dir(m.tsDir())
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".typescript-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := unpackNPM(raw, tmp); err != nil {
		return fmt.Errorf("解压失败: %w", err)
	}
	if err := os.Chmod(filepath.Join(tmp, "lib", "tsc"), 0o755); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	_ = os.RemoveAll(m.tsDir()) // an incomplete copy: a working one is never replaced
	return os.Rename(tmp, m.tsDir())
}

// unpackNPM extracts the regular files of an npm archive, whose entries all lie below "package/".
func unpackNPM(raw []byte, dest string) error {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	left := int64(tsMaxUnpacked)
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := strings.CutPrefix(path.Clean(h.Name), "package/")
		if h.Typeflag != tar.TypeReg || !ok {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return errors.New("压缩包含有非法路径")
		}
		if left -= h.Size; left < 0 {
			return errors.New("解压后过大")
		}
		full := filepath.Join(dest, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, tr)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
}
