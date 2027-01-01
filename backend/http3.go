package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
)

const quicListen = "    listen 443 quic"
const quicHeaders = `    http3 on;
    proxy_hide_header Alt-Svc;
    add_header Alt-Svc 'h3=":443"; ma=86400' always;
`

// Nginx permits reuseport only once per shared UDP address. TCP stays
// enabled on every host, including on builds with no HTTP/3 support.
func withQUIC(body string) string {
	if strings.Contains(body, quicListen) {
		return body
	}
	return addQUICListeners(body, true)
}
func addQUICListeners(body string, first bool) string {
	const tlsListen = "    listen 443 ssl;\n"
	parts := strings.Split(body, tlsListen)
	var b strings.Builder
	b.WriteString(parts[0])
	for i, part := range parts[1:] {
		b.WriteString(tlsListen + quicListen)
		if first && i == 0 {
			b.WriteString(" reuseport")
		}
		b.WriteString(";\n" + quicHeaders + part)
	}
	return b.String()
}

var otherQUIC = regexp.MustCompile(`(?m)^\s*listen\s+(?:[^;\s]+:)?443\s+[^;\n]*\bquic\b`)

// Only upgrade the hash-verified, project-owned file after the TCP site
// has succeeded. Do not install packages or modify another site's listener.
func (g *gateway) enableHTTP3() (string, error) {
	owner, body, err := g.owned()
	if err != nil {
		return "", err
	}
	if owner == nil {
		return "没有托管站点", nil
	}
	configured := strings.Contains(string(body), quicListen)
	version, err := g.run("nginx", "-V")
	if err != nil {
		return "", err
	}
	if !strings.Contains(version, "--with-http_v3_module") {
		if configured {
			return g.disableHTTP3(owner, body)
		}
		return "Nginx 缺少 HTTP/3 模块，继续使用 TCP 443", nil
	}
	dump, err := g.run("nginx", "-T")
	if err != nil {
		if configured {
			return g.disableHTTP3(owner, body)
		}
		return "", err
	}
	// Exclude our own vhosts when checking for conflicting UDP listeners.
	if configured {
		section := "# configuration file " + g.conf + ":"
		before, after, found := strings.Cut(dump, section)
		if !found {
			return "", errors.New("Nginx 未载入托管配置")
		}
		_, rest, _ := strings.Cut(after, "# configuration file ")
		dump = before + rest
	}
	if otherQUIC.MatchString(dump) {
		if configured {
			return g.disableHTTP3(owner, body)
		}
		return "其他站点已配置 QUIC，保持现有 TCP 入口", nil
	}
	socket, err := net.ListenPacket("udp4", "0.0.0.0:443")
	if err != nil {
		if configured {
			// A syntax check alone cannot identify the process holding UDP 443.
			if _, err = g.run("nginx", "-t"); err != nil {
				return "", err
			}
			if g.has != nil && g.has("ss") {
				listeners, e := g.run("ss", "-H", "-4", "-lunp", "sport", "=", ":443")
				if e == nil && strings.Contains(listeners, `"nginx",pid=`) {
					return "Nginx 正在监听 UDP 443，请确认公网可达", nil
				}
				if e == nil && strings.Contains(listeners, "pid=") {
					return g.disableHTTP3(owner, body)
				}
			}
			return "已有 HTTP/3 配置，但无法确认 UDP 443 监听进程，请检查端口", nil
		}
		return "UDP 443 不可用，继续使用 TCP 443", nil
	}
	socket.Close()
	if configured {
		if err = g.reload(true); err != nil {
			return g.disableHTTP3(owner, body)
		}
		return "已重新加载 HTTP/3，请确认公网 UDP 443 可达", nil
	}
	return g.publishHTTP3(owner, body)
}
func (g *gateway) disableHTTP3(owner *ownership, body []byte) (string, error) {
	next := strings.ReplaceAll(string(body), quicListen+" reuseport;\n"+quicHeaders, "")
	next = strings.ReplaceAll(next, quicListen+";\n"+quicHeaders, "")
	if strings.Contains(next, quicListen) {
		return "", errors.New("无法安全移除 HTTP/3 配置")
	}
	return g.replaceTransport(owner, body, []byte(next), false)
}
func (g *gateway) publishHTTP3(owner *ownership, body []byte) (string, error) {
	next := []byte(withQUIC(string(body)))
	if string(next) == string(body) {
		return "托管 TLS 站点尚未就绪", nil
	}
	return g.replaceTransport(owner, body, next, true)
}
func (g *gateway) replaceTransport(owner *ownership, body, next []byte, enabling bool) (string, error) {
	raw, err := os.ReadFile(g.state)
	if err != nil {
		return "", err
	}
	if current, _, e := g.owned(); e != nil || current == nil || current.Hash != hashConfig(body) {
		return "", errors.New("托管配置已变更，请重新检查")
	}
	updated := *owner
	updated.Hash = hashConfig(next)
	state, err := json.Marshal(updated)
	if err != nil {
		return "", err
	}
	if err = writePrivate(g.conf, next); err != nil {
		return "", err
	}
	if err = writePrivate(g.state, state); err == nil {
		err = g.reload(true)
	}
	if err != nil {
		restore := errors.Join(writePrivate(g.conf, body), writePrivate(g.state, raw))
		if restore == nil {
			restore = g.reload(true)
		}
		if restore != nil {
			return "", fmt.Errorf("HTTP/3 回退失败，请检查托管站点: %w", restore)
		}
		if !enabling {
			return "", errors.New("无法切换回 TCP 443，已恢复原站点")
		}
		return "HTTP/3 配置未通过，已恢复 TCP 443", nil
	}
	if !enabling {
		return "HTTP/3 不可用，已恢复 TCP 443", nil
	}
	return "已配置 HTTP/3，请确认公网 UDP 443 可达", nil
}
