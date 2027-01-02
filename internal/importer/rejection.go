package importer

import (
	"regexp"
	"strings"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

// Rejection is display-only. Never include aliases, authorities, raw keys,
// query values, or the text of a decoder error in an import diagnostic.
type Rejection struct {
	Index     int    `json:"index"`
	Protocol  string `json:"protocol"`
	Transport string `json:"transport"`
	Field     string `json:"field"`
	Reason    string `json:"reason"`
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9+-]{0,23}$`)

func displayType(s string) string {
	if identifier.MatchString(s) {
		return s
	}
	return "未知"
}

func rejection(n catalog.Node, index int, e catalog.Issue) Rejection {
	protocol := displayType(n.Protocol)
	if protocol == "shadowsocks" && strings.HasPrefix(n.Method, "2022-") {
		protocol = "shadowsocks-2022"
	}
	r := Rejection{Index: index, Protocol: protocol, Transport: displayType(n.Transport), Field: e.Field, Reason: e.Hint}
	switch e.Field {
	case "insecure", "skip-cert-verify", "allowInsecure":
		r.Reason = "禁止跳过证书校验。"
	case "protocol", "type":
		r.Reason = "内核不支持该协议或类型。"
	case "transport", "network":
		r.Reason = "内核不支持该传输组合，或传输选项不匹配。"
	case "method", "cipher":
		r.Reason = "不支持该加密方法。"
	case "password":
		if protocol == "shadowsocks-2022" {
			r.Reason = "密钥须为匹配加密方法长度的 Base64 数据。"
		}
	case "up", "down":
		r.Reason = "需要有效的整数带宽（Mbps）。"
	case "auth":
		r.Reason = "缺少认证信息或格式无效。"
	case "private-key", "public-key", "pre-shared-key":
		if protocol == "wireguard" {
			r.Reason = "WireGuard 密钥须为 32 字节的 Base64 数据。"
		}
	case "alpn":
		r.Reason = "ALPN 与传输方式不兼容或包含不支持的值。"
	case "mode":
		r.Reason = "该传输方式不支持此模式。"
	case "uuid":
		r.Reason = "缺少有效的 UUID。"
	case "tls", "security":
		r.Reason = "TLS 安全设置与协议要求不符。"
	case "server":
		r.Reason = "服务器地址无效或不允许使用。"
	case "port":
		r.Reason = "需要一个 1 至 65535 的端口。"
	case "unknown":
		r.Reason = "包含未识别的扩展字段，无法无损导入。"
	}
	return r
}
