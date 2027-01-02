package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"nodewatch/internal/agent"
	"nodewatch/internal/protocol"
	"nodewatch/internal/version"
)

const usage = `用法：
  nodewatch-agent enroll -server URL -code CODE [-config FILE]   注册本机（只需一次）
  nodewatch-agent run [-config FILE] [-nic 网卡] [-no-probe] [-gpu]   开始上报
  nodewatch-agent nics                                          列出网卡和流量
  nodewatch-agent version                                       显示版本`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "enroll":
		err = enroll(ctx, os.Args[2:])
	case "run":
		err = run(ctx, os.Args[2:])
	case "nics":
		err = agent.PrintNICs(os.Stdout)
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

func defaultConfig() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "nodewatch-agent.json"
	}
	return filepath.Join(dir, "nodewatch", "agent.json")
}

func enroll(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("enroll", flag.ExitOnError)
	server := f.String("server", "", "面板地址，例如 https://status.example.com")
	code := f.String("code", "", "面板生成的一次性注册码")
	config := f.String("config", defaultConfig(), "凭证文件路径")
	allowHTTP := f.Bool("allow-http", false, "允许对非本机地址使用明文 HTTP（不安全）")
	f.Parse(args)
	if *code == "" {
		return errors.New("缺少 -code")
	}
	origin, err := protocol.ParseBaseURL(*server, *allowHTTP)
	if err != nil {
		return fmt.Errorf("-server 无效：%w", err)
	}
	if err := agent.Enroll(ctx, origin, *code, *config); err != nil {
		return err
	}
	fmt.Println("注册成功，凭证已保存到", *config)
	return nil
}

func run(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("run", flag.ExitOnError)
	config := f.String("config", defaultConfig(), "凭证文件路径")
	noProbe := f.Bool("no-probe", false, "不参与延迟监测，忽略面板设置的目标")
	private := f.Bool("allow-private-probe", false, "允许延迟监测连接内网和本机地址")
	gpu := f.Bool("gpu", false, "采集显卡使用率、显存和温度（NVIDIA；Linux 上还支持 AMD）")
	nic := f.String("nic", os.Getenv("NODEWATCH_NIC"), "只统计这些网卡的流量，用逗号分隔；也可用环境变量 NODEWATCH_NIC 设置。默认自动排除虚拟网卡")
	f.Parse(args)
	cred, err := agent.LoadCredentials(*config)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("本机尚未注册，请先运行 nodewatch-agent enroll")
	} else if err != nil {
		return err
	}
	agent.Run(ctx, cred, agent.Options{NoProbe: *noProbe, AllowPrivateProbe: *private, GPU: *gpu, NICs: agent.ParseNICs(*nic)})
	return nil
}
