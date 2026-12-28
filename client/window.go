package main

import (
	"errors"
	"runtime"

	"agentworkspace/client/shell"

	"github.com/egoist/mygo"
)

func openWindow(view *shell.View) (*mygo.Window, error) {
	session := mygo.DefaultSession()
	if runtime.GOOS != "android" {
		session = mygo.NewEphemeralSession()
	}
	c := view.Cookie()
	err := session.Cookies.Set(mygo.Cookie{
		Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path,
		HTTPOnly: true, SameSite: mygo.CookieSameSiteStrict,
	})
	if err != nil {
		return nil, errors.New("无法建立客户端会话，请重新启动应用")
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title: "ct0x", Width: 1180, Height: 780,
		Page: mygo.PageOptions{Session: session, Untrusted: true},
	})
	home := view.URL()
	page := win.Page()
	page.OnWillNavigate(onlyHome(home))
	if err := page.LoadURL(home); err != nil {
		win.Close()
		return nil, errors.New("无法打开客户端首页")
	}
	return win, nil
}

func onlyHome(home string) func(*mygo.NavigateEvent) {
	return func(e *mygo.NavigateEvent) {
		if e.URL != home {
			e.PreventDefault()
		}
	}
}
