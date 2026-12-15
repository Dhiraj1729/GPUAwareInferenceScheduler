package main

import (
	"context"
	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	cfg, err := mockinference.ParseEnvironment(os.Getenv)
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	log.Printf("CPU-only mock inference listening on port %d; simulation=%+v", cfg.Port, *cfg.Simulation)
	if err := mockinference.Run(ctx, cfg); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
