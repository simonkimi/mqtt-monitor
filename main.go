package main

import (
	"flag"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	path := flag.String("config", "config.yaml", "YAML 配置文件路径")
	flag.Parse()
	cfg, err := loadConfig(*path)
	manager := newManager(cfg)
	a := newApp(manager, err)
	mygo.App.OnQuit(manager.Close)
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title: "MQTT Monitor", Width: 1440, Height: 900,
			MinWidth: 1024, MinHeight: 700, StateKey: "main",
			Content: ui.View(a.view),
		})
	})
	if err := mygo.App.Run(); err != nil {
		manager.Close()
		log.Fatal(err)
	}
}
