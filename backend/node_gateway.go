package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const nodeMarker = "# Independent media hosts\n"

func nodeCertName(host string) string {
	return "emby-panel-lite-node-" + hashConfig([]byte(host))[:24]
}
func (g *gateway) nodeDir(host string) string {
	return filepath.Join(filepath.Dir(g.state), "config", "live", nodeCertName(host))
}

func (g *gateway) nodeSite(req gatewayRequest) (err error) {
	stage := req.progress
	if stage == nil {
		stage = func(string) {}
	}
	stage("正在检查 Nginx 站点")
	owner, body, err := g.owned()
	if err != nil {
		return err
	}
	host := req.NodeHost
	if owner == nil || owner.Config != req.Config || !owner.Config.allowsNode(host) {
		return errors.New("托管站点和节点域名不匹配")
	}
	port := os.Getenv("PROXY_PORT")
	if !validPort(port) || port == os.Getenv("PANEL_PORT") {
		return errors.New("托管影视端口无效")
	}
	base, _, _ := strings.Cut(string(body), nodeMarker)
	if len(certFiles.FindAllString(base, -1)) != 1 {
		return errors.New("原托管站点未就绪")
	}
	hosts := slices.Clone(owner.Nodes)
	for _, h := range hosts {
		if !owner.Config.allowsNode(h) {
			return errors.New("现有节点域名异常")
		}
	}
	i := slices.Index(hosts, host)
	dropping := req.Action == "drop-node"
	if dropping {
		if i < 0 {
			return nil
		}
		hosts = slices.Delete(hosts, i, i+1)
	} else if i < 0 {
		dump, e := g.run("nginx", "-T")
		if e != nil {
			return e
		}
		if conflict(dump, routeConfig{Panel: host}) {
			return fmt.Errorf("Nginx 已有同名站点 %s", host)
		}
		hosts = append(hosts, host)
		slices.Sort(hosts)
	}
	raw, err := os.ReadFile(g.state)
	if err != nil {
		return err
	}
	changed := false
	defer func() {
		if err == nil || !changed {
			return
		}
		stage("正在恢复原有站点")
		// Undo only our own last write, leaving unrelated Nginx files untouched.
		if e := errors.Join(writePrivate(g.conf, body), writePrivate(g.state, raw)); e != nil {
			err = errors.Join(err, e)
		} else {
			err = errors.Join(err, g.reload(true))
		}
	}()
	root := filepath.Join(filepath.Dir(g.state), "webroot")
	publish := func(challenge bool) error {
		var b strings.Builder
		b.WriteString(base)
		if len(hosts) > 0 {
			b.WriteString(nodeMarker)
		}
		for _, h := range hosts {
			fmt.Fprintf(&b, `server {
    listen 80;
    server_name %s;
    location ^~ /.well-known/acme-challenge/ { root %s; }
    location / { return 404; }
}
`, h, root)
			if challenge && h == host && i < 0 {
				continue
			}
			writeTLSHost(&b, h, g.nodeDir(h), port)
		}
		changed = true
		site := b.String()
		if strings.Contains(base, quicListen) {
			site = base + addQUICListeners(strings.TrimPrefix(site, base), false)
		}
		if e := g.write(owner.Config, site, owner.Local, hosts...); e != nil {
			return e
		}
		return g.reload(true)
	}
	if !dropping && !g.certificate(g.nodeDir(host), host) {
		if req.Action == "restore-node" {
			return errors.New("无法恢复原节点证书")
		}
		if !g.has("certbot") {
			return errors.New("请先在服务器安装 Certbot")
		}
		if err = os.MkdirAll(root, 0755); err != nil {
			return err
		}
		stage("正在配置域名验证入口")
		if err = publish(true); err != nil {
			return err
		}
		args := certbotArgs("certonly", "--webroot", "-w", root, "--cert-name", nodeCertName(host), "--agree-tos", "--register-unsafely-without-email", "-d", host)
		stage("正在通过 Certbot 申请证书")
		if _, err = g.run("certbot", args...); err != nil {
			return fmt.Errorf("%s 签发失败，请检查 DNS、TCP 80、CAA 和 Certbot 日志", host)
		}
		if !g.certificate(g.nodeDir(host), host) {
			return errors.New("节点证书未通过信任校验")
		}
	}
	stage("正在加载 Nginx 配置")
	return publish(false)
}
