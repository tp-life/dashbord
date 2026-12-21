package deploy

import (
	"encoding/json"
	"errors"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"net"
	"net/http"
	"strings"

	"github.com/tp-life/dashbord/modules/hostkit/cloudflare"

	"github.com/go-chi/chi/v5"
)

func (s *Server) newCFClient(overrideToken string) (*cloudflare.Client, error) {
	token := strings.TrimSpace(overrideToken)
	if token == "" {
		cfg, err := s.Store.GetCloudflareConfig()
		if err != nil {
			return nil, err
		}
		token = cfg.APIToken
	}
	if token == "" {
		return nil, errors.New("尚未配置 Cloudflare API Token，请先前往「Cloudflare DNS」页面配置")
	}
	c := cloudflare.NewClient(token)
	if s.CFBaseURL != "" {
		c.BaseURL = s.CFBaseURL
	}
	return c, nil
}

func (s *Server) handleGetCloudflareConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.Store.GetCloudflareConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleSaveCloudflareConfig(w http.ResponseWriter, r *http.Request) {
	var in model.CloudflareConfigInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	saved, err := s.Store.SaveCloudflareConfig(in)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleTestCloudflare(w http.ResponseWriter, r *http.Request) {
	var body struct {
		APIToken string `json:"api_token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	client, err := s.newCFClient(body.APIToken)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	zones, err := client.VerifyToken(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"zones": zones,
	})
}

func (s *Server) handleListCloudflareZones(w http.ResponseWriter, r *http.Request) {
	client, err := s.newCFClient("")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	zones, err := client.ListZones(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, zones)
}

func (s *Server) handleListCloudflareRecords(w http.ResponseWriter, r *http.Request) {
	zoneID := chi.URLParam(r, "zoneId")
	name := r.URL.Query().Get("name")
	client, err := s.newCFClient("")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	records, err := client.ListDNSRecords(r.Context(), zoneID, name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, records)
}

func (s *Server) handleUpsertCloudflareRecord(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ZoneID    string `json:"zone_id"`
		Domain    string `json:"domain"`
		Type      string `json:"type"`
		Content   string `json:"content"`
		HostID    string `json:"host_id"`     // Optional: auto-resolve IP from managed host
		UseJumpIP bool   `json:"use_jump_ip"` // Optional: use outermost bastion public IP when target is RFC1918 private IP
		Proxied   *bool  `json:"proxied"`
		TTL       int    `json:"ttl"`
		Comment   string `json:"comment"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	content := strings.TrimSpace(body.Content)
	if content == "" && strings.TrimSpace(body.HostID) != "" {
		host, err := s.Store.GetHost(body.HostID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("未找到对应的目标机器"))
			return
		}
		candidateIP := strings.TrimSpace(host.Host)
		if isPrivateOrLoopbackIP(candidateIP) {
			if body.UseJumpIP && len(host.JumpChain) > 0 && !isPrivateOrLoopbackIP(host.JumpChain[0].Host) {
				candidateIP = strings.TrimSpace(host.JumpChain[0].Host)
			} else if len(host.JumpChain) > 0 && !isPrivateOrLoopbackIP(host.JumpChain[0].Host) {
				writeErr(w, http.StatusBadRequest, errors.New(
					"目标机器 ("+candidateIP+") 为内网私有地址，不能直接解析到公网 DNS；可勾选使用跳板机公网 IP ("+host.JumpChain[0].Host+") 或手动输入公网入口 IP",
				))
				return
			} else {
				writeErr(w, http.StatusBadRequest, errors.New(
					"目标机器 ("+candidateIP+") 为内网私有地址，不能直接写入公网 Cloudflare DNS，请手动指定公网入口地址",
				))
				return
			}
		}
		content = candidateIP
	}
	domain := cloudflare.CleanDomain(body.Domain)
	if domain == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请填写有效的域名"))
		return
	}
	if net.ParseIP(domain) != nil {
		writeErr(w, http.StatusBadRequest, errors.New("IP 地址无需配置 Cloudflare DNS 解析，请输入域名"))
		return
	}

	cfg, _ := s.Store.GetCloudflareConfig()
	proxied := false
	if body.Proxied != nil {
		proxied = *body.Proxied
	} else if cfg != nil {
		proxied = cfg.DefaultProxied
	}

	comment := strings.TrimSpace(body.Comment)
	if comment == "" {
		comment = "Managed by Dashbord"
	}

	client, err := s.newCFClient("")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := client.UpsertDNSRecord(r.Context(), cloudflare.UpsertRecordRequest{
		ZoneID:  body.ZoneID,
		Domain:  domain,
		Type:    body.Type,
		Content: content,
		Proxied: proxied,
		TTL:     body.TTL,
		Comment: comment,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDeleteCloudflareRecord(w http.ResponseWriter, r *http.Request) {
	zoneID := chi.URLParam(r, "zoneId")
	recordID := chi.URLParam(r, "recordId")
	client, err := s.newCFClient("")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := client.DeleteDNSRecord(r.Context(), zoneID, recordID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func isPrivateOrLoopbackIP(addr string) bool {
	ip := net.ParseIP(strings.TrimSpace(addr))
	if ip == nil {
		return false
	}
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
}
