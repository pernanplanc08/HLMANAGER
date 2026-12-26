package cluster

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// NormalizeFingerprint cleans colons/spaces and lowercases a SHA-256 fingerprint for comparison.
func NormalizeFingerprint(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, ":", "")
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

// CertFingerprintSHA256 returns the lowercase 64-char SHA-256 hex digest of a DER certificate.
func CertFingerprintSHA256(certDER []byte) string {
	sum := sha256.Sum256(certDER)
	return hex.EncodeToString(sum[:])
}

// DetectLocalIPs returns non-loopback IPv4 addresses on this machine,
// prioritizing Tailscale (100.64.0.0/10) first for convenient remote URL display.
func DetectLocalIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var tailscaleIPs, otherIPs []string
	seen := make(map[string]bool)
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			s := ip4.String()
			if seen[s] {
				continue
			}
			seen[s] = true
			if cgnat != nil && cgnat.Contains(ip4) {
				tailscaleIPs = append(tailscaleIPs, s)
			} else {
				otherIPs = append(otherIPs, s)
			}
		}
	}
	sort.Strings(tailscaleIPs)
	sort.Strings(otherIPs)
	return append(tailscaleIPs, otherIPs...)
}

// EnsureSelfSignedCert loads an existing valid ECDSA P-256 certificate from appDir or generates a new one.
// Returns certPath, keyPath, SHA-256 hex fingerprint, and parsed tls.Certificate.
func EnsureSelfSignedCert(appDir string) (string, string, string, tls.Certificate, error) {
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return "", "", "", tls.Certificate{}, err
	}
	certPath := filepath.Join(appDir, "cluster-cert.pem")
	keyPath := filepath.Join(appDir, "cluster-key.pem")

	if pair, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil && len(pair.Certificate) > 0 {
		if leaf, perr := x509.ParseCertificate(pair.Certificate[0]); perr == nil {
			if time.Until(leaf.NotAfter) > 30*24*time.Hour {
				fp := CertFingerprintSHA256(pair.Certificate[0])
				return certPath, keyPath, fp, pair, nil
			}
		}
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", tls.Certificate{}, fmt.Errorf("gagal generate kunci TLS: %w", err)
	}

	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return "", "", "", tls.Certificate{}, err
	}

	host, _ := os.Hostname()
	dnsNames := []string{"localhost"}
	if host != "" && host != "localhost" {
		dnsNames = append(dnsNames, host)
	}
	ips := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	for _, s := range DetectLocalIPs() {
		if ip := net.ParseIP(s); ip != nil {
			ips = append(ips, ip)
		}
	}

	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{"HLMANAGER Local Cluster"},
			CommonName:   "HLMANAGER Hub",
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(5 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           ips,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", "", tls.Certificate{}, fmt.Errorf("gagal membuat sertifikat TLS: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return "", "", "", tls.Certificate{}, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return "", "", "", tls.Certificate{}, err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return "", "", "", tls.Certificate{}, err
	}

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return "", "", "", tls.Certificate{}, err
	}
	return certPath, keyPath, CertFingerprintSHA256(der), pair, nil
}

// NewWorkerHTTPClient returns an HTTP client configured for Worker -> Hub communication.
// When pinnedSHA256 is non-empty, TLS connections strictly verify the server leaf certificate SHA-256
// fingerprint (preventing MITM even with self-signed certificates).
func NewWorkerHTTPClient(pinnedSHA256 string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	pin := NormalizeFingerprint(pinnedSHA256)
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, // Self-signed Hub cert; verified via VerifyPeerCertificate when pinned + HMAC auth
			VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				if len(rawCerts) == 0 {
					return fmt.Errorf("server tidak mengirim sertifikat TLS")
				}
				if pin == "" {
					return nil
				}
				got := CertFingerprintSHA256(rawCerts[0])
				if len(got) != len(pin) || subtle.ConstantTimeCompare([]byte(got), []byte(pin)) != 1 {
					return fmt.Errorf("fingerprint TLS Hub tidak cocok (diharapkan %s..., diterima %s...)", shortFP(pin), shortFP(got))
				}
				return nil
			},
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

func shortFP(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}
