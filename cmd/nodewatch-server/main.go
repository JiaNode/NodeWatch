package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // 精简系统上可能没有时区数据，TZ 环境变量依赖它

	"golang.org/x/term"

	"nodewatch/internal/geoip"
	"nodewatch/internal/protocol"
	"nodewatch/internal/server"
	"nodewatch/internal/store"
	"nodewatch/internal/version"
	"nodewatch/web"
)

const usage = `用法：
  nodewatch-server set-password [-data DIR] [-username admin]   创建管理员或重置密码
  nodewatch-server disable-2fa [-data DIR] [-username admin]    丢失验证器和恢复码时关闭两步验证
  nodewatch-server update-geoip [-data DIR]     下载 IP 库，用于识别节点地区
  nodewatch-server run [-data DIR] [-listen ADDR] [-public-url URL]
  nodewatch-server version                      显示版本

用 “nodewatch-server <命令> -h” 查看全部参数。`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = run(os.Args[2:])
	case "set-password":
		err = setPassword(os.Args[2:])
	case "update-geoip":
		err = updateGeoIP(os.Args[2:])
	case "disable-2fa":
		err = disable2FA(os.Args[2:])
	case "version":
		fmt.Println(version.Version)
	default:
		err = errors.New(usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	f := flag.NewFlagSet("run", flag.ExitOnError)
	data := f.String("data", "data", "数据目录")
	listen := f.String("listen", "127.0.0.1:8090", "监听地址")
	publicURL := f.String("public-url", "http://localhost:8090", "浏览器和 agent 访问面板的地址")
	interval := f.Int("interval", 3, "agent 采集间隔（秒）")
	trustProxy := f.Bool("trust-proxy", false, "信任反向代理追加的 X-Forwarded-For；仅当面板只能经由代理访问时开启")
	allowHTTP := f.Bool("allow-http", false, "允许 public-url 对非本机地址使用明文 HTTP（不安全）")
	allowPrivate := f.Bool("allow-private-webhook", false, "允许 Webhook 和 Bark 使用 HTTP，并允许它们和邮件服务器使用内网地址")
	allowPrivateSite := f.Bool("allow-private-site", false, "允许网站监测访问内网和本机地址")
	f.Parse(args)

	origin, err := protocol.ParseBaseURL(*publicURL, *allowHTTP)
	if err != nil {
		return fmt.Errorf("-public-url 无效：%w", err)
	}
	if *interval < protocol.MinIntervalSec || *interval > protocol.MaxIntervalSec {
		return fmt.Errorf("-interval 应在 %d–%d 之间", protocol.MinIntervalSec, protocol.MaxIntervalSec)
	}
	st, err := store.Open(*data)
	if err != nil {
		return fmt.Errorf("打开数据库失败：%w", err)
	}
	defer st.Close()
	if ok, err := st.HasUser(); err != nil {
		return err
	} else if !ok {
		return errors.New("还没有管理员账号，请先运行：nodewatch-server set-password -data " + *data)
	}
	assets, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return err
	}
	app, err := server.New(server.Config{
		Store: st, Origin: origin, Interval: time.Duration(*interval) * time.Second,
		TrustProxy: *trustProxy, Web: assets, AllowPrivateWebhook: *allowPrivate, AllowPrivateSite: *allowPrivateSite,
		GeoIP: geoip.New(filepath.Join(*data, geoipFile)),
	})
	if err != nil {
		return err
	}
	app.Start()
	srv := &http.Server{
		Addr: *listen, Handler: app,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("面板已启动", "version", version.Version, "listen", *listen, "url", origin)

	select {
	case err = <-errc:
	case <-ctx.Done():
		err = nil
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	app.Close()
	srv.Shutdown(shutdownCtx)
	return err
}

const geoipFile = "country.mmdb"

func updateGeoIP(args []string) error {
	f := flag.NewFlagSet("update-geoip", flag.ExitOnError)
	data := f.String("data", "data", "数据目录")
	f.Parse(args)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	path := filepath.Join(*data, geoipFile)
	if err := geoip.Update(ctx, path); err != nil {
		return fmt.Errorf("更新 IP 库失败，原有文件未改动：%w", err)
	}
	fmt.Println("IP 库已保存到", path+"，面板会在一分钟内自动载入。数据来自 DB-IP（https://db-ip.com）")
	return nil
}

func setPassword(args []string) error {
	f := flag.NewFlagSet("set-password", flag.ExitOnError)
	data := f.String("data", "data", "数据目录")
	username := f.String("username", "admin", "用户名")
	f.Parse(args)
	if strings.TrimSpace(*username) == "" {
		return errors.New("用户名不能为空")
	}
	password, err := readPassword()
	if err != nil {
		return err
	}
	hash, err := server.HashPassword(password)
	if err != nil {
		return err
	}
	st, err := store.Open(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.SetPassword(*username, hash); err != nil {
		return err
	}
	recordCLI(st, store.LogWarn, *username, "通过命令行设置密码，已注销全部会话并吊销所有 API Key")
	fmt.Printf("已设置 %s 的密码，该账号的旧会话已全部注销，所有 API Key 已吊销。\n", *username)
	return nil
}

// recordCLI 让命令行上的账号改动也出现在面板日志里；失败时只提示，不影响已完成的操作。
func recordCLI(st *store.Store, level, username, message string) {
	if err := st.AddLog(store.Log{Level: level, Category: store.LogAuth, Actor: username, Message: message}, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "写入日志失败：", err)
	}
}

// disable2FA 是最后的找回手段：能执行它的人本来就能读写数据库。
func disable2FA(args []string) error {
	f := flag.NewFlagSet("disable-2fa", flag.ExitOnError)
	data := f.String("data", "data", "数据目录")
	username := f.String("username", "admin", "用户名")
	f.Parse(args)
	st, err := store.Open(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	user, err := st.User(*username)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("用户 %s 不存在", *username)
	} else if err != nil {
		return err
	}
	if err := st.DisableTOTP(user.ID); err != nil {
		return err
	}
	recordCLI(st, store.LogWarn, *username, "通过命令行关闭两步验证")
	fmt.Printf("已关闭 %s 的两步验证，请登录后尽快重新启用。\n", *username)
	return nil
}

// readPassword 在终端中隐藏输入；非终端时从标准输入读一行，便于自动化。
func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("没有从标准输入读到密码")
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprintf(os.Stderr, "新密码（至少 %d 个字符）：", server.MinPasswordLen)
	first, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "再输一次：")
	second, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(first) != string(second) {
		return "", errors.New("两次输入不一致")
	}
	return string(first), nil
}
