package geoip

import (
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const fixture = "testdata/country.mmdb"

func TestCountry(t *testing.T) {
	db := New(fixture)
	for ip, want := range map[string]string{
		"8.8.8.8": "US", "1.1.1.1": "AU", "::ffff:8.8.8.8": "US", "2001:4860::1": "US",
		"9.9.9.9": "CH", // 只有注册国家
		"7.7.7.7": "",   // 库中的代码不合法
		"5.5.5.5": "", "127.0.0.1": "", "10.0.0.1": "", "100.64.0.1": "", "": "", "bad": "",
	} {
		got, source := db.Country(ip)
		if got != want || (source == "db-ip") != (want != "") {
			t.Errorf("%q → %q %q，应为 %q", ip, got, source, want)
		}
	}
	if r, _ := (*DB)(nil).Country("8.8.8.8"); r != "" {
		t.Error("nil 应返回空")
	}
}

func TestReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "country.mmdb")
	now := time.Now()
	db := New(path)
	db.now = func() time.Time { return now }
	check := func(step, want string) {
		t.Helper()
		if got, _ := db.Country("8.8.8.8"); got != want {
			t.Fatalf("%s：%q，应为 %q", step, got, want)
		}
	}
	check("没有文件", "")
	data, _ := os.ReadFile(fixture)
	os.WriteFile(path, data, 0o600)
	check("一分钟内不重复检查", "")
	now = now.Add(2 * time.Minute)
	check("文件出现后载入", "US")
	os.WriteFile(path, []byte("broken"), 0o600)
	now = now.Add(2 * time.Minute)
	check("文件损坏时沿用旧数据", "US")
	os.Remove(path)
	now = now.Add(2 * time.Minute)
	check("文件删除后停用", "")
}

func TestUpdate(t *testing.T) {
	good, _ := os.ReadFile(fixture)
	files := map[string][]byte{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		gz := gzip.NewWriter(w)
		gz.Write(data)
		gz.Close()
	}))
	defer ts.Close()
	path := filepath.Join(t.TempDir(), "country.mmdb")
	jan := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	run := func() error { return update(context.Background(), ts.URL+"/", path, jan) }

	if run() == nil {
		t.Fatal("都不存在时应报错")
	}
	files["/dbip-country-lite-2026-12.mmdb.gz"] = good // 跨年退回上个月
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if r, _ := New(path).Country("8.8.8.8"); r != "US" {
		t.Fatal("更新后的库不可用")
	}
	files["/dbip-country-lite-2027-01.mmdb.gz"] = good[:len(good)/2]
	if run() == nil {
		t.Fatal("损坏的文件应报错")
	}
	if got, _ := os.ReadFile(path); string(got) != string(good) {
		t.Fatal("失败时不应改动原文件")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".country-*")); len(left) != 0 {
		t.Fatal("留下了临时文件", left)
	}
}
