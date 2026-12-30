// Package geoip 用本地 IP 库查询国家/地区。查询过程不联网，不会泄露节点 IP。
package geoip

import (
	"errors"
	"io/fs"
	"log/slog"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang"

	"nodewatch/internal/netsafe"
)

const (
	recheckEvery = time.Minute
	maxFileSize  = 200 << 20
)

var code = regexp.MustCompile(`^[A-Z]{2}$`)

// DB 是 MMDB 格式的国家库。文件可以不存在，出现或更新后会自动载入。
type DB struct {
	path    string
	now     func() time.Time
	mu      sync.Mutex
	checked time.Time
	modTime time.Time
	size    int64
	reader  *maxminddb.Reader
	source  string
}

func New(path string) *DB { return &DB{path: path, now: time.Now} }

// Country 返回两位代码和数据来源；内网地址、查不到或没有库时返回空。
func (d *DB) Country(ip string) (region, source string) {
	if d == nil {
		return "", ""
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil || !netsafe.Public(addr) {
		return "", ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reload()
	if d.reader == nil {
		return "", ""
	}
	if region = lookup(d.reader, addr); region == "" {
		return "", ""
	}
	return region, d.source
}

func (d *DB) reload() {
	now := d.now()
	if !d.checked.IsZero() && now.Sub(d.checked) < recheckEvery {
		return
	}
	d.checked = now
	info, err := os.Stat(d.path)
	if errors.Is(err, fs.ErrNotExist) {
		d.reader, d.modTime, d.size = nil, time.Time{}, 0
		return
	}
	if err != nil || (info.ModTime().Equal(d.modTime) && info.Size() == d.size) {
		return
	}
	d.modTime, d.size = info.ModTime(), info.Size() // 损坏的文件也只报一次错
	r, err := open(d.path)
	if err != nil {
		slog.Error("载入 IP 库失败，继续使用已载入的数据", "path", d.path, "err", err)
		return
	}
	d.reader, d.source = r, sourceName(r.Metadata.DatabaseType)
	slog.Info("已载入 IP 库", "type", r.Metadata.DatabaseType, "built", time.Unix(int64(r.Metadata.BuildEpoch), 0).Format(time.DateOnly))
}

// open 把文件读入内存而不是映射，这样文件被替换或截断时不会影响运行中的面板。
func open(path string) (*maxminddb.Reader, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxFileSize {
		return nil, errors.New("文件过大")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	r, err := maxminddb.FromBytes(data)
	if err != nil {
		return nil, err
	}
	if t := r.Metadata.DatabaseType; !strings.Contains(t, "Country") && !strings.Contains(t, "City") {
		return nil, errors.New("不是国家库：" + t)
	}
	return r, nil
}

func lookup(r *maxminddb.Reader, addr netip.Addr) string {
	var rec struct {
		Country struct {
			ISO string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
		Registered struct {
			ISO string `maxminddb:"iso_code"`
		} `maxminddb:"registered_country"`
	}
	if r.Lookup(addr.Unmap().AsSlice(), &rec) != nil {
		return ""
	}
	for _, iso := range []string{rec.Country.ISO, rec.Registered.ISO} {
		if code.MatchString(iso) {
			return iso
		}
	}
	return ""
}

// sourceName 供界面按许可要求注明来源。
func sourceName(databaseType string) string {
	switch {
	case strings.HasPrefix(databaseType, "DBIP"):
		return "db-ip"
	case strings.HasPrefix(databaseType, "Geo"):
		return "maxmind"
	}
	return "other"
}
