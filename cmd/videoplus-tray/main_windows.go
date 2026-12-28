// Command videoplus-tray is the Windows desktop app: an icon next to the clock
// that opens Video Plus in its own window. The server itself runs as a service, so closing the icon does not stop it.
package main

import (
	_ "embed"
	"net/http"
	"os"
	"slices"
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
	open := systray.AddMenuItem("Open Video Plus", "Open in its own window")
	browser := systray.AddMenuItem("Open in browser", "")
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
	// Started by the person rather than at sign-in, so show the window.
	if !slices.Contains(os.Args[1:], "-background") {
		go func() {
			for range 30 { // the server may still be starting
				if r, err := client.Get(address + "/api/status"); err == nil {
					r.Body.Close()
					break
				}
				time.Sleep(time.Second)
			}
			window()
		}()
	}
	for {
		select {
		case <-open.ClickedCh:
			window()
		case <-browser.ClickedCh:
			launch("open", address, "")
		case <-restart.ClickedCh:
			launch("runas", "cmd.exe", "/c net stop VideoPlus & net start VideoPlus")
		case <-quit.ClickedCh:
			systray.Quit()
			return
		}
	}
}

// window opens Edge without tabs or an address bar. Every supported Windows has
// Edge, and the default browser is used if it was removed.
func window() {
	if launch("open", "msedge.exe", "--app="+address) != nil {
		launch("open", address, "")
	}
}

func launch(verb, file, args string) error {
	v, _ := windows.UTF16PtrFromString(verb)
	f, _ := windows.UTF16PtrFromString(file)
	a, _ := windows.UTF16PtrFromString(args)
	show := int32(windows.SW_SHOWNORMAL)
	if verb == "runas" {
		show = windows.SW_HIDE
	}
	return windows.ShellExecute(0, v, f, a, nil, show)
}
