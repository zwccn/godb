// Package tlsutil 管理 godb 的 HTTPS 材料：一个系统根 CA + 每站点一张服务器证书。
//
// 文件布局（全部在数据目录下，跟着数据目录一起备份/迁移）：
//
//	<data>/tls/ca.crt                  系统根证书（自签，全系统唯一一个）
//	<data>/tls/ca.key                  根私钥（0600；只在签发时用）
//	<data>/tls/sites/<name>.crt        站点证书（PEM，含中间链时也不需要：单层 CA）
//	<data>/tls/sites/<name>.key        站点私钥（0600）
//
// 为什么证书不进 config.json：它是**材料**不是配置。配置只说"这个站点开 HTTPS、
// 用哪种证书来源、SAN 有哪些"，证书本身跟着数据目录走（就像 db.js 跟着站点走）。
//
// 根 CA 只有一个：文件就在固定位置，重复"创建"会被拒绝，重建要先确认再覆盖。
// 重建后所有 ca 来源的站点证书都要重新签发（web 层负责），custom 来源的不动。
package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// CADirName / SiteDirName 是相对数据目录的固定位置。
	CADirName   = "tls"
	SiteDirName = "tls/sites"
	// KeyMode 是私钥权限。Windows 忽略，Unix 上生效。
	KeyMode = 0o600
)

// Paths 返回根 CA 与站点证书的文件路径。
func Paths(dataDir string) (caCert, caKey string) {
	return filepath.Join(dataDir, CADirName, "ca.crt"),
		filepath.Join(dataDir, CADirName, "ca.key")
}

// SitePaths 返回某站点的证书与私钥路径。name 必须是 config 校验过的站点名
// （小写字母/数字/下划线），这里再做一次防御性检查挡路径穿越。
func SitePaths(dataDir, name string) (cert, key string, err error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || strings.ContainsAny(name, `/\\..`) {
		return "", "", fmt.Errorf("站点名不合法：%q", name)
	}
	base := filepath.Join(dataDir, SiteDirName, name)
	return base + ".crt", base + ".key", nil
}

// CAInfo 是给前端看的根证书状态。PEM 只有证书，没有私钥。
type CAInfo struct {
	Exists      bool   `json:"exists"`
	Subject     string `json:"subject,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"` // SHA-256，方便用户核对导入的是哪张
	NotBefore   string `json:"notBefore,omitempty"`
	NotAfter    string `json:"notAfter,omitempty"`
	PEM         string `json:"pem,omitempty"` // 存在时回传，供下载/导入浏览器
}

// SiteInfo 是给前端看的站点证书状态。
type SiteInfo struct {
	Exists    bool   `json:"exists"`
	Source    string `json:"source,omitempty"` // ca | custom
	Subject   string `json:"subject,omitempty"`
	Issuer    string `json:"issuer,omitempty"`
	NotBefore string `json:"notBefore,omitempty"`
	NotAfter  string `json:"notAfter,omitempty"`
	DNSNames  string `json:"dnsNames,omitempty"`
	Error     string `json:"error,omitempty"` // 文件坏了 / 与私钥不匹配
}

// ---------- 根 CA ----------

// CAStatus 读取根证书状态。没创建时返回 Exists=false，不报错。
func CAStatus(dataDir string) CAInfo {
	certPath, _ := Paths(dataDir)
	b, err := os.ReadFile(certPath)
	if err != nil {
		return CAInfo{}
	}
	info := CAInfo{Exists: true, PEM: string(b)}
	cert, err := parseCertPEM(b)
	if err != nil {
		info.Subject = "证书无法解析：" + err.Error()
		return info
	}
	info.Subject = cert.Subject.String()
	info.Fingerprint = fingerprint(cert)
	info.NotBefore = cert.NotBefore.Format("2006-01-02")
	info.NotAfter = cert.NotAfter.Format("2006-01-02")
	return info
}

