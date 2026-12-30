// Package netsafe 判断地址是否属于公网，供 Webhook 和延迟监测防止访问内网。
package netsafe

import "net/netip"

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),   // 运营商级 NAT，也被 Tailscale 使用
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF 协议分配
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1 文档
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 中继 anycast
	netip.MustParsePrefix("198.18.0.0/15"),   // 基准测试
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2 文档
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3 文档
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 可映射到内网 IPv4
	netip.MustParsePrefix("64:ff9b:1::/48"),  // 本地 NAT64，同样可映射到内网
	netip.MustParsePrefix("2002::/16"),       // 6to4，可封装内网 IPv4
	netip.MustParsePrefix("2001::/32"),       // Teredo，可隧道到内网
	netip.MustParsePrefix("2001:db8::/32"),   // 文档
	netip.MustParsePrefix("::/96"),           // 已废弃的 IPv4-compatible，含 ::127.0.0.1
	netip.MustParsePrefix("::ffff:0:0:0/96"), // 已废弃的 IPv4-translated（::ffff:0:a.b.c.d）
	netip.MustParsePrefix("fec0::/10"),       // 已废弃的站点本地
}

func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
