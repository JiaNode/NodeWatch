package agent

import (
	"context"
	"net"
	"testing"
	"time"

	"nodewatch/internal/protocol"
)

func listen(t *testing.T) (*net.TCPAddr, func()) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr), func() { l.Close() }
}

func TestProbeCheck(t *testing.T) {
	t.Parallel()
	addr, stop := listen(t)
	target := protocol.Probe{ID: 7, Host: "127.0.0.1", Port: addr.Port}
	open := &prober{Options: Options{AllowPrivateProbe: true}}
	if r := open.check(context.Background(), target); r.ID != 7 || r.OK != probeSamples || r.MS == nil || *r.MS > 1000 || r.Error != "" {
		t.Fatalf("正常目标：%+v", r)
	}
	for _, host := range []string{"127.0.0.1", "localhost", "169.254.169.254", "10.0.0.1", "::1", "::ffff:127.0.0.1"} {
		target.Host = host
		if r := (&prober{}).check(context.Background(), target); r.Error != protocol.ProbeErrBlocked || r.OK != 0 {
			t.Errorf("默认应拒绝 %s：%+v", host, r)
		}
	}
	stop()
	target.Host = "127.0.0.1"
	if r := open.check(context.Background(), target); r.Error != protocol.ProbeErrRefused || r.OK != 0 || r.MS != nil {
		t.Fatalf("端口关闭：%+v", r)
	}
}

func TestProbeLimits(t *testing.T) {
	t.Parallel()
	many := make([]protocol.Probe, 50)
	for i := range many {
		many[i] = protocol.Probe{ID: int64(i), Host: "example.com", Port: 443}
	}
	if n := len((&prober{}).limit(many)); n != protocol.MaxProbes {
		t.Errorf("目标数量 = %d", n)
	}
	if n := len((&prober{Options: Options{NoProbe: true}}).limit(many)); n != 0 {
		t.Errorf("-no-probe 仍有 %d 个目标", n)
	}
	if n := len((&prober{}).limit([]protocol.Probe{{Host: "a", Port: 0}, {Host: "", Port: 1}, {Host: "a", Port: 70000}})); n != 0 {
		t.Errorf("接受了 %d 个无效目标", n)
	}
}

// 面板反复下发配置，或 agent 反复重连，都不能让检测变快。
func TestProbeRateCannotBeRaised(t *testing.T) {
	t.Parallel()
	addr, _ := listen(t)
	p := &prober{Options: Options{AllowPrivateProbe: true}}
	out := make(chan []protocol.ProbeResult, 100)
	list := []protocol.Probe{{ID: 1, Host: "127.0.0.1", Port: addr.Port}}
	for range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		targets := make(chan []protocol.Probe, 1)
		done := make(chan struct{})
		go func() { p.run(ctx, targets, out); close(done) }()
		for ctx.Err() == nil {
			replace(targets, list)
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
		<-done
	}
	if len(out) != 1 {
		t.Fatalf("检测了 %d 轮，应只有 1 轮", len(out))
	}
}