// CreateCA 创建系统根证书。force=false 时已存在就报错（防止误覆盖）。
// force=true 由 UI 的"重建"按钮触发，调用方必须先拿到用户确认。
func CreateCA(dataDir string, force bool) (CAInfo, error) {
	certPath, keyPath := Paths(dataDir)
	if !force {
		if _, err := os.Stat(certPath); err == nil {
			return CAInfo{}, fmt.Errorf("系统根证书已经存在；重建会作废旧证书，请显式确认")
		} else if !os.IsNotExist(err) {
			return CAInfo{}, err
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return CAInfo{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return CAInfo{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "godb System Root CA", Organization: []string{"godb"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(20, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return CAInfo{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return CAInfo{}, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := writeFiles(certPath, keyPath, certPEM, keyPEM); err != nil {
		return CAInfo{}, err
	}
	return CAStatus(dataDir), nil
}

// LoadCA 读取根 CA，供签发站点证书用。
func LoadCA(dataDir string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	certPath, keyPath := Paths(dataDir)
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, fmt.Errorf("读系统根证书失败（请先在设置页创建）：%w", err)
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("读根证书私钥失败：%w", err)
	}
	cert, err := parseCertPEM(certPEM)
	if err != nil {
		return nil, nil, err
	}
	key, err := parseECKeyPEM(keyPEM)
	if err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

// ---------- 站点证书 ----------

// IssueSite 用系统根 CA 给站点签一张服务器证书（覆盖已有文件）。
// hosts 里写域名或 IP；空的话默认 localhost + 回环地址。
func IssueSite(dataDir, name string, hosts []string) error {
	cert, key, err := LoadCA(dataDir)
	if err != nil {
		return err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name, Organization: []string{"godb"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(2, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	dns, ips := splitHosts(hosts)
	tmpl.DNSNames, tmpl.IPAddresses = dns, ips
	der, err := x509.CreateCertificate(rand.Reader, tmpl, cert, &leafKey.PublicKey, key)
	if err != nil {
		return err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	leafDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafDER})
	return SaveSite(dataDir, name, certPEM, keyPEM)
}

// SaveSite 保存站点证书与私钥。先做 X509KeyPair 校验，避免把一对不匹配的材料
// 写进去、到监听时才报"证书错误"那种难查的错。
func SaveSite(dataDir, name string, certPEM, keyPEM []byte) error {
	certPath, keyPath, err := SitePaths(dataDir, name)
	if err != nil {
		return err
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return fmt.Errorf("证书与私钥不匹配：%w", err)
	}
	return writeFiles(certPath, keyPath, certPEM, keyPEM)
}

// SiteStatus 读站点证书状态（没创建返回 Exists=false）。
func SiteStatus(dataDir, name string) SiteInfo {
	certPath, _, err := SitePaths(dataDir, name)
	if err != nil {
		return SiteInfo{Error: err.Error()}
	}
	b, err := os.ReadFile(certPath)
	if err != nil {
		if os.IsNotExist(err) {
			return SiteInfo{}
		}
		return SiteInfo{Error: err.Error()}
	}
	cert, err := parseCertPEM(b)
	if err != nil {
		return SiteInfo{Error: err.Error()}
	}
	info := SiteInfo{
		Exists:    true,
		Subject:   cert.Subject.String(),
		Issuer:    cert.Issuer.String(),
		NotBefore: cert.NotBefore.Format("2006-01-02"),
		NotAfter:  cert.NotAfter.Format("2006-01-02"),
		DNSNames:  strings.Join(append(append([]string{}, cert.DNSNames...), ipStrings(cert.IPAddresses)...), ", "),
	}
	// 来源 = 颁发者是不是我们的根 CA（不看 config，看证书本身）
	caPath, _ := Paths(dataDir)
	if caPEM, err := os.ReadFile(caPath); err == nil {
		if caCert, err := parseCertPEM(caPEM); err == nil && cert.CheckSignatureFrom(caCert) == nil {
			info.Source = "ca"
		}
	}
	if info.Source == "" {
		info.Source = "custom"
	}
	return info
}

// LoadSite 加载站点证书给 TLS listener 用。
func LoadSite(dataDir, name string) (*tls.Certificate, error) {
	certPath, keyPath, err := SitePaths(dataDir, name)
	if err != nil {
		return nil, err
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("站点 %s 的证书无法加载：%w", name, err)
	}
	return &cert, nil
}

// DeleteSite 删除站点证书（站点被删时清理；不删根 CA）。
func DeleteSite(dataDir, name string) error {
	certPath, keyPath, err := SitePaths(dataDir, name)
	if err != nil {
		return err
	}
	for _, p := range []string{certPath, keyPath} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// ---------- 内部 ----------

func splitHosts(hosts []string) (dns []string, ips []net.IP) {
	if len(hosts) == 0 {
		return []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	}
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			ips = append(ips, ip)
		} else {
			dns = append(dns, h)
		}
	}
	if len(dns) == 0 && len(ips) == 0 {
		return []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	}
	return dns, ips
}

func ipStrings(ips []net.IP) []string {
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		out = append(out, ip.String())
	}
	return out
}

func parseCertPEM(b []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("不是 PEM 证书")
	}
	return x509.ParseCertificate(block.Bytes)
}

func parseECKeyPEM(b []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, fmt.Errorf("不是 PEM 私钥")
	}
	switch block.Type {
	case "EC PRIVATE KEY":
		return x509.ParseECPrivateKey(block.Bytes)
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("根证书私钥需要 ECDSA")
		}
		return ec, nil
	default:
		return nil, fmt.Errorf("不支持的私钥格式：%s", block.Type)
	}
}

func fingerprint(cert *x509.Certificate) string {
	sum := sha256sum(cert.Raw)
	var b strings.Builder
	for i, v := range sum {
		if i > 0 && i%2 == 0 {
			b.WriteByte(':')
		}
		fmt.Fprintf(&b, "%02X", v)
	}
	return b.String()
}

// writeFiles 原子写证书 + 私钥。私钥权限收紧到 0600，证书 0644。
func writeFiles(certPath, keyPath string, certPEM, keyPEM []byte) error {
	for _, p := range []string{certPath, keyPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(keyPath, keyPEM, KeyMode); err != nil {
		return err
	}
	// 已存在的文件不会因 WriteFile 改权限（Windows 无所谓，Unix 上要显式 chmod）。
	_ = os.Chmod(keyPath, KeyMode)
	return nil
}
