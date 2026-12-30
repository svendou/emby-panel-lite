package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const gatewaySocket = "/run/emby-panel-lite-gateway.sock"
const gatewayRoot = "/var/lib/emby-panel-lite-gateway"
const renewReport = gatewayRoot + "/renew-status.json"

type renewalStatus struct {
	Time   time.Time `json:"time"`
	Failed bool      `json:"failed"`
}

const nginxFile = "/etc/nginx/conf.d/zz-emby-panel-lite.conf"
const nginxSitesFile = "/etc/nginx/sites-enabled/zz-emby-panel-lite.conf"
const webroot = gatewayRoot + "/webroot"
const certRoot = gatewayRoot + "/config"
const lineage = certRoot + "/live/emby-panel-lite"
const managedLabel = "# Managed by emby-panel-lite. Do not edit.\n"

type gatewayRequest struct {
	Action   string
	NodeHost string
	Config   routeConfig
	Install  bool
	IP       string
	Track    bool
	progress func(string)
}
type gatewayReply struct{ Message, Error, Stage string }

func gatewayCall(req gatewayRequest) (string, error) {
	conn, err := net.DialTimeout("unix", gatewaySocket, 3*time.Second)
	if err != nil {
		return "", errors.New("未连接到本机托管服务，请用新版安装脚本更新，或使用自定义反代")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(12 * time.Minute))
	req.Track = req.progress != nil
	if err = json.NewEncoder(conn).Encode(req); err != nil {
		return "", err
	}
	return readGatewayReply(conn, req.progress)
}

func readGatewayReply(r io.Reader, progress func(string)) (string, error) {
	dec := json.NewDecoder(io.LimitReader(r, 16384))
	for {
		var result gatewayReply
		if err := dec.Decode(&result); err != nil {
			return "", errors.New("托管服务未响应，请查看 systemd 日志")
		}
		if result.Error != "" {
			return "", errors.New(result.Error)
		}
		if result.Stage == "" {
			return result.Message, nil
		}
		if progress != nil {
			progress(result.Stage)
		}
	}
}

func gatewayMain(action string) error {
	release, err := lockGateway()
	if err != nil {
		return err
	}
	defer release()
	g := newGateway()
	switch action {
	case "--gateway-renew":
		err := g.renew()
		if _, e := os.Stat(g.state); e == nil {
			raw, _ := json.Marshal(renewalStatus{time.Now(), err != nil})
			err = errors.Join(err, writePrivate(renewReport, raw))
		}
		return err
	case "--gateway-remove":
		return g.remove(nil)
	}
	// systemd passes one local connection on stdin. No command, path, port or template comes from the web client.
	var in gatewayRequest
	var out gatewayReply
	if json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(&in) != nil {
		return errors.New("无效的托管请求")
	}
	enc := json.NewEncoder(os.Stdout)
	if in.Track {
		in.progress = func(stage string) { _ = enc.Encode(gatewayReply{Stage: stage}) }
	}
	out.Message, err = g.handle(in)
	if err != nil {
		out.Error = err.Error()
	}
	return enc.Encode(out)
}

type gateway struct {
	conf, state, live string
	run               func(string, ...string) (string, error)
	has               func(string) bool
	roots             *x509.CertPool
}

func newGateway() *gateway {
	conf := nginxFile
	if _, err := os.Lstat(nginxSitesFile); err == nil {
		conf = nginxSitesFile
	}
	return &gateway{conf: conf, state: gatewayRoot + "/owner.json", live: "/etc/letsencrypt/live", run: runGateway, has: func(name string) bool { _, err := exec.LookPath(name); return err == nil }}
}
func runGateway(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "LC_ALL=C")
	b, err := cmd.CombinedOutput()
	// nginx -T can contain private upstream details. Never send command output to the browser.
	if err != nil {
		return "", fmt.Errorf("%s 执行失败，请检查系统服务、软件源和日志（%v）", name, err)
	}
	return string(b), nil
}
func validPort(s string) bool {
	n, e := strconv.Atoi(s)
	return e == nil && strconv.Itoa(n) == s && n > 0 && n <= 65535 && n != 443 && n != 80
}

type ownership struct {
	Config   routeConfig
	Hash     string
	Local    bool
	CertHash string
	Nodes    []string `json:",omitempty"`
}

var certFiles = regexp.MustCompile(`(?m)^    ssl_certificate ([^;]+);`)

func chainHash(body []byte) string {
	var sum []byte
	for _, line := range certFiles.FindAllSubmatch(body, -1) {
		b, err := os.ReadFile(string(line[1]))
		if err != nil {
			return ""
		}
		sum = append(sum, b...)
	}
	if len(sum) == 0 {
		return ""
	}
	return hashConfig(sum)
}

