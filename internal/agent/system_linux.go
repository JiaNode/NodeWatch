package agent

import (
	"os"
	"strconv"

	"github.com/shirou/gopsutil/v4/sensors"
)

// connections 读取内核的套接字计数。不逐个枚举连接：那需要遍历所有进程，开销大且要更高权限。
func connections() (tcp, udp *int) {
	v4, err := os.ReadFile("/proc/net/sockstat")
	if err != nil {
		return nil, nil
	}
	v6, _ := os.ReadFile("/proc/net/sockstat6") // 关闭 IPv6 时不存在
	return parseSockstat(string(v4) + "\n" + string(v6))
}

// processes 统计进程数。看不到 1 号进程说明 /proc 隐藏了其他用户的进程，数字不可信。
func processes() *int {
	if _, err := os.Stat("/proc/1"); err != nil {
		return nil
	}
	dir, err := os.Open("/proc")
	if err != nil {
		return nil
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil
	}
	n := 0
	for _, name := range names {
		if _, err := strconv.Atoi(name); err == nil {
			n++
		}
	}
	return &n
}

func temperature() *float64 {
	list, _ := sensors.SensorsTemperatures() // 部分传感器失败时仍会返回其余结果
	readings := map[string]float64{}
	for _, s := range list {
		readings[s.SensorKey] = max(readings[s.SensorKey], s.Temperature)
	}
	return cpuTemperature(readings)
}

// diskIO 返回所有物理硬盘自开机以来的读写字节数。
func diskIO() (read, write uint64, err error) {
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return 0, 0, err
	}
	stats, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return 0, 0, err
	}
	blocks := make([]string, len(entries))
	for i, e := range entries {
		blocks[i] = e.Name()
	}
	return parseDiskstats(string(stats), blocks)
}
