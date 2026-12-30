package agent

import (
	"strconv"
	"strings"
)

// parseSockstat 合计 IPv4 与 IPv6 正在使用的套接字数。
func parseSockstat(text string) (tcp, udp *int) {
	add := func(p **int, v int) {
		if *p == nil {
			*p = new(int)
		}
		**p += v
	}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[1] != "inuse" {
			continue
		}
		v, err := strconv.Atoi(f[2])
		if err != nil {
			continue
		}
		switch f[0] {
		case "TCP:", "TCP6:":
			add(&tcp, v)
		case "UDP:", "UDP6:":
			add(&udp, v)
		}
	}
	return tcp, udp
}

// cpuTemperature 取 CPU 传感器的最高值；没有时退回主板传感器。硬盘等其他温度不算。
func cpuTemperature(readings map[string]float64) *float64 {
	for _, group := range [][]string{{"coretemp", "k10temp", "zenpower", "cpu", "soc"}, {"acpitz"}} {
		var best *float64
		for key, v := range readings {
			for _, name := range group {
				if strings.Contains(strings.ToLower(key), name) && v > 0 && v < 150 && (best == nil || v > *best) {
					best = &v
				}
			}
		}
		if best != nil {
			return best
		}
	}
	return nil
}
