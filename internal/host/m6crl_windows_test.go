//go:build windows && amd64 && m1real && m6real

package host

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const m6CRLHost = "c.pki.goog"

func m6HTTPSFailure(code uintptr) string {
	switch code {
	case 12057: // ERROR_INTERNET_SEC_CERT_REV_FAILED
		return "证书吊销检查失败，无法确认吊销状态"
	case 12170: // ERROR_INTERNET_SEC_CERT_REVOKED
		return "证书已吊销"
	default:
		return "WinINet HTTPS 未返回 204"
	}
}

// Distribution points come from the peer. Never follow arbitrary hosts,
// credentials, ports or redirects, even in the disposable VM.
func m6AllowedCRL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && u.Host == m6CRLHost && u.User == nil &&
		u.Path != "" && u.RawQuery == "" && u.Fragment == ""
}

func m6CRLResult(system, direct uint32) string {
	switch {
	case system == http.StatusOK:
		return "系统路径可达"
	case direct == http.StatusOK:
		return "代理 TLS 可用，系统路径未取得 CRL，直连可达"
	default:
		return "代理 TLS 可用，系统路径和直连均未取得 CRL"
	}
}

// Obtain the chain via the actual mixed listener using normal Go TLS
// verification. This is independent evidence, never a WinINet success.
func m6CheckCRL(t *testing.T, port uint16) {
	t.Helper()
	proxy := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}
	client := http.Client{
		Transport:     &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true},
		Timeout:       12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://cp.cloudflare.com/generate_204", nil)
	if err != nil {
		t.Error("M6 CRL FAIL request")
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Error("M6 CRL FAIL proxy TLS request")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.TLS == nil || len(resp.TLS.VerifiedChains) == 0 {
		t.Errorf("M6 CRL FAIL proxy TLS status %d", resp.StatusCode)
		return
	}
	chain := resp.TLS.VerifiedChains[0]
	t.Logf("M6 proxy TLS 204 chain=%d", len(chain))
	for i, cert := range chain[:len(chain)-1] {
		t.Logf("M6 chain[%d] CRL=%d OCSP=%d", i, len(cert.CRLDistributionPoints), len(cert.OCSPServer))
		for _, raw := range cert.CRLDistributionPoints {
			if !m6AllowedCRL(raw) {
				t.Log("M6 CRL outside fixture, not requested")
				continue
			}
			status, code := m6SystemRequest(raw, m6Preconfig)
			direct, directCode := m6SystemRequest(raw, m6Direct)
			t.Logf("M6 CRL[%d] system=%d/%d direct=%d/%d %s", i, status, code, direct, directCode, m6CRLResult(status, direct))
		}
	}
}

// Offline. No VM guard or network access is required.
func TestM6ProxyDiagnostics(t *testing.T) {
	if !strings.Contains(m6HTTPSFailure(12057), "吊销检查失败") ||
		!strings.Contains(m6HTTPSFailure(12170), "已吊销") ||
		strings.Contains(m6HTTPSFailure(12029), "吊销") {
		t.Fatal("WinINet revocation errors must remain distinct")
	}
	if !strings.Contains(m6CRLResult(502, 200), "直连可达") ||
		!strings.Contains(m6CRLResult(0, 0), "均未取得") ||
		!strings.Contains(m6CRLResult(200, 200), "系统路径可达") {
		t.Fatal("CRL transport classification")
	}
	const rule = "  - DOMAIN,c.pki.goog,DIRECT\n"
	if strings.Replace(m6ProxyInput, rule, "", 1) != m6Input || !strings.Contains(m6ProxyInput, rule+"  - MATCH,REJECT") ||
		strings.Contains(m6Input, m6CRLHost) || !m6AllowedCRL("http://c.pki.goog/example.crl") {
		t.Fatal("only the proxy fixture should route this exact distribution host")
	}
	for _, raw := range []string{
		"http://c.pki.goog.invalid/a", "http://127.0.0.1/a", "http://c.pki.goog:8080/a",
		"http://example.invalid@c.pki.goog/a", "http://c.pki.goog/a?x=1", "file:///a",
	} {
		if m6AllowedCRL(raw) {
			t.Fatal("unexpected CRL destination allowed")
		}
	}
}
