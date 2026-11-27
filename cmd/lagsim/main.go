package main

import (
	"flag"
	"fmt"
	"lagsim/internal/selftest"
	"lagsim/internal/sim"
	"lagsim/internal/web"
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "selftest" {
		runSelfTest()
		return
	}

	addr := flag.String("addr", ":8080", "网页监听地址")
	seed := flag.Int64("seed", 42, "仿真随机种子")
	flag.Parse()

	s := sim.BuildDemo(*seed)
	web.SetResetFactory(func(seed int64) *sim.Sim { return sim.BuildDemo(seed) })
	srv := web.NewServer(s)

	// 可选：自动推进的后台循环（默认关闭，网页手动控制；加 -auto 开启）。
	auto := flag.Bool("auto", false, "后台自动推进仿真")
	flag.Parse()
	if *auto {
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for range ticker.C {
				s.Step()
			}
		}()
	}

	fmt.Printf("链路聚合模拟控制台已启动：http://localhost%s\n", *addr)
	fmt.Println("打开网页查看聚合状态；命令行自测：lagsim selftest")
	if err := http.ListenAndServe(*addr, srv.Handler()); err != nil {
		log.Fatal(err)
	}
}

func runSelfTest() {
	fs := flag.NewFlagSet("selftest", flag.ExitOnError)
	fs.Parse(os.Args[2:])
	fmt.Print(selftest.Summary())
	if !selftest.AllOK() {
		os.Exit(1)
	}
}
