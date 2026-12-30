package geoip

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const downloadBase = "https://download.db-ip.com/free/"

var errNotPublished = errors.New("本月的库尚未发布")

// Update 下载 DB-IP Lite 国家库，校验后再替换 path。每月初新库可能还没发布，此时用上个月的。
func Update(ctx context.Context, path string) error {
	return update(ctx, downloadBase, path, time.Now())
}

func update(ctx context.Context, base, path string, now time.Time) error {
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	err := fetch(ctx, base+fileName(first), path)
	if errors.Is(err, errNotPublished) {
		err = fetch(ctx, base+fileName(first.AddDate(0, -1, 0)), path)
	}
	return err
}

func fileName(month time.Time) string {
	return "dbip-country-lite-" + month.Format("2006-01") + ".mmdb.gz"
}

func fetch(ctx context.Context, url, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return errNotPublished
	} else if res.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败：HTTP %d", res.StatusCode)
	}
	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".country-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(gz, maxFileSize+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > maxFileSize {
		return errors.New("文件过大")
	}
	r, err := open(tmp.Name())
	if err != nil {
		return fmt.Errorf("下载的文件无效：%w", err)
	}
	if err := r.Verify(); err != nil {
		return fmt.Errorf("下载的文件已损坏：%w", err)
	}
	return os.Rename(tmp.Name(), path)
}
