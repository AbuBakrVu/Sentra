//go:build linux || windows

package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"sentra/internal/agent"
)

var version = "0.3.0-dev"

func usage() {
	fmt.Fprintf(os.Stderr, `sentra-agent %s

Команды:
  enroll --server URL --token TOKEN [--pin PIN]  зарегистрировать агент на сервере
  run                                           запустить сбор и отправку метрик
  collect                                       один раз собрать и вывести метрики (отладка)
  version

Общий флаг: --config (по умолчанию %s)
%s`, version, defaultConfigPath(), platformUsage)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath(), "файл конфигурации")
	server := fs.String("server", "", "адрес сервера, например https://192.168.1.10")
	token := fs.String("token", "", "токен подключения")
	pin := fs.String("pin", "", "отпечаток ключа сервера (sha256, base64)")
	services := fs.String("services", "", "имена служб Windows через запятую")
	fs.Parse(os.Args[2:])
	var serviceNames []string
	for _, name := range strings.Split(*services, ",") {
		if name = strings.TrimSpace(name); name != "" {
			serviceNames = append(serviceNames, name)
		}
	}

	switch cmd {
	case "enroll":
		if *token == "" {
			*token = os.Getenv("SENTRA_ENROLL_TOKEN")
		}
		if *server == "" || *token == "" {
			log.Fatal("нужны --server и --token, для самоподписанного сертификата нужен --pin")
		}
		if err := agent.Enroll(*server, *token, *pin, version, *cfgPath, serviceNames); err != nil {
			log.Fatalf("регистрация не удалась: %v", err)
		}
		fmt.Println("Агент зарегистрирован, конфигурация:", *cfgPath)
	case "run":
		cfg, err := agent.LoadConfig(*cfgPath)
		if err != nil {
			log.Fatalf("нет конфигурации (%v). Сначала выполните enroll.", err)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := agent.Run(ctx, cfg, version, *cfgPath); err != nil {
			log.Fatal(err)
		}
	case "collect":
		c := agent.NewCollector()
		if runtime.GOOS == "windows" {
			c.Collect(context.Background(), serviceNames)
		}
		ctxSleep()
		samples := c.Collect(context.Background(), serviceNames)
		if len(samples) == 0 {
			log.Fatal("агент не смог собрать метрики")
		}
		for _, s := range samples {
			fmt.Printf("%-24s %v %v\n", s.Name, s.Labels, s.Value)
		}
	case "version":
		fmt.Println(version)
	default:
		if !platformCommand(cmd, *cfgPath) {
			usage()
		}
	}
}

func ctxSleep() { time.Sleep(2 * time.Second) }
