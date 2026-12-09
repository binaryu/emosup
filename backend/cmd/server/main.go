package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"emosup/backend/internal/app"
	"emosup/backend/internal/version"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "-version", "--version", "-v":
			log.Printf("emosup %s", version.Version)
			return
		}
	}

	application, err := app.New()
	if err != nil {
		log.Fatalf("bootstrap app failed: %v", err)
	}

	log.Printf("emosup %s starting", version.Version)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	next, err := application.Run(ctx)
	if err != nil {
		log.Fatalf("run server failed: %v", err)
	}
	if next != "" && ctx.Err() == nil {
		stop()
		if err := syscall.Exec(next, os.Args, os.Environ()); err != nil {
			log.Fatalf("upgrade: start installed server: %v", err)
		}
	}
}
