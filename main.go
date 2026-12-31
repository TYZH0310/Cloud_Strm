package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"cloudstrm/internal/app"
	"cloudstrm/internal/quark"
	"cloudstrm/internal/store"
	"cloudstrm/internal/syncer"
)

func main() {
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("[cloudstrm] ")
	if err := run(); err != nil {
		log.Fatalf("启动失败: %v", err)
	}
}

func run() error {
	dataDir := os.Getenv("CLOUDSTRM_DATA_DIR")
	if dataDir == "" {
		dataDir = "./data"
	}
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return fmt.Errorf("解析数据目录: %w", err)
	}
	addr := os.Getenv("CLOUDSTRM_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	stateStore, err := store.New(absData)
	if err != nil {
		return err
	}
	qc := quark.New(stateStore)
	manager := syncer.NewManager(stateStore, qc, absData, nil)
	scheduler := syncer.NewScheduler(manager, stateStore, nil)
	scheduler.Reload()
	srv, err := app.NewServer(app.Options{
		Version:   app.Version,
		DataDir:   absData,
		Store:     stateStore,
		Quark:     qc,
		Manager:   manager,
		Scheduler: scheduler,
	})
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", addr, err)
	}
	scheduler.Start()
	log.Printf("Cloud STRM %s 已启动，监听 %s，数据目录 %s", app.Version, ln.Addr().String(), absData)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.Serve(ln)
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		log.Printf("正在优雅关闭…")
	case serveErr = <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			log.Printf("HTTP 服务异常退出: %v", serveErr)
		}
	}
	stop()
	scheduler.Stop()
	manager.Stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		_ = httpServer.Close()
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	log.Printf("已停止")
	return nil
}
