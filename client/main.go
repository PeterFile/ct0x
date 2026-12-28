package main

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"path/filepath"

	"agentworkspace/client/shell"
	"agentworkspace/internal/remote/lan"
	"agentworkspace/web"

	"github.com/egoist/mygo"
)

var deviceNetwork = network{valid: lan.Valid, discover: lan.Discover}

func start() error {
	assets, err := fs.Sub(web.Assets, "dist")
	if err != nil {
		return errors.New("无法读取客户端资源，请重新构建网页")
	}
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil || dir == "" {
		return errors.New("无法打开客户端数据目录")
	}
	return startClient(assets, filepath.Join(dir, "client"), mygo.Secrets, deviceNetwork)
}

func startClient(assets fs.FS, dir string, keys secretStore, links network) error {
	var previous *mygo.Window
	c := &client{assets: assets, dir: dir, keys: keys, links: links, scan: scanCode, decode: decodeCode}
	c.show = func(view *shell.View, cancel context.CancelFunc) error {
		win, err := openWindow(view, previous)
		if err != nil {
			return err
		}
		previous = win
		win.OnClosed(func() { cancel(); view.Close() })
		if win.IsDestroyed() {
			cancel()
			view.Close()
		}
		return nil
	}
	return c.restore()
}

func main() {
	mygo.App.SetName("ct0x")
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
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
