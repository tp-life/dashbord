package deploy

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type fsEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

// handleFSList lists files and subdirectories on the local machine for browsing scattered project folders.
func (s *Server) handleFSList(w http.ResponseWriter, r *http.Request) {
	reqPath := strings.TrimSpace(r.URL.Query().Get("path"))
	home, _ := os.UserHomeDir()
	if reqPath == "" {
		reqPath = home
	} else if strings.HasPrefix(reqPath, "~/") {
		reqPath = filepath.Join(home, reqPath[2:])
	}
	reqPath = filepath.Clean(reqPath)

	entries, err := os.ReadDir(reqPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	items := make([]fsEntry, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && name != ".env" && name != ".ssh" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, fsEntry{
			Name:  name,
			Path:  filepath.Join(reqPath, name),
			IsDir: e.IsDir(),
			Size:  info.Size(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})

	parent := filepath.Dir(reqPath)
	if parent == reqPath {
		parent = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"current": reqPath,
		"parent":  parent,
		"home":    home,
		"entries": items,
	})
}

// handleFSPickDir opens macOS native Finder folder chooser dialog and returns the selected directory path.
func (s *Server) handleFSPickDir(w http.ResponseWriter, r *http.Request) {
	if runtime.GOOS != "darwin" {
		writeErr(w, http.StatusNotImplemented, errors.New("仅 macOS 支持唤起原生 Finder 目录选择器，请使用内置目录树浏览"))
		return
	}
	cmd := exec.Command("osascript", "-e", `POSIX path of (choose folder with prompt "选择本机项目或产物文件夹")`)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		// User cancelled dialog
		if strings.Contains(errBuf.String(), "-128") {
			writeJSON(w, http.StatusOK, map[string]any{"cancelled": true, "path": ""})
			return
		}
		writeErr(w, http.StatusBadRequest, errors.New(strings.TrimSpace(errBuf.String())))
		return
	}
	chosen := strings.TrimRight(strings.TrimSpace(out.String()), "/")
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": false, "path": chosen})
}

// handleFSSSHKeys scans ~/.ssh for usable private key files to offer a dropdown in the Host modal.
func (s *Server) handleFSSSHKeys(w http.ResponseWriter, r *http.Request) {
	home, err := os.UserHomeDir()
	if err != nil {
		writeJSON(w, http.StatusOK, []string{})
		return
	}
	sshDir := filepath.Join(home, ".ssh")
	entries, err := os.ReadDir(sshDir)
	if err != nil {
		writeJSON(w, http.StatusOK, []string{})
		return
	}

	skip := map[string]bool{
		"known_hosts": true, "known_hosts.old": true, "config": true,
		"authorized_keys": true, "environment": true,
	}
	keys := make([]string, 0)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if skip[name] || strings.HasSuffix(name, ".pub") || strings.HasPrefix(name, ".") {
			continue
		}
		keys = append(keys, "~/.ssh/"+name)
	}
	sort.Strings(keys)
	writeJSON(w, http.StatusOK, keys)
}
