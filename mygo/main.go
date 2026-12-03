// Weeboo Launcher Trial is a small Go/MyGo version of the Weeboo launcher, to
// find out whether one works on rented cloud PCs. See README.md.
package main

import (
	"context"
	"embed"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"

	"weeboo-launcher/mygo/wcs"
)

//go:embed web
var files embed.FS

//go:embed icon.png
var trayIcon []byte

const (
	appName     = "Weeboo Launcher Trial" // names the data folder: changing it loses the user's data
	title       = "Weeboo Launcher"       // what the user sees
	webviewPage = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
	// slowStart is when a page that has not shown up is reported.
	slowStart = 45 * time.Second
)

var processStart = time.Now()

var windowOptions = mygo.WindowOptions{
	Title: title, URL: "/",
	Width: 1080, Height: 720, MinWidth: 820, MinHeight: 560,
	Frameless: true, BackgroundColor: "#0b0e14",
}

// App is what the page needs besides the launcher.
type App struct{ ready chan struct{} }

// Ready tells that the page shows, and returns how long that took, in ms.
func (a *App) Ready() int64 {
	ms := time.Since(processStart).Milliseconds()
	select {
	case a.ready <- struct{}{}:
		log.Printf("page ready after %d ms", ms)
	default:
	}
	return ms
}

