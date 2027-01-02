package agent

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"

	"nodewatch/internal/protocol"
	"nodewatch/internal/version"
)

type collector struct {
	warned map[string]bool
	gpu    *gpuReader // nil 表示未开启
	nics   []string   // 空表示自动选择
}

func newCollector() *collector {
	cpu.Percent(0, false) // 建立基线，之后每次返回两次采样之间的使用率
	return &collector{warned: map[string]bool{}}
}

// check 让单项采集失败不影响其他项，并且每项只记录一次日志。
func (c *collector) check(item string, err error) bool {
	if err == nil {
		return true
	}
	if !c.warned[item] {
		c.warned[item] = true
		slog.Warn("采集失败，该项将显示为空", "item", item, "err", err)
	}
	return false
}

func hostInfo(nics []string) protocol.HostInfo {
	h := protocol.HostInfo{NICs: strings.Join(nics, ","), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUCores: runtime.NumCPU(), AgentVersion: version.Version}
	h.Hostname, _ = os.Hostname()
	if platform, _, version, err := host.PlatformInformation(); err == nil {
		h.Platform = strings.TrimSpace(platform + " " + version)
	}
	if info, err := cpu.Info(); err == nil && len(info) > 0 {
		h.CPUModel = strings.TrimSpace(info[0].ModelName)
	}
	if n, err := cpu.Counts(false); err == nil {
		h.CPUPhysical = n
	}
	if v, err := host.KernelVersion(); err == nil {
		h.Kernel = v
	}
	if system, role, err := host.Virtualization(); err == nil && role == "guest" {
		h.Virt = system
	}
	return h
}

func (c *collector) sample() protocol.Metrics {
	var m protocol.Metrics
	if v, err := cpu.Percent(0, false); c.check("cpu", err) && len(v) > 0 {
		m.CPU = &v[0]
	}
	if runtime.GOOS != "windows" {
		if v, err := load.Avg(); c.check("load", err) {
			m.Load1, m.Load5, m.Load15 = &v.Load1, &v.Load5, &v.Load15
		}
	}
	if v, err := mem.VirtualMemory(); c.check("mem", err) {
		m.MemUsed, m.MemTotal = v.Used, v.Total
	}
	if v, err := mem.SwapMemory(); c.check("swap", err) {
		m.SwapUsed, m.SwapTotal = v.Used, v.Total
	}
	if v, err := disk.Usage(rootPath()); c.check("disk", err) {
		m.DiskUsed, m.DiskTotal = v.Used, v.Total
	}
	if v, err := net.IOCounters(true); c.check("net", err) {
		m.NetRxTotal, m.NetTxTotal, err = sumNICs(v, c.nics)
		c.check("nic", err)
	}
	if read, write, err := diskIO(); c.check("disk_io", err) {
		m.DiskReadTotal, m.DiskWriteTotal = &read, &write
	}
	if v, err := host.Uptime(); c.check("uptime", err) {
		m.Uptime = v
	}
	m.TCP, m.UDP = connections()
	m.Processes, m.Temp = processes(), temperature()
	m.GPUs = c.gpu.get(time.Now())
	return m
}

func rootPath() string {
	if runtime.GOOS == "windows" {
		return filepath.VolumeName(os.Getenv("SystemRoot")) + `\`
	}
	return "/"
}

// virtualNIC 排除回环、容器和隧道网卡，避免同一份流量被重复统计。
func virtualNIC(name string) bool {
	name = strings.ToLower(name)
	if name == "lo" || name == "lo0" || strings.HasPrefix(name, "loopback") {
		return true
	}
	for _, p := range []string{"docker", "veth", "br-", "virbr", "cni", "flannel", "cali", "tun", "tap", "utun", "wg", "tailscale", "bridge", "vmenet"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}
