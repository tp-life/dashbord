package sshkit

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// ProxyResolver returns the SOCKS5 proxy address (host:port) for hosts marked "via proxy", or an
// error explaining why it is unavailable. It is installed by main when the proxyd integration exists.
type ProxyResolver func(ctx context.Context) (string, error)

var (
	proxyMu       sync.RWMutex
	proxyResolver ProxyResolver
)

// SetProxyResolver installs the resolver used for Host.ViaProxy.
func SetProxyResolver(r ProxyResolver) {
	proxyMu.Lock()
	proxyResolver = r
	proxyMu.Unlock()
}

// dialFirstHop opens the TCP connection for the outermost hop, through the proxy when requested.
func dialFirstHop(ctx context.Context, addr string, viaProxy bool, timeout time.Duration) (net.Conn, error) {
	if !viaProxy {
		return dialRawTCP(ctx, addr, timeout)
	}
	proxyMu.RLock()
	r := proxyResolver
	proxyMu.RUnlock()
	if r == nil {
		return nil, errors.New("该机器设置为经 proxyd 代理连接，但 proxyd 集成不可用")
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	proxyAddr, err := r(pctx)
	if err != nil {
		return nil, fmt.Errorf("获取 proxyd 代理端口失败: %w", err)
	}
	conn, err := dialRawTCP(ctx, proxyAddr, timeout)
	if err != nil {
		return nil, fmt.Errorf("连接 proxyd 代理 %s 失败: %w", proxyAddr, err)
	}
	if err := socks5Connect(conn, addr, timeout); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("经 proxyd 代理连接 %s 失败: %w", addr, err)
	}
	return conn, nil
}

// socks5Connect performs a no-auth SOCKS5 CONNECT handshake (RFC 1928) on conn. The target host
// name is sent as a domain so the proxy resolves it (works with fake-ip / rule-based routing).
func socks5Connect(conn net.Conn, addr string, timeout time.Duration) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("端口不正确: %s", portStr)
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	defer conn.SetDeadline(time.Time{})

	if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
		return err
	}
	var resp [2]byte
	if _, err := io.ReadFull(conn, resp[:]); err != nil {
		return fmt.Errorf("SOCKS5 握手失败: %w", err)
	}
	if resp[0] != 5 || resp[1] != 0 {
		return errors.New("代理要求认证或不是 SOCKS5（请确认 proxyd 混合端口未开启认证）")
	}

	req := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(append(req, 1), ip4...)
		} else {
			req = append(append(req, 4), ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return errors.New("主机名过长")
		}
		req = append(append(req, 3, byte(len(host))), host...)
	}
	req = binary.BigEndian.AppendUint16(req, uint16(port))
	if _, err := conn.Write(req); err != nil {
		return err
	}
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fmt.Errorf("SOCKS5 连接失败: %w", err)
	}
	if hdr[1] != 0 {
		return fmt.Errorf("代理拒绝连接（SOCKS5 错误码 %d）", hdr[1])
	}
	var skip int
	switch hdr[3] {
	case 1:
		skip = 4
	case 4:
		skip = 16
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return err
		}
		skip = int(l[0])
	default:
		return errors.New("SOCKS5 响应格式错误")
	}
	_, err = io.ReadFull(conn, make([]byte, skip+2))
	return err
}
