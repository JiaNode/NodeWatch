//go:build !linux

package agent

import (
	"errors"
	"runtime"

	"github.com/shirou/gopsutil/v4/disk"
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

func diskIO() (read, write uint64, err error) {
	disks, err := disk.IOCounters()
	if err != nil {
		return 0, 0, err
	}
	if len(disks) == 0 {
		return 0, 0, errors.New("没有找到硬盘")
	}
	for _, d := range disks {
		read += d.ReadBytes
		write += d.WriteBytes
	}
	return read, write, nil
}
