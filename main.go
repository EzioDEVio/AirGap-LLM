// AirGap-LLM — a portable, offline-first LLM workstation that lives on a USB drive.
//
// One small binary per OS sits on the stick next to a data/ folder. It serves a
// local web UI (127.0.0.1 only) where you browse Hugging Face GGUF models, get
// fit/speed advice for the current PC, download models and inference engines,
// run several models at once and chat with them — without leaving the UI.
package main

import (
	"embed"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

var version = "0.1.0-dev"

//go:embed web
var webFS embed.FS

func main() {
	port := flag.Int("port", 8765, "port for the local UI (binds 127.0.0.1 only)")
	noBrowser := flag.Bool("no-browser", false, "do not open the browser automatically")
	dataFlag := flag.String("data", "", "data folder (default: <folder of this program>/data)")
	rootFlag := flag.String("root", "", "drive folder AirGap-LLM lives in (default: folder of this program)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("AirGap-LLM", version)
		return
	}

	exe, err := os.Executable()
	if err != nil {
		fatal("cannot locate program: %v", err)
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	root := filepath.Dir(exe)
	if *rootFlag != "" {
		root, _ = filepath.Abs(*rootFlag)
	}
	dataDir := *dataFlag
	if dataDir == "" {
		dataDir = filepath.Join(root, "data")
	}

	app, err := NewApp(root, dataDir)
	if err != nil {
		fatal("startup failed: %v", err)
	}

	var ln net.Listener
	p := *port
	for i := 0; i < 25; i++ {
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			break
		}
		p++
	}
	if ln == nil {
		fatal("no free port near %d: %v", *port, err)
	}
	app.port = p
	url := fmt.Sprintf("http://127.0.0.1:%d/", p)

	fmt.Println("==============================================")
	fmt.Println("  AirGap-LLM", version)
	fmt.Println("  UI:    ", url)
	fmt.Println("  Data:  ", dataDir)
	fmt.Println("  Keep this window open. Close it (or press")
	fmt.Println("  Ctrl+C) to stop AirGap-LLM and all models.")
	fmt.Println("==============================================")

	srv := &http.Server{Handler: app.routes(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			fatal("server error: %v", err)
		}
	}()
	if !*noBrowser {
		go func() {
			time.Sleep(400 * time.Millisecond)
			openBrowser(url)
		}()
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
	case <-app.quit:
	}
	fmt.Println("Shutting down: stopping models and downloads...")
	app.Shutdown()
	_ = srv.Close()
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "ERROR: "+format+"\n", a...)
	if isWindowsDoubleClick() {
		fmt.Fprintln(os.Stderr, "Press Enter to close.")
		fmt.Scanln()
	}
	os.Exit(1)
}
