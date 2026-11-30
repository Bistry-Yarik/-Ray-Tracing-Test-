package main

import (
	"bytes"
	_ "embed"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
)

//go:embed index.html
var sceneHTML []byte

//go:embed THIRD-PARTY-NOTICES.txt
var notices []byte

func showError(message string) {
	text, _ := syscall.UTF16PtrFromString(message)
	title, _ := syscall.UTF16PtrFromString("Ray Lab")
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(
		0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), 0x10)
}

func main() {
	runtime.LockOSThread()

	profile, err := os.UserConfigDir()
	if err != nil {
		showError("Не удалось открыть папку профиля Windows.")
		return
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		showError("Не удалось запустить локальную сцену Ray Lab.")
		return
	}
	desktopScene := bytes.Replace(sceneHTML, []byte(`<html lang="ru">`), []byte(`<html lang="ru" data-desktop>`), 1)
	render := makeDesktopRenderer()
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != listener.Addr().String() {
				http.NotFound(w, r)
				return
			}
			if r.URL.Path == "/frame" {
				serveNativeFrame(w, r, render)
				return
			}
			if r.Method != http.MethodGet {
				http.NotFound(w, r)
				return
			}
			switch r.URL.Path {
			case "/":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write(desktopScene)
			case "/licenses.txt":
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = w.Write(notices)
			default:
				http.NotFound(w, r)
			}
		}),
	}
	defer server.Close()
	go server.Serve(listener)

	window := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  filepath.Join(profile, "Ray Lab", "DesktopProfile"),
		WindowOptions: webview2.WindowOptions{
			Title:  "Ray Lab",
			Width:  960,
			Height: 680,
			Center: true,
		},
	})
	if window == nil {
		showError("Не удалось открыть Ray Lab. Проверьте, что установлен Microsoft Edge WebView2 Runtime.")
		return
	}
	defer window.Destroy()
	window.Navigate("http://" + listener.Addr().String() + "/")
	window.Run()
}
