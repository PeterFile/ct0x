package main

import (
	"errors"
	"io/fs"
	"log"

	"agentworkspace/client/shell"
	"agentworkspace/web"

	"github.com/egoist/mygo"
)

func start() error {
	assets, err := fs.Sub(web.Assets, "dist")
	if err != nil {
		return errors.New("无法读取客户端资源，请重新构建网页")
	}
	view, err := shell.Open(assets, nil)
	if err != nil {
		return err
	}
	win, err := openWindow(view)
	if err != nil {
		view.Close()
		return err
	}
	win.OnClosed(func() { view.Close() })
	return nil
}

func main() {
	mygo.App.SetName("ct0x")
	mygo.App.WhenReady(func() {
		if err := start(); err != nil {
			mygo.Dialog.Error("无法启动 ct0x", err.Error())
			mygo.App.Quit()
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal("无法启动 ct0x，请检查系统的网页组件")
	}
}
