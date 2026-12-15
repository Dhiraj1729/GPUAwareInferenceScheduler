package gateway

import (
	"context"
	"fmt"
	"net"
	"time"

	discoveryclient "k8s.io/client-go/kubernetes/typed/discovery/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

type Config struct {
	Port           int
	Namespace      string
	BackendService string
	KubeContext    string
	Policy         string
}

func (c Config) Validate() error {
	if err := validatePolicy(c.Policy); err != nil {
		return err
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("port must be from 1 to 65535")
	}
	return DefaultDiscoveryConfig(c.Namespace, c.BackendService).validate()
}

func kubeConfig(kubeContext string) (*rest.Config, error) {
	if kubeContext != "" {
		return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{CurrentContext: kubeContext}).ClientConfig()
	}
	// Never silently use the host's current context (which may be another
	// project). Local execution must name --context; pods use in-cluster auth.
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("in-cluster configuration unavailable; local execution requires an explicit --context: %w", err)
	}
	return cfg, nil
}

func Run(ctx context.Context, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	kube, err := kubeConfig(cfg.KubeContext)
	if err != nil {
		return err
	}
	kube.Timeout = 2 * time.Second
	kubeHTTP, err := rest.HTTPClientFor(kube)
	if err != nil {
		return fmt.Errorf("Kubernetes HTTP client: %w", err)
	}
	defer kubeHTTP.CloseIdleConnections()
	client, err := discoveryclient.NewForConfigAndClient(kube, kubeHTTP)
	if err != nil {
		return fmt.Errorf("discovery client: %w", err)
	}
	discovery, err := NewDiscovery(client.EndpointSlices(cfg.Namespace), DefaultDiscoveryConfig(cfg.Namespace, cfg.BackendService))
	if err != nil {
		return err
	}
	serverCfg := DefaultServerConfig()
	if cfg.Policy != "" {
		serverCfg.Policy = cfg.Policy
	}
	server, err := NewServer(discovery, serverCfg)
	if err != nil {
		return err
	}
	defer server.Close()
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		return fmt.Errorf("gateway listen: %w", err)
	}
	pollCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); discovery.Run(pollCtx) }()
	err = server.Serve(ctx, listener)
	cancel()
	<-done
	return err
}
