package main

import (
	"log"
	"os"

	"gioui.org/app"
	"gioui.org/unit"
)

func main() {
	go func() {
		window := new(app.Window)
		window.Option(
			app.Title("GoPing · 主机发现"),
			app.Size(unit.Dp(780), unit.Dp(620)),
			app.MinSize(unit.Dp(700), unit.Dp(560)),
		)
		if err := run(window); err != nil {
			log.Printf("GoPing 退出: %v", err)
			os.Exit(1)
		}
		os.Exit(0)
	}()
	app.Main()
}
