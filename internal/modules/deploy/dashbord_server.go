package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/internal/store"
	"github.com/tp-life/dashbord/modules/hostkit/caddy"
	"github.com/tp-life/dashbord/modules/hostkit/dashbordserver"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// 部署 Dashbord 服务器: installs Dashbord itself on a Linux host in the server profile behind Caddy
// HTTPS, sets its panel password and (optionally) joins it to this device's sync, so phones and
// other browsers can use it.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded): the request is not persisted.
// The panel password and the sync secrets only travel over SSH (stdin / 0600 temp files) to the new
// instance's own API; that instance keeps its own device ID.

type dashbordServerRequest struct {
	Options       dashbordserver.Options `json:"options"`
	CloudflareDNS bool                   `json:"cloudflare_dns"`
	DNSTarget     string                 `json:"dns_target"`
	PanelPassword string                 `json:"panel_password"`
	// PushSync writes this device's sync storage settings (same bucket and passphrase) to the new
	// instance, so it joins as another device.
	PushSync bool `json:"push_sync"`
}

const minPanelPassword = 8

func (req *dashbordServerRequest) validate() error {
	if err := req.Options.Normalize(); err != nil {
		return err
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.PanelPassword)) < minPanelPassword {
		return fmt.Errorf("面板访问口令至少 %d 位：服务器面板会暴露在公网上", minPanelPassword)
	}
	return nil
}

// serverSyncSettings derives the new instance's sync settings from this device's: same storage and
// passphrase, but its own device ID and name, and never the modules that act on the machine itself.
func serverSyncSettings(cur store.SyncSettings, deviceName string) (store.SyncSettings, error) {
	if strings.TrimSpace(cur.Bucket) == "" || strings.TrimSpace(cur.AccessKey) == "" || cur.SecretKey == "" {
		return store.SyncSettings{}, errors.New("本机尚未配置同步存储")
	}
	if cur.Passphrase == "" {
		return store.SyncSettings{}, errors.New("本机尚未设置同步口令")
	}
	out := cur
	out.DeviceID = "" // the server keeps the ID it generated itself
	out.DeviceName = deviceName
	out.Enabled = true
	out.Modules.Proxyd = false    // desktop proxy config must not land in the server's proxyd
	out.Modules.Tailscale = false // node settings are per machine
	out.HasSecret, out.HasPassphrase = false, false
	return out, nil
}

