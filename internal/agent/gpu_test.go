package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nodewatch/internal/protocol"
)

func TestParseNvidia(t *testing.T) {
	list, err := parseNvidia("NVIDIA GeForce RTX 4090, 37, 1024, 24564, 61\nNVIDIA A100-SXM4-40GB, [N/A], 512, 40960, 33\nTesla K80, 5, [Not Supported], [Not Supported], [N/A]\n")
	if err != nil || len(list) != 3 {
		t.Fatal(list, err)
	}
	a, b, c := list[0], list[1], list[2]
	if a.Name != "NVIDIA GeForce RTX 4090" || *a.Usage != 37 || a.MemUsed != 1<<30 || a.MemTotal != 24564<<20 || *a.Temp != 61 {
		t.Errorf("%+v", a)
	}
	if b.Usage != nil || *b.Temp != 33 {
		t.Errorf("不支持的使用率应为 nil：%+v", b)
	}
	if c.MemTotal != 0 || c.Temp != nil || *c.Usage != 5 {
		t.Errorf("%+v", c)
	}
	if list, err := parseNvidia(""); err != nil || len(list) != 0 {
		t.Error("空输出：", list, err)
	}
	if _, err := parseNvidia("No devices were found\n"); err == nil {
		t.Error("无法识别的输出应报错")
	}
}

func TestAMDGPUs(t *testing.T) {
	root := t.TempDir()
	write := func(path, data string) {
		path = filepath.Join(root, path)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(data+"\n"), 0o644)
	}
	write("card0/device/vendor", "0x1002")
	write("card0/device/device", "0x73bf")
	write("card0/device/gpu_busy_percent", "42")
	write("card0/device/mem_info_vram_used", "1073741824")
	write("card0/device/mem_info_vram_total", "17163091968")
	write("card0/device/hwmon/hwmon3/temp1_input", "56000")
	write("card0-HDMI-A-1/device/vendor", "0x1002")
	write("card1/device/vendor", "0x8086")
	write("card2/device/vendor", "0x1002")
	write("card2/device/product_name", "Instinct MI210")
	list := amdGPUs(root)
	if len(list) != 2 {
		t.Fatalf("%+v", list)
	}
	if g := list[0]; g.Name != "AMD GPU 0x73bf" || *g.Usage != 42 || g.MemUsed != 1<<30 || g.MemTotal != 17163091968 || *g.Temp != 56 {
		t.Errorf("%+v", g)
	}
	if g := list[1]; g.Name != "Instinct MI210" || g.Usage != nil || g.Temp != nil {
		t.Errorf("%+v", g)
	}
	if amdGPUs(filepath.Join(root, "none")) != nil {
		t.Error("目录不存在应返回空")
	}
}

func TestGPUReaderGet(t *testing.T) {
	now := time.Now()
	if (*gpuReader)(nil).get(now) != nil || (&gpuReader{}).get(now) != nil {
		t.Error("未开启或尚无结果应为 nil")
	}
	g := &gpuReader{at: now, latest: []protocol.GPU{}}
	if got := g.get(now); got == nil || len(got) != 0 {
		t.Error("没有显卡应为空列表")
	}
	if g.get(now.Add(gpuStale+time.Second)) != nil {
		t.Error("过时的数据不应继续上报")
	}
}