func main() {
	mygo.App.SetName(appName)
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	logToFile()
	if !mygo.WebViewAvailable() {
		log.Print("WebView2 is missing")
		askForWebView2()
		return
	}

	env := newEnvironment()
	l := newLauncher(env)
	app := &App{ready: make(chan struct{}, 1)}
	mygo.Bind(l)
	mygo.Bind(app)
	web, err := fs.Sub(files, "web")
	if err != nil {
		log.Fatal(err)
	}
	mygo.SetFrontend(web)

	var (
		win              *mygo.Window
		quitting, asking atomic.Bool
	)
	show := func() {
		if win != nil {
			win.Restore()
			win.Show() // it may be hidden in the tray
			win.Focus()
		}
	}
	if l.ask == nil {
		l.ask = func(message, detail string, buttons ...string) int {
			o := mygo.MessageOptions{Type: mygo.MessageWarning, Title: title, Message: message, Detail: detail,
				Buttons: buttons, DefaultButton: len(buttons) - 1, CancelButton: len(buttons) - 1}
			if win.IsVisible() {
				o.Parent = win
			}
			r, err := mygo.Dialog.Message(o)
			if err != nil {
				return len(buttons) - 1
			}
			return r.Button
		}
	}
	if l.notify == nil {
		l.notify = func(text string) {
			_ = mygo.NewNotification(mygo.NotificationOptions{Title: title, Body: text}).Show()
		}
	}
	quit := func() {
		if !asking.CompareAndSwap(false, true) {
			return
		}
		defer asking.Store(false)
		if l.mayQuit() {
			quitting.Store(true)
			mygo.App.Quit()
		}
	}
	mygo.App.OnSecondInstance(func([]string, string) { show() })
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if e.SessionEnding { // no time to ask
			quitting.Store(true)
		}
		if !quitting.Load() {
			e.PreventDefault()
			go quit()
		}
	})
	mygo.App.WhenReady(func() {
		win = mygo.NewWindow(windowOptions)
		var told sync.Once
		win.OnClose(func(e *mygo.CloseEvent) { // the saves still have to be watched
			if quitting.Load() {
				return
			}
			e.PreventDefault()
			win.Hide()
			told.Do(func() {
				go l.notify("Launcher vẫn chạy ở khay hệ thống để tự sao lưu save khi bạn thoát game.")
			})
		})
		win.Page().OnRenderProcessGone(func(reason string) {
			log.Print("the page died: ", reason)
			win.Page().Reload()
		})
		tray, err := mygo.NewTray(mygo.TrayOptions{Icon: trayIcon, ToolTip: title, Menu: mygo.NewMenu([]*mygo.MenuItem{
			{Label: "Mở " + title, Click: func(*mygo.MenuItem, *mygo.Window) { show() }},
			mygo.Separator(),
			{Label: "Thoát", Click: func(*mygo.MenuItem, *mygo.Window) { go quit() }},
		})})
		if err != nil {
			log.Print("tray: ", err)
		} else {
			tray.OnClick(show)
		}
		go l.watch.Run()
		if env.onWindow != nil {
			env.onWindow(win, l)
		}
		go func() {
			select {
			case <-app.ready:
			case <-time.After(slowStart):
				log.Print("the page has not shown up")
				mygo.Dialog.Error(title, "Giao diện chưa hiện sau 45 giây. Nếu cửa sổ vẫn trống, hãy cài lại Microsoft Edge WebView2 Runtime rồi mở lại:\n"+webviewPage)
			}
		}()
	})
	// The windows are closed by now. It also runs as Windows shuts down.
	mygo.App.OnQuit(func() {
		done := make(chan struct{})
		go func() { l.quit(); close(done) }()
		<-done
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// logToFile keeps a log, since a Windows app has no console.
func logToFile() {
	dir, err := mygo.App.Path(mygo.PathLogs)
	if err != nil {
		return
	}
	f, err := os.Create(filepath.Join(dir, "trial.log"))
	if err != nil {
		return
	}
	log.SetOutput(io.MultiWriter(f, os.Stderr))
	log.Printf("%s %s", appName, mygo.App.Version())
}

// askForWebView2 runs without MyGo, which cannot show a page without WebView2.
func askForWebView2() {
	text, _ := windows.UTF16PtrFromString("Máy này thiếu Microsoft Edge WebView2 Runtime nên launcher chưa mở được.\n\nBấm OK để tải bộ cài từ Microsoft, cài xong thì mở lại launcher.")
	caption, _ := windows.UTF16PtrFromString(title)
	const ok = 1
	if r, _ := windows.MessageBox(0, text, caption, windows.MB_OKCANCEL|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND); r == ok {
		verb, _ := windows.UTF16PtrFromString("open")
		url, _ := windows.UTF16PtrFromString(webviewPage)
		_ = windows.ShellExecute(0, verb, url, nil, nil, windows.SW_SHOWNORMAL)
	}
}

// environment is what differs between the real launcher, a mock build and a test.
type environment struct {
	urls     endpoints
	steam    steam
	secrets  secrets
	settings electronSettings
	hwid     string

	store       func(context.Context) wcs.Store
	web         func(context.Context) func(url, file string) ([]byte, error)
	folders     wcs.Folders
	speed       time.Duration // how many times faster the saves wait
	other       func() bool
	lastAccount string
	keepAccount func(string)
	ask         func(message, detail string, buttons ...string) int // nil: a dialog
	notify      func(text string)                                   // nil: a notification
	openURL     func(url string) error
	onWindow    func(*mygo.Window, *Launcher)
}

func newLauncher(env environment) *Launcher {
	ctx, cancel := context.WithCancel(context.Background())
	l := &Launcher{
		http: newHTTP(), urls: env.urls, steam: env.steam, secrets: env.secrets,
		settings: env.settings, hwid: env.hwid, beat: time.Minute,
		other: env.other, ask: env.ask, notify: env.notify, keepAccount: env.keepAccount, openURL: env.openURL, closing: cancel,
		agreed: map[string]bool{}, hidden: env.settings.HiddenApps, lastAccount: env.lastAccount,
		saves: &wcs.Engine{Steam: env.steam, Store: env.store(ctx), Web: env.web(ctx), Folders: env.folders, Ctx: ctx, Speed: env.speed},
	}
	l.watch = &wcs.Watcher{Engine: l.saves, Hidden: l.hiddenApps, Other: env.other, Emit: l.onSave}
	return l
}
