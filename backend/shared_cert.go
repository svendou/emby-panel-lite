package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Only inspect Certbot's live lineages. Reading status never needs a private key.
func (m *certificateManager) matchingCertificate(host string, withKey bool) *tls.Certificate {
	if !publicIPv4(host) {
		return nil
	}
	entries, err := os.ReadDir(m.liveDir)
	if err != nil {
		return nil
	}
	var best *tls.Certificate
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(m.liveDir, entry.Name())
		chain, err := os.ReadFile(filepath.Join(dir, "fullchain.pem"))
		if err != nil {
			continue
		}
		var pair tls.Certificate
		for data := chain; len(data) > 0; {
			block, rest := pem.Decode(data)
			if block == nil {
				break
			}
			if block.Type == "CERTIFICATE" {
				pair.Certificate = append(pair.Certificate, block.Bytes)
			}
			data = rest
		}
		if len(pair.Certificate) == 0 {
			continue
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil || (best != nil && !leaf.NotAfter.After(best.Leaf.NotAfter)) {
			continue
		}
		pair.Leaf = leaf
		if verifyChain(&pair, host, m.roots) != nil {
			continue
		}
		if withKey {
			key, err := os.ReadFile(filepath.Join(dir, "privkey.pem"))
			if err != nil {
				continue
			}
			// Pair the exact chain we just verified, even if Certbot rotates its symlinks.
			pair, err = tls.X509KeyPair(chain, key)
			if err != nil {
				continue
			}
			pair.Leaf = leaf
		}
		best = &pair
	}
	return best
}

// Called during startup or with mu held. Never drop a working certificate on a read error.
func (m *certificateManager) reloadShared(host string) {
	previous := m.failure
	defer func() {
		if previous != m.failure && m.failure != "" {
			log.Print(m.failure)
		}
	}()
	if m.sharedHost != host || !publicIPv4(host) {
		m.failure = "公网地址与启用时不一致，请通过 SSH 隧道停用 HTTPS 并重新配置。"
		return
	}
	pair := m.matchingCertificate(host, true)
	if pair == nil {
		m.failure = "无法加载匹配的 Certbot 证书，请检查有效期、证书链和私钥读取权限。5 分钟后自动重试。"
		return
	}
	old := m.current.Load()
	if old != nil && old.Leaf.NotAfter.After(pair.Leaf.NotAfter) {
		m.failure = "检测到的 Certbot 证书到期时间更早，已保留当前证书。请检查续期任务。"
		return
	}
	m.current.Store(pair)
	if old == nil || !old.Leaf.Equal(pair.Leaf) {
		log.Printf("Loaded Certbot certificate for %s until %s", host, pair.Leaf.NotAfter.UTC())
	}
	m.failure = ""
}

func (m *certificateManager) warning() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	cert := m.current.Load()
	if cert != nil && time.Until(cert.Leaf.NotAfter) <= 0 {
		return "HTTPS 证书已过期，请立即检查续期状态。"
	}
	if m.failure != "" {
		if cert == nil {
			return "HTTPS 证书不可用，请检查证书设置。"
		}
		return "证书更新失败，仍在使用原证书。请在到期前处理。"
	}
	if cert != nil && time.Until(cert.Leaf.NotAfter) <= 24*time.Hour {
		return "HTTPS 证书将在 24 小时内到期，请检查续期状态。"
	}
	return ""
}