func hashConfig(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func (g *gateway) owned() (*ownership, []byte, error) {
	raw, err := os.ReadFile(g.state)
	body, ferr := os.ReadFile(g.conf)
	if errors.Is(err, os.ErrNotExist) && errors.Is(ferr, os.ErrNotExist) {
		return nil, nil, nil
	}
	var owner ownership
	if err != nil || ferr != nil || json.Unmarshal(raw, &owner) != nil || !strings.HasPrefix(string(body), managedLabel) || owner.Hash != hashConfig(body) {
		return nil, nil, errors.New("托管文件已被修改或不属于本项目，已停止操作。请检查 emby-panel-lite.conf 和 owner.json")
	}
	return &owner, body, nil
}
func (g *gateway) write(c routeConfig, body string, local bool, hosts ...string) error {
	if _, _, err := g.owned(); err != nil {
		return err
	}
	raw, err := json.Marshal(ownership{Config: c, Hash: hashConfig([]byte(body)), Local: local, CertHash: chainHash([]byte(body)), Nodes: hosts})
	if err != nil {
		return err
	}
	if err = writePrivate(g.conf, []byte(body)); err != nil {
		return err
	}
	return writePrivate(g.state, raw)
}
func (g *gateway) reload(wantFile bool) error {
	text, err := g.run("nginx", "-T")
	if err != nil || strings.Contains(text, "conflicting server name") || (wantFile && !strings.Contains(text, "# configuration file "+g.conf+":")) {
		return errors.New("Nginx 未载入专用配置或存在域名冲突，请检查 nginx -T 和 conf.d 目录")
	}
	if _, err = g.run("nginx", "-t"); err != nil {
		return err
	}
	if wantFile {
		// Do not take over a pre-existing default site, especially an IP-only TLS listener.
		_, after, _ := strings.Cut(text, "# configuration file "+g.conf+":")
		next := strings.Index(after, "# configuration file ")
		if next >= 0 {
			before, _, _ := strings.Cut(text, "# configuration file "+g.conf+":")
			for _, port := range []string{"80", "443"} {
				listen := regexp.MustCompile("(?m)^\\s*listen\\s+(?:0[.]0[.]0[.]0:)?" + port + "(?:[ ;]|$)")
				if listen.MatchString(after[:next]) && !listen.MatchString(before) && listen.MatchString(after[next:]) {
					return errors.New("当前加载顺序会影响已有默认站点，请先为原站点设置 default_server，或使用自定义反代")
				}
			}
		}
	}
	_, err = g.run("systemctl", "reload", "nginx")
	return err
}
func (g *gateway) remove(want *routeConfig) error {
	owner, body, err := g.owned()
	if err != nil || owner == nil {
		return err
	}
	if want != nil && owner.Config != *want {
		return errors.New("托管域名不一致，未删除配置")
	}
	if err = os.Remove(g.conf); err != nil {
		return err
	}
	if _, e := g.run("systemctl", "is-active", "--quiet", "nginx"); e == nil {
		if e = g.reload(false); e != nil {
			return errors.Join(e, writePrivate(g.conf, body))
		}
	}
	if g.state == gatewayRoot+"/owner.json" {
		_ = os.Remove(renewReport)
	}
	return os.Remove(g.state)
}

func (g *gateway) certificate(dir, host string) bool {
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem"))
	if err != nil {
		return false
	}
	pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
	return err == nil && verifyChain(&pair, host, g.roots) == nil && time.Until(pair.Leaf.NotAfter) > 24*time.Hour
}

var safeLineage = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

func (g *gateway) findPair(c routeConfig) ([2]string, bool) {
	var dirs [2]string
	entries, _ := os.ReadDir(g.live)
	for i, host := range []string{c.Panel, c.Media} {
		for _, e := range entries {
			if !e.IsDir() || !safeLineage.MatchString(e.Name()) {
				continue
			}
			dir := filepath.Join(g.live, e.Name())
			if g.certificate(dir, host) {
				dirs[i] = dir
				break
			}
		}
	}
	return dirs, dirs[0] != "" && dirs[1] != ""
}
func nginxConfig(c routeConfig, panelPort, mediaPort string, dirs [2]string, local bool) (string, error) {
	if c.validate() != nil || c.Mode != "managed" || !validPort(panelPort) || !validPort(mediaPort) || panelPort == mediaPort {
		return "", errors.New("托管域名或后端端口无效")
	}
	var b strings.Builder
	b.WriteString(managedLabel)
	if local {
		fmt.Fprintf(&b, `server {
    listen 80;
    server_name %s %s;
    location ^~ /.well-known/acme-challenge/ { root %s; }
    location / { return 404; }
}
`, c.Panel, c.Media, webroot)
	}
	for i, host := range []string{c.Panel, c.Media} {
		if dirs[i] == "" {
			continue
		}
		port := []string{panelPort, mediaPort}[i]
		writeTLSHost(&b, host, dirs[i], port)
	}
	return b.String(), nil
}
func writeTLSHost(b *strings.Builder, host, dir, port string) {
	fmt.Fprintf(b, `server {
    listen 443 ssl;
    server_name %s;
    ssl_certificate %s/fullchain.pem;
    ssl_certificate_key %s/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    if ($host != $server_name) { return 421; }
    access_log off;
    client_max_body_size 64m;
    location / {
        proxy_pass http://127.0.0.1:%s;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_buffering off;
        proxy_request_buffering off;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
`, host, dir, dir, port)
}

var namesDirective = regexp.MustCompile(`(?m)\bserver_name\s+([^;]+);`)

func conflict(text string, c routeConfig) bool {
	for _, line := range namesDirective.FindAllStringSubmatch(text, -1) {
		for _, name := range strings.Fields(line[1]) {
			name = strings.ToLower(strings.Trim(name, "'\""))
			if name == c.Panel || name == c.Media {
				return true
			}
		}
	}
	return false
}
func (g *gateway) dependencies(install, needsCertbot bool) error {
	var missing []string
	for _, n := range []string{"nginx", "certbot"} {
		if n == "certbot" && !needsCertbot {
			continue
		}
		if !g.has(n) {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if !install {
		return fmt.Errorf("缺少 %s，请允许安装依赖或先在服务器上安装", strings.Join(missing, "、"))
	}
	if !g.has("nginx") {
		for _, port := range []string{"80", "443"} {
			ln, err := net.Listen("tcp", ":"+port)
			if err != nil {
				return fmt.Errorf("%s 已被其他服务占用，未安装 Nginx。请使用自定义反代", port)
			}
			ln.Close()
		}
	}
	switch {
	case g.has("apt-get"):
		if _, err := g.run("apt-get", "update"); err != nil {
			return err
		}
		_, err := g.run("apt-get", append([]string{"install", "-y", "--no-remove", "--no-install-recommends"}, missing...)...)
		return err
	case g.has("dnf"):
		_, err := g.run("dnf", append([]string{"install", "-y"}, missing...)...)
		return err
	}
	return errors.New("未检测到 apt-get 或 dnf，请手动安装 Nginx 和 Certbot")
}

func certbotArgs(args ...string) []string {
	return append(args, "--non-interactive", "--config-dir", certRoot, "--work-dir", gatewayRoot+"/work", "--logs-dir", gatewayRoot+"/logs")
}

func (g *gateway) handle(req gatewayRequest) (msg string, err error) {
	c := req.Config
	if c.validate() != nil || c.Mode != "managed" {
		return "", errors.New("托管域名无效")
	}
	switch req.Action {
	case "add-node", "drop-node", "restore-node":
		if !c.allowsNode(req.NodeHost) {
			return "", errors.New("无效的节点域名")
		}
		if req.Action == "add-node" {
			if req.progress != nil {
				req.progress("正在检查 DNS 解析")
			}
			check := c
			check.Media = req.NodeHost
			if err := checkDNS(check, req.IP); err != nil {
				return "", err
			}
		}
		return "", g.nodeSite(req)
	}
	if req.Action == "remove" {
		return "", g.remove(&c)
	}
	if req.Action != "prepare" && req.Action != "check" {
		return "", errors.New("无效的托管动作")
	}
	if err = checkDNS(c, req.IP); err != nil {
		return "", err
	}
	return g.configure(c, req.Action == "prepare", req.Install)
}
func (g *gateway) configure(c routeConfig, apply, install bool) (msg string, err error) {
	panel, media := os.Getenv("PANEL_PORT"), os.Getenv("PROXY_PORT")
	challenge, err := nginxConfig(c, panel, media, [2]string{}, true)
	if err != nil {
		return "", err
	}
	owner, _, err := g.owned()
	if err != nil {
		return "", err
	}
	if owner != nil && owner.Config != c {
		return "", errors.New("存在其他托管配置，请先用脚本检查并清理本项目的旧入口")
	}
	if owner != nil && len(owner.Nodes) > 0 {
		return "", errors.New("当前托管入口已有独立子域名，请从节点管理中修改")
	}
	dirs, reuse := g.findPair(c)
	if err = g.dependencies(apply && install, !reuse); err != nil {
		return "", err
	}
	dump, err := g.run("nginx", "-T")
	if err != nil {
		return "", err
	}
	if owner == nil && conflict(dump, c) {
		return "", errors.New("Nginx 已配置同名站点，请使用自定义反代")
	}
	if owner == nil && g.conf == nginxFile && strings.Contains(dump, "/etc/nginx/sites-enabled/*") {
		g.conf = nginxSitesFile
		if _, _, err = g.owned(); err != nil {
			return "", err
		}
	}
	if !strings.Contains(dump, "conf.d/") && g.conf != nginxSitesFile {
		return "", errors.New("Nginx 未包含 conf.d 配置，请使用自定义反代")
	}
	if g.conf == nginxFile || g.conf == nginxSitesFile {
		for _, port := range []string{"80", "443"} {
			if port == "80" && reuse {
				continue
			}
			if regexp.MustCompile("(?m)^\\s*listen\\s+(?:0[.]0[.]0[.]0:)?" + port + "(?:[ ;]|$)").MatchString(dump) {
				continue
			}
			ln, e := net.Listen("tcp4", "0.0.0.0:"+port)
			if e != nil {
				return "", fmt.Errorf("TCP %s 已被其他服务占用，请检查端口或使用自定义反代", port)
			}
			ln.Close()
		}
	}
	msg = "DNS、Nginx 和 Certbot 检查通过。签发和续期需保持 TCP 80 可达"
	if reuse {
		msg = "可复用本机 Certbot 证书，请保留原续期任务"
	}
	if !apply {
		return msg, nil
	}
	if _, e := g.run("systemctl", "is-active", "--quiet", "nginx"); e != nil {
		if _, err = g.run("systemctl", "enable", "--now", "nginx"); err != nil {
			return "", errors.New("无法启动 Nginx，请检查 80 / 443 端口占用")
		}
	}
	if err = os.MkdirAll(filepath.Dir(g.state), 0755); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, g.remove(&c))
		}
	}()
	if !reuse {
		if err = os.MkdirAll(webroot, 0755); err != nil {
			return "", err
		}
		if !g.certificate(lineage, c.Panel) || !g.certificate(lineage, c.Media) {
			if err = g.write(c, challenge, true); err != nil {
				return "", err
			}
			if err = g.reload(true); err != nil {
				return "", err
			}
			args := certbotArgs("certonly", "--webroot", "-w", webroot, "--cert-name", "emby-panel-lite", "--agree-tos", "--register-unsafely-without-email", "--renew-with-new-domains", "-d", c.Panel, "-d", c.Media)
			if _, err = g.run("certbot", args...); err != nil {
				return "", errors.New("证书签发失败，请检查 TCP 80、DNS、CAA 与 Certbot 日志")
			}
			if !g.certificate(lineage, c.Panel) || !g.certificate(lineage, c.Media) {
				return "", errors.New("新证书未通过两个域名的信任校验")
			}
		}
		dirs = [2]string{lineage, lineage}
	}
	conf, err := nginxConfig(c, panel, media, dirs, !reuse)
	if err != nil {
		return "", err
	}
	if err = g.write(c, conf, !reuse); err != nil {
		return "", err
	}
	if err = g.reload(true); err != nil {
		return "", err
	}
	return msg, nil
}
func (g *gateway) renew() error {
	owner, body, err := g.owned()
	if err != nil || owner == nil {
		return err
	}
	var renewErr error
	var names []string
	if owner.Local {
		names = append(names, "emby-panel-lite")
	}
	for _, host := range owner.Nodes {
		if !owner.Config.allowsNode(host) {
			return errors.New("节点域名配置异常")
		}
		names = append(names, nodeCertName(host))
	}
	for _, name := range names {
		if _, e := g.run("certbot", certbotArgs("renew", "--cert-name", name, "--quiet", "--no-random-sleep-on-renew")...); e != nil {
			renewErr = errors.Join(renewErr, fmt.Errorf("%s: %w", name, e))
		}
	}
	hash := chainHash(body)
	if hash == "" {
		return errors.New("读取域名证书失败")
	}
	if owner.CertHash == hash {
		return renewErr
	}
	files := certFiles.FindAllSubmatch(body, -1)
	hosts := append([]string{owner.Config.Panel, owner.Config.Media}, owner.Nodes...)
	if len(files) != len(hosts) {
		return errors.New("托管站点证书配置异常")
	}
	for i, host := range hosts {
		if !g.certificate(filepath.Dir(string(files[i][1])), host) {
			return errors.New("续期证书或私钥校验失败，Nginx 继续使用原有证书")
		}
	}
	if err = g.reload(true); err != nil {
		return err
	}
	owner.CertHash = hash
	raw, err := json.Marshal(owner)
	if err != nil {
		return err
	}
	return errors.Join(renewErr, writePrivate(g.state, raw))
}