func (s *Server) handleInstallDashbordServer(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body dashbordServerRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := body.validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	if host.IsDarwin() {
		writeErr(w, http.StatusBadRequest, errors.New("Dashbord 服务器一键部署仅支持 Linux（systemd）机器"))
		return
	}
	opts := body.Options
	override := strings.TrimSpace(body.DNSTarget)
	if body.CloudflareDNS {
		if override != "" && !isPublicIP(override) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("解析目标需为公网 IP 地址: %s", override))
			return
		}
		if _, err := s.newCFClient(""); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	var syncCfg *store.SyncSettings
	if body.PushSync {
		cur, err := s.Store.GetSyncSettings()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		sc, err := serverSyncSettings(cur, host.Name)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("无法加入同步：%w，请先在「设置 › 同步」中完成配置，或取消勾选「加入同步」", err))
			return
		}
		syncCfg = &sc
	}
	password := strings.TrimSpace(body.PanelPassword)

	job := func(ctx context.Context, h *store.Host, emit func(string)) error {
		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(ctx, h, 15*time.Second)
		if err != nil {
			return err
		}
		defer client.Close()

		uname, err := client.Run("uname -sm")
		if err != nil {
			return fmt.Errorf("读取系统信息失败: %w", err)
		}
		fields := strings.Fields(uname)
		if len(fields) < 2 || fields[0] != "Linux" {
			return fmt.Errorf("目标机器不是 Linux: %s", strings.TrimSpace(uname))
		}
		arch, err := dashbordserver.GoArch(fields[1])
		if err != nil {
			return err
		}

		// 1. Binary.
		staged := "/tmp/dashbord-server-" + uuid.NewString()[:8]
		source := opts.Source
		if source == dashbordserver.SourceAuto {
			if runtime.GOOS == "linux" && runtime.GOARCH == arch {
				source = dashbordserver.SourceUpload
			} else {
				source = dashbordserver.SourceRelease
			}
		}
		emit("========================================")
		switch source {
		case dashbordserver.SourceUpload:
			if runtime.GOOS != "linux" || runtime.GOARCH != arch {
				return fmt.Errorf("本机是 %s/%s，目标机器是 linux/%s，无法直接上传本机程序，请改用「下载最新 Release」", runtime.GOOS, runtime.GOARCH, arch)
			}
			exe, err := os.Executable()
			if err != nil {
				return fmt.Errorf("定位本机程序失败: %w", err)
			}
			emit(fmt.Sprintf("上传本机 Dashbord 程序（与当前版本一致）到 %s ...", staged))
			last := time.Time{}
			if err := client.UploadFile(ctx, exe, staged, func(sent, total int64) {
				if time.Since(last) > 2*time.Second || sent == total {
					last = time.Now()
					emit(fmt.Sprintf("  已上传 %.1f / %.1f MB", float64(sent)/1e6, float64(total)/1e6))
				}
			}); err != nil {
				return fmt.Errorf("上传程序失败: %w", err)
			}
		default:
			emit(fmt.Sprintf("在目标机器上下载 Dashbord（linux/%s）...", arch))
			if _, err := client.RunSudoStream(ctx, opts.RenderFetchScript(arch, staged), emit); err != nil {
				return fmt.Errorf("下载程序失败: %w", err)
			}
		}

		// 2. DNS.
		if body.CloudflareDNS {
			target, how, err := pickDNSTarget(h, override, func() (string, error) { return detectPublicIP(client) })
			if err != nil {
				return err
			}
			emit(fmt.Sprintf("[Cloudflare] 解析目标 IP: %s（%s）", target, how))
			if err := s.upsertDNSOnly(ctx, opts.Domain, target, "Managed by Dashbord (dashbord server)", emit); err != nil {
				return err
			}
		} else {
			emit(fmt.Sprintf("[DNS] 未启用 Cloudflare 自动解析，请确认 %s 已解析到这台机器，否则 HTTPS 证书无法签发", opts.Domain))
		}

		// 3. Service.
		emit("========================================")
		emit("安装 systemd 服务（服务器模式，仅监听本机回环地址）")
		if err := client.WriteRemoteFileSudo(dashbordserver.UnitPath, opts.RenderUnit(), "0644"); err != nil {
			return fmt.Errorf("写入 systemd 单元失败: %w", err)
		}
		if _, err := client.RunSudoStream(ctx, opts.RenderInstallScript(staged), emit); err != nil {
			return fmt.Errorf("启动 Dashbord 失败: %w", err)
		}

		// 4. HTTPS.
		emit("========================================")
		if err := s.EnsureCaddy(ctx, client, emit); err != nil {
			return err
		}
		if err := caddy.ApplySite(client, dashbordserver.CaddySlug, opts.RenderCaddySite(), emit); err != nil {
			return err
		}

		// 5. First login: sync settings first (needs the setup token), then the password, which
		// retires the token.
		emit("========================================")
		tok, _ := client.RunSudo(dashbordserver.SetupTokenScript())
		tok = strings.TrimSpace(tok)
		if tok == "" {
			emit("该机器上的 Dashbord 已设置过访问口令（重新安装），保留原口令与同步配置，不做修改")
		} else {
			call := func(method, path string, payload any, timeout time.Duration) error {
				data, err := json.Marshal(payload)
				if err != nil {
					return err
				}
				tmp := "/tmp/dashbord-wiz-" + uuid.NewString()[:8] + ".json"
				if _, err := client.WriteFile(ctx, tmp, data, 0o600); err != nil {
					return err
				}
				out, err := client.RunPOSIXScript(opts.APICallScript(method, path, tok, tmp, timeout))
				if err != nil {
					return fmt.Errorf("%w: %s", err, strings.TrimSpace(out))
				}
				return nil
			}
			if syncCfg != nil {
				emit(fmt.Sprintf("写入同步配置（存储桶 %s，设备名 %s，不同步 proxyd / 组网）...", syncCfg.Bucket, syncCfg.DeviceName))
				if err := call(http.MethodPut, "/api/sync/settings", syncCfg, 30*time.Second); err != nil {
					return fmt.Errorf("写入同步配置失败: %w", err)
				}
				if err := call(http.MethodPost, "/api/sync/run", map[string]any{}, 4*time.Minute); err != nil {
					emit("首次同步未能立即开始，将按同步间隔自动进行: " + err.Error())
				} else {
					emit("已开始首次同步")
				}
			}
			emit("设置面板访问口令...")
			if err := call(http.MethodPut, "/api/settings/panel", map[string]any{"new_password": password}, 30*time.Second); err != nil {
				return fmt.Errorf("设置访问口令失败: %w", err)
			}
			emit("访问口令已设置，初始化令牌已失效")
		}

		// 6. Reachability from here (certificates can take a minute on first issue).
		emit("========================================")
		if err := checkPanelHealth(ctx, opts.URL()); err != nil {
			emit(fmt.Sprintf("暂时无法从本机访问 %s（%v）。首次签发证书可能需要一两分钟；若持续失败请检查 DNS 与 80/443 端口", opts.URL(), err))
		} else {
			emit("HTTPS 访问正常")
		}
		emit(fmt.Sprintf("完成：用浏览器或手机打开 %s ，使用刚设置的访问口令登录。手机上可「添加到主屏幕」。", opts.URL()))
		if !opts.AllowExec {
			emit("服务器模式下本机服务、脚本运行等高危能力默认关闭（见 docs/server-deploy.md）")
		}
		return nil
	}

	snap, err := s.InitTasks.StartJob(host.ID, "部署 Dashbord 服务器 ("+opts.Domain+")", job)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, snap)
}

// handlePreviewDashbordServer shows the unit, Caddy site and scripts without touching the host.
func (s *Server) handlePreviewDashbordServer(w http.ResponseWriter, r *http.Request) {
	var body dashbordServerRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	opts := body.Options
	if err := opts.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sync := map[string]any{"available": false}
	if cur, err := s.Store.GetSyncSettings(); err == nil {
		if sc, err := serverSyncSettings(cur, ""); err == nil {
			sync = map[string]any{"available": true, "bucket": sc.Bucket, "provider": sc.Provider}
		} else {
			sync["reason"] = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"url":         opts.URL(),
		"unit":        opts.RenderUnit(),
		"caddy":       opts.RenderCaddySite(),
		"local_os":    runtime.GOOS,
		"local_arch":  runtime.GOARCH,
		"sync":        sync,
		"release_api": dashbordserver.ReleaseAPI,
	})
}

func checkPanelHealth(ctx context.Context, base string) error {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, base+"/api/health", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
