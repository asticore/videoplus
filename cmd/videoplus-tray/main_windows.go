// Command videoplus-tray is the small icon next to the Windows clock. The
// server itself runs as a service, so closing the icon does not stop it.
package main

import (
	_ "embed"
	"net/http"
	"time"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
)

const address = "http://localhost:8990"

//go:embed icon.ico
var icon []byte

func main() { systray.Run(ready, nil) }

func ready() {
	systray.SetIcon(icon)
	systray.SetTooltip("Video Plus")
	open := systray.AddMenuItem("Open Video Plus", "Open the web app")
	state := systray.AddMenuItem("Checking…", "")
	state.Disable()
	systray.AddSeparator()
	restart := systray.AddMenuItem("Restart server", "Windows asks for permission first")
	quit := systray.AddMenuItem("Hide this icon", "The server keeps running")

	client := http.Client{Timeout: 3 * time.Second}
	check := func() {
		text := "Server is not running"
		if r, err := client.Get(address + "/api/status"); err == nil {
			r.Body.Close()
			text = "Server is running"
		}
		state.SetTitle(text)
	}
	go func() {
		for ; ; time.Sleep(15 * time.Second) {
			check()
		}
	}()
	for {
		select {
		case <-open.ClickedCh:
			launch("open", address, "")
		case <-restart.ClickedCh:
			launch("runas", "cmd.exe", "/c net stop VideoPlus & net start VideoPlus")
		case <-quit.ClickedCh:
			systray.Quit()
			return
		}
	}
}

func launch(verb, file, args string) {
	v, _ := windows.UTF16PtrFromString(verb)
	f, _ := windows.UTF16PtrFromString(file)
	a, _ := windows.UTF16PtrFromString(args)
	show := int32(windows.SW_SHOWNORMAL)
	if verb == "runas" {
		show = windows.SW_HIDE
	}
	_ = windows.ShellExecute(0, v, f, a, nil, show)
}
