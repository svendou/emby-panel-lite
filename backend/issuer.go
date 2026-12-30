package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/acme"
)

// Write one key + chain bundle so a crash cannot leave a mismatched pair.
func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func generateKey() (*ecdsa.PrivateKey, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), nil
}

func accountKey(path string) (*ecdsa.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key, b, err := generateKey()
		if err != nil {
			return nil, err
		}
		return key, writePrivate(path, b)
	}
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("ACME 账号密钥损坏")
	}
	return x509.ParseECPrivateKey(block.Bytes)
}

func requestIPCert(ctx context.Context, dir, host string) ([]byte, error) {
	key, err := accountKey(filepath.Join(dir, "account.pem"))
	if err != nil {
		return nil, fmt.Errorf("读取 ACME 账号失败: %w", err)
	}
	client := &acme.Client{Key: key, DirectoryURL: acme.LetsEncryptURL, UserAgent: "Emby-Panel-Lite/" + version}
	return orderIPCert(ctx, client, host, ":80")
}

func orderIPCert(ctx context.Context, c *acme.Client, host, bind string) ([]byte, error) {
	// Reserve the challenge port before placing an order. Never stop another service.
	ln, err := net.Listen("tcp4", bind)
	if err != nil {
		return nil, fmt.Errorf("无法监听 TCP 80，请检查端口占用和服务权限: %w", err)
	}
	defer ln.Close()
	_, err = c.Register(ctx, &acme.Account{}, acme.AcceptTOS)
	if err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, fmt.Errorf("连接证书机构或注册账号失败: %w", err)
	}
	order, err := c.AuthorizeOrder(ctx, acme.IPIDs(host), acme.WithOrderIssuanceProfile("shortlived"))
	if err != nil {
		return nil, fmt.Errorf("申请 IP 证书失败: %w", err)
	}
	if len(order.AuthzURLs) != 1 {
		return nil, errors.New("证书机构返回了意外的授权数量")
	}
	auth, err := c.GetAuthorization(ctx, order.AuthzURLs[0])
	if err != nil {
		return nil, err
	}
	if auth.Identifier.Type != "ip" || auth.Identifier.Value != host {
		return nil, errors.New("授权 IP 与申请地址不一致")
	}
	if auth.Status != acme.StatusValid {
		var challenge *acme.Challenge
		for _, ch := range auth.Challenges {
			if ch.Type == "http-01" {
				challenge = ch
				break
			}
		}
		if challenge == nil {
			return nil, errors.New("证书机构未提供 HTTP-01 验证")
		}
		value, err := c.HTTP01ChallengeResponse(challenge.Token)
		if err != nil {
			return nil, err
		}
		path := c.HTTP01ChallengePath(challenge.Token)
		srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != path || strings.TrimSuffix(r.Host, ":80") != host {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "text/plain")
				fmt.Fprint(w, value)
			})}
		go srv.Serve(ln)
		defer srv.Close()
		if _, err = c.Accept(ctx, challenge); err != nil {
			return nil, err
		}
		if _, err = c.WaitAuthorization(ctx, order.AuthzURLs[0]); err != nil {
			return nil, fmt.Errorf("IP 验证失败，请检查公网 IP、TCP 80 入站和端口转发: %w", err)
		}
	}
	ready, err := c.WaitOrder(ctx, order.URI)
	if err != nil {
		return nil, err
	}
	key, keyBytes, err := generateKey()
	if err != nil {
		return nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{IPAddresses: []net.IP{net.ParseIP(host)}}, key)
	if err != nil {
		return nil, err
	}
	chain, _, err := c.CreateCertFromOrder(ctx, ready, csr, true)
	if err != nil {
		return nil, fmt.Errorf("签发 IP 证书失败: %w", err)
	}
	var bundle []byte
	for _, der := range chain {
		bundle = append(bundle, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	return append(bundle, keyBytes...), nil
}

func readPair(bundle []byte, host string) (*tls.Certificate, error) {
	pair, err := tls.X509KeyPair(bundle, bundle)
	if err != nil {
		return nil, err
	}
	pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	if err = pair.Leaf.VerifyHostname(host); err != nil {
		return nil, err
	}
	return &pair, nil
}

func verifyNewPair(bundle []byte, host string, roots *x509.CertPool) (*tls.Certificate, error) {
	pair, err := readPair(bundle, host)
	if err != nil {
		return nil, err
	}
	if err := verifyChain(pair, host, roots); err != nil {
		return nil, err
	}
	if time.Until(pair.Leaf.NotAfter) <= renewBefore {
		return nil, errors.New("证书剩余有效期过短")
	}
	return pair, nil
}

func verifyChain(pair *tls.Certificate, host string, roots *x509.CertPool) error {
	issuers := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return err
		}
		issuers.AddCert(cert)
	}
	_, err := pair.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: issuers})
	if err != nil {
		return fmt.Errorf("签发的证书不受信任: %w", err)
	}
	return nil
}
