//go:build !linux

package agent

import (
	"runtime"

	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

// connections 只在 Windows 上统计；其他系统需要反复启动 lsof，开销太大。
func connections() (tcp, udp *int) {
	if runtime.GOOS != "windows" {
		return nil, nil
	}
	count := func(kind string) *int {
		list, err := net.Connections(kind)
		if err != nil {
			return nil
		}
		n := len(list)
		return &n
	}
	return count("tcp"), count("udp")
}

func processes() *int {
	pids, err := process.Pids()
	if err != nil {
		return nil
	}
	n := len(pids)
	return &n
}

func temperature() *float64 { return nil }
