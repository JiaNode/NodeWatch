package agent

import (
	"context"
	"encoding/csv"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"nodewatch/internal/protocol"
)

const (
	gpuEvery   = 10 * time.Second
	gpuTimeout = 8 * time.Second
	gpuStale   = 30 * time.Second
)

// gpuReader 在后台读取显卡，nvidia-smi 变慢时不会拖住其他指标的上报。
type gpuReader struct {
	mu     sync.Mutex
	at     time.Time
	latest []protocol.GPU
}

func (g *gpuReader) run(ctx context.Context) {
	warned := false
	for {
		list, err := readGPUs(ctx)
		if err != nil && ctx.Err() == nil && !warned {
			warned = true
			slog.Warn("读取显卡失败", "err", err)
		}
		if err == nil || len(list) > 0 {
			g.mu.Lock()
			g.latest, g.at = list, time.Now()
			g.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(gpuEvery):
		}
	}
}

// get 返回最近的结果；未开启、尚无结果或已过时返回 nil，没有显卡时返回空列表。
func (g *gpuReader) get(now time.Time) []protocol.GPU {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.at.IsZero() || now.Sub(g.at) > gpuStale {
		return nil
	}
	return g.latest
}

func readGPUs(ctx context.Context) ([]protocol.GPU, error) {
	list, err := nvidiaGPUs(ctx)
	if list == nil {
		list = []protocol.GPU{}
	}
	if runtime.GOOS == "linux" {
		list = append(list, amdGPUs("/sys/class/drm")...)
	}
	return list[:min(len(list), protocol.MaxGPUs)], err
}

// nvidiaGPUs 运行驱动自带的 nvidia-smi。这是 agent 唯一会启动的外部程序：
// 路径和参数都写死，不经过 shell，也不使用面板下发的任何内容。
func nvidiaGPUs(ctx context.Context) ([]protocol.GPU, error) {
	path := "/usr/bin/nvidia-smi"
	if runtime.GOOS == "windows" {
		path = filepath.Join(os.Getenv("SystemRoot"), "System32", "nvidia-smi.exe")
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, gpuTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path,
		"--query-gpu=name,utilization.gpu,memory.used,memory.total,temperature.gpu", "--format=csv,noheader,nounits")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		// nvidia-smi 把错误原因写在标准输出
		return nil, errors.New("nvidia-smi：" + err.Error() + " " + firstLine(string(out)))
	}
	return parseNvidia(string(out))
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s[:min(len(s), 200)]
}

func parseNvidia(out string) ([]protocol.GPU, error) {
	r := csv.NewReader(strings.NewReader(out))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = 5
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	var list []protocol.GPU
	for _, row := range rows {
		// 不支持的项目显示为 [N/A] 或 [Not Supported]
		used, total := number(row[2]), number(row[3])
		g := protocol.GPU{Name: strings.TrimSpace(row[0]), Usage: number(row[1]), Temp: number(row[4])}
		if used != nil && total != nil && *used >= 0 && *total >= 0 {
			g.MemUsed, g.MemTotal = uint64(*used)<<20, uint64(*total)<<20
		}
		list = append(list, g)
	}
	return list, nil
}

func number(s string) *float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return nil
	}
	return &v
}

var cardName = regexp.MustCompile(`^card\d+$`) // 排除 card0-HDMI-A-1 这类接口

// amdGPUs 读取 amdgpu 驱动在 sysfs 中公开的数据，不需要访问显卡设备。
func amdGPUs(root string) []protocol.GPU {
	entries, _ := os.ReadDir(root)
	var list []protocol.GPU
	for _, e := range entries {
		dir := filepath.Join(root, e.Name(), "device")
		read := func(name string) string {
			data, _ := os.ReadFile(filepath.Join(dir, name))
			return strings.TrimSpace(string(data))
		}
		if !cardName.MatchString(e.Name()) || read("vendor") != "0x1002" {
			continue
		}
		g := protocol.GPU{Name: read("product_name"), Usage: number(read("gpu_busy_percent"))}
		if g.Name == "" {
			g.Name = "AMD GPU " + read("device")
		}
		g.MemUsed, _ = strconv.ParseUint(read("mem_info_vram_used"), 10, 64)
		g.MemTotal, _ = strconv.ParseUint(read("mem_info_vram_total"), 10, 64)
		if files, _ := filepath.Glob(filepath.Join(dir, "hwmon", "hwmon*", "temp1_input")); len(files) > 0 {
			if data, err := os.ReadFile(files[0]); err == nil {
				if v := number(string(data)); v != nil {
					c := *v / 1000
					g.Temp = &c
				}
			}
		}
		list = append(list, g)
	}
	return list
}
