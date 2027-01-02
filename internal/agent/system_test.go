package agent

import (
	"runtime"
	"testing"
)

func TestParseSockstat(t *testing.T) {
	tcp, udp := parseSockstat("sockets: used 290\nTCP: inuse 12 orphan 0 tw 3 alloc 20 mem 2\nUDP: inuse 4 mem 1\nUDPLITE: inuse 9\nRAW: inuse 1\n\nTCP6: inuse 5\nUDP6: inuse 2\nUDPLITE6: inuse 7\n")
	if tcp == nil || *tcp != 17 || udp == nil || *udp != 6 {
		t.Fatalf("tcp=%v udp=%v", tcp, udp)
	}
	if tcp, udp := parseSockstat(""); tcp != nil || udp != nil {
		t.Fatal("没有数据时应为 nil，而不是 0")
	}
}

func TestCPUTemperature(t *testing.T) {
	for _, c := range []struct {
		in   map[string]float64
		want float64
	}{
		{map[string]float64{"coretemp_core_0": 51, "coretemp_package_id_0": 55, "nvme_composite": 70, "acpitz": 90}, 55},
		{map[string]float64{"acpitz": 42, "nvme_composite": 70}, 42},
		{map[string]float64{"cpu_thermal": 0, "nvme_composite": 70}, 0},
		{nil, 0},
	} {
		got := cpuTemperature(c.in)
		if (got == nil) != (c.want == 0) || (got != nil && *got != c.want) {
			t.Errorf("%v → %v，应为 %v", c.in, got, c.want)
		}
	}
}

func TestSampleSystemCounts(t *testing.T) {
	m := newCollector().sample()
	if m.Processes == nil || *m.Processes < 2 {
		t.Errorf("进程数：%v", m.Processes)
	}
	if runtime.GOOS == "linux" && (m.TCP == nil || m.UDP == nil) {
		t.Error("没有取到连接数")
	}
	if h := hostInfo(nil); h.CPUPhysical < 1 || h.CPUPhysical > h.CPUCores {
		t.Errorf("物理核心 %d，逻辑核心 %d", h.CPUPhysical, h.CPUCores)
	}
}
