// The gateway routes requests to already-running pods; it does not place pods.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/gateway"
)

func main() {
	var cfg gateway.Config
	flag.IntVar(&cfg.Port, "port", 8080, "Gateway HTTP port")
	flag.StringVar(&cfg.Namespace, "namespace", "", "Namespace of the backend Service (required)")
	flag.StringVar(&cfg.BackendService, "backend-service", "", "Service whose ready pod endpoints are discovered (required)")
	flag.StringVar(&cfg.KubeContext, "context", "", "Explicit kubeconfig context for local execution; otherwise use in-cluster authentication")
	flag.StringVar(&cfg.Policy, "policy", gateway.RoundRobin, "Routing policy: round_robin | least_queue | weighted")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Print("unexpected positional arguments")
		os.Exit(1)
	}
	if err := cfg.Validate(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	log.Printf("gateway port=%d backend=%s/%s policy=%s", cfg.Port, cfg.Namespace, cfg.BackendService, cfg.Policy)
	if err := gateway.Run(ctx, cfg); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
