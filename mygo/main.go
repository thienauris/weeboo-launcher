// Weeboo Launcher Trial is a small Go/MyGo version of the Weeboo launcher, to
// find out whether one works on rented cloud PCs. See README.md.
package main

import (
	"embed"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

//go:embed web
var files embed.FS

const (
	appName     = "Weeboo Launcher Trial"
	webviewPage = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
	// slowStart is when a page that has not shown up is reported.
	slowStart = 45 * time.Second
)

var processStart = time.Now()

var windowOptions = mygo.WindowOptions{
	Title: appName, URL: "/",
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
	l := &Launcher{
		http: newHTTP(), urls: env.urls, steam: env.steam, secrets: env.secrets,
		settings: env.settings, hwid: env.hwid,
		wait: 1500 * time.Millisecond, beat: time.Minute,
	}
	app := &App{ready: make(chan struct{}, 1)}
	mygo.Bind(l)
	mygo.Bind(app)
	web, err := fs.Sub(files, "web")
	if err != nil {
		log.Fatal(err)
	}
	mygo.SetFrontend(web)

	var win *mygo.Window
	mygo.App.OnSecondInstance(func([]string, string) {
		if win != nil {
			win.Restore()
			win.Focus()
		}
	})
	mygo.App.WhenReady(func() {
		win = mygo.NewWindow(windowOptions)
		if env.onWindow != nil {
			env.onWindow(win)
		}
		go func() {
			select {
			case <-app.ready:
			case <-time.After(slowStart):
				log.Print("the page has not shown up")
				mygo.Dialog.Error(appName, "Giao diện chưa hiện sau 45 giây. Nếu cửa sổ vẫn trống, hãy cài lại Microsoft Edge WebView2 Runtime rồi mở lại:\n"+webviewPage)
			}
		}()
	})
	// The windows are closed by now. It also runs as Windows shuts down.
	mygo.App.OnQuit(func() {
		done := make(chan struct{})
		go func() { l.Quit(); close(done) }()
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
	title, _ := windows.UTF16PtrFromString(appName)
	const ok = 1
	if r, _ := windows.MessageBox(0, text, title, windows.MB_OKCANCEL|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND); r == ok {
		verb, _ := windows.UTF16PtrFromString("open")
		url, _ := windows.UTF16PtrFromString(webviewPage)
		_ = windows.ShellExecute(0, verb, url, nil, nil, windows.SW_SHOWNORMAL)
	}
}

// environment is what differs between the real launcher and a mock build.
type environment struct {
	urls     endpoints
	steam    steam
	secrets  secrets
	settings electronSettings
	hwid     string
	onWindow func(*mygo.Window)
}
