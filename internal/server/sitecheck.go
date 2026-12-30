package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"nodewatch/internal/netsafe"
	"nodewatch/internal/store"
)

const (
	siteTimeout      = 10 * time.Second
	maxSiteRedirects = 5
)

var (
	errPrivateSite  = errors.New("目标是内网地址，如确有需要请用 -allow-private-site 启动面板")
	errSiteRedirect = errors.New("重定向次数过多")
)

// certError 是证书校验失败的原因。
type certError struct{ reason string }

func (e certError) Error() string { return e.reason }

// siteChecker 从面板发起检测。不交给 agent 做，是为了不让面板多一种指挥节点的能力。
type siteChecker struct {
	private bool           // 允许内网和本机地址
	roots   *x509.CertPool // nil 表示使用系统根证书
}

func checkSiteURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || len(raw) > 2000 {
		return nil, errors.New("地址应以 http:// 或 https:// 开头")
	}
	if u.User != nil {
		return nil, errors.New("地址不能包含账号密码")
	}
	u.Fragment = ""
	return u, nil
}

// check 请求一次并返回结果。只读取响应头，不下载正文。
func (c siteChecker) check(ctx context.Context, site store.Site) store.Site {
	var out store.Site
	ctx, cancel := context.WithTimeout(ctx, siteTimeout)
	defer cancel()

	dialer := &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		// 在真正建立连接时检查，DNS 重绑定和重定向都无法绕过
		if ap, err := netip.ParseAddrPort(address); err != nil || (!c.private && !netsafe.Public(ap.Addr())) {
			return errPrivateSite
		}
		return nil
	}}
	dialTLS := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		raw, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		conn := tls.Client(raw, &tls.Config{
			ServerName: host,
			// 校验并没有跳过，而是由 VerifyConnection 完成：这样证书无效时也能读到它的到期时间。
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if out.CertExpiresAt == 0 { // 有重定向时以第一个证书为准
					out.CertExpiresAt = cs.PeerCertificates[0].NotAfter.Unix()
				}
				return c.verify(cs.PeerCertificates, host)
			},
		})
		if err := conn.HandshakeContext(ctx); err != nil {
			raw.Close()
			return nil, err
		}
		return conn, nil
	}
	client := &http.Client{
		Transport: &http.Transport{DialContext: dialer.DialContext, DialTLSContext: dialTLS, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if site.ExpectStatus >= 300 && site.ExpectStatus < 400 {
				return http.ErrUseLastResponse // 期望的就是跳转本身
			}
			if len(via) > maxSiteRedirects {
				return errSiteRedirect
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, site.URL, nil)
	if err != nil {
		out.Error = "地址格式不正确"
		return out
	}
	req.Header.Set("User-Agent", "NodeWatch")
	start := time.Now()
	res, err := client.Do(req)
	out.MS = float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		out.Error = siteErrorText(err)
		return out
	}
	res.Body.Close()
	out.Status = res.StatusCode
	if site.ExpectStatus != 0 {
		out.OK = res.StatusCode == site.ExpectStatus
	} else {
		out.OK = res.StatusCode >= 200 && res.StatusCode < 300
	}
	if !out.OK {
		out.Error = fmt.Sprintf("返回 HTTP %d", res.StatusCode)
	}
	return out
}

func (c siteChecker) verify(chain []*x509.Certificate, host string) error {
	leaf, now := chain[0], time.Now()
	// 先判断常见原因：系统自带的校验器在各平台给出的错误并不一致
	switch {
	case now.After(leaf.NotAfter):
		return certError{"证书已过期"}
	case now.Before(leaf.NotBefore):
		return certError{"证书尚未生效"}
	case leaf.VerifyHostname(host) != nil:
		return certError{"证书与域名不符"}
	}
	opts := x509.VerifyOptions{DNSName: host, Roots: c.roots, Intermediates: x509.NewCertPool()}
	for _, cert := range chain[1:] {
		opts.Intermediates.AddCert(cert)
	}
	if _, err := leaf.Verify(opts); err != nil {
		return certError{"证书不受信任，可能是自签名或缺少中间证书"}
	}
	return nil
}

// siteErrorText 给出固定的说明，不带原始错误：里面可能有完整地址和参数。
func siteErrorText(err error) string {
	var cert certError
	var dns *net.DNSError
	var timeout net.Error
	switch {
	case errors.As(err, &cert):
		return cert.reason
	case errors.Is(err, errPrivateSite):
		return errPrivateSite.Error()
	case errors.Is(err, errSiteRedirect):
		return errSiteRedirect.Error()
	case errors.As(err, &dns) && !dns.IsTimeout:
		return "域名解析失败"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "连接超时"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "连接被拒绝"
	}
	return "连接失败"
}
