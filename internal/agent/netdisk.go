package agent

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/shirou/gopsutil/v4/net"
)

// ParseNICs 解析用逗号分隔的网卡名，去重并排序，让同一组网卡总是得到同样的结果。
func ParseNICs(text string) []string {
	var out []string
	for _, name := range strings.Split(text, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// sumNICs 合计网卡的累计流量。指定的网卡缺少任何一块都返回 0 和错误：
// 只加一部分会让总数忽大忽小，面板会误算成新的流量。
func sumNICs(list []net.IOCountersStat, want []string) (rx, tx uint64, err error) {
	var found, all []string
	for _, nic := range list {
		all = append(all, nic.Name)
		if len(want) == 0 && virtualNIC(nic.Name) || len(want) > 0 && !slices.Contains(want, nic.Name) {
			continue
		}
		found = append(found, nic.Name)
		rx += nic.BytesRecv
		tx += nic.BytesSent
	}
	for _, name := range want {
		if !slices.Contains(found, name) {
			return 0, 0, fmt.Errorf("没有找到网卡 %s，现有：%s", name, strings.Join(all, "、"))
		}
	}
	return rx, tx, nil
}

// PrintNICs 列出网卡，帮助选择 -nic 的取值。
func PrintNICs(w io.Writer) error {
	list, err := net.IOCounters(true)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 3, ' ', 0)
	fmt.Fprintln(tw, "NIC\tRX (GB)\tTX (GB)\tDEFAULT")
	for _, nic := range list {
		counted := "yes"
		if virtualNIC(nic.Name) {
			counted = "no"
		}
		fmt.Fprintf(tw, "%s\t%.2f\t%.2f\t%s\n", nic.Name, float64(nic.BytesRecv)/(1<<30), float64(nic.BytesSent)/(1<<30), counted)
	}
	return tw.Flush()
}

// parseDiskstats 合计物理硬盘的读写字节数。blocks 是 /sys/block 里的设备名，
// 不含分区；再排除叠加在硬盘之上的设备（LVM、RAID 等），避免同一次读写重复计算。
func parseDiskstats(text string, blocks []string) (read, write uint64, err error) {
	found := false
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 10 || !slices.Contains(blocks, f[2]) || virtualDisk(f[2]) {
			continue
		}
		r, err1 := strconv.ParseUint(f[5], 10, 64)
		w, err2 := strconv.ParseUint(f[9], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		found = true
		read += r * 512 // 内核固定按 512 字节的扇区计数
		write += w * 512
	}
	if !found {
		return 0, 0, fmt.Errorf("没有找到物理硬盘")
	}
	return read, write, nil
}

func virtualDisk(name string) bool {
	for _, p := range []string{"loop", "ram", "zram", "dm-", "md", "sr", "fd", "drbd", "bcache", "nbd", "zd"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}
