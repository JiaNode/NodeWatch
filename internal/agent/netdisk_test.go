package agent

import (
	"slices"
	"testing"

	"github.com/shirou/gopsutil/v4/net"
)

func TestSumNICs(t *testing.T) {
	list := []net.IOCountersStat{{Name: "lo", BytesRecv: 1, BytesSent: 1}, {Name: "eth0", BytesRecv: 10, BytesSent: 20},
		{Name: "eth1", BytesRecv: 100, BytesSent: 200}, {Name: "wg0", BytesRecv: 1000, BytesSent: 2000}}
	for _, c := range []struct {
		want   string
		rx, tx uint64
		fails  bool
	}{
		{"", 110, 220, false}, {"eth0", 10, 20, false}, {" eth1, eth0,eth0 ", 110, 220, false},
		{"wg0", 1000, 2000, false}, {"eth9", 0, 0, true}, {"eth0,eth9", 0, 0, true},
	} {
		rx, tx, err := sumNICs(list, ParseNICs(c.want))
		if rx != c.rx || tx != c.tx || (err != nil) != c.fails {
			t.Errorf("%q → %d %d %v", c.want, rx, tx, err)
		}
	}
	if got := ParseNICs("b,,a , b"); !slices.Equal(got, []string{"a", "b"}) {
		t.Error(got)
	}
}

func TestParseDiskstats(t *testing.T) {
	const text = `   8       0 sda 100 0 2000 50 200 0 4000 80 0 100 130
   8       1 sda1 90 0 1900 50 200 0 4000 80 0 100 130
 259       0 nvme0n1 10 0 20 5 20 0 40 8 0 10 13
 253       0 dm-0 100 0 2000 50 200 0 4000 80 0 100 130
   9       0 md0 100 0 2000 50 200 0 4000 80 0 100 130
   7       0 loop0 1 0 2 0 0 0 0 0 0 0 0
`
	r, w, err := parseDiskstats(text, []string{"sda", "nvme0n1", "dm-0", "md0", "loop0"})
	if err != nil || r != 2020*512 || w != 4040*512 {
		t.Fatalf("%d %d %v", r, w, err)
	}
	if _, _, err := parseDiskstats(text, []string{"loop0"}); err == nil {
		t.Fatal("没有物理硬盘时应报错，而不是返回 0")
	}
}
