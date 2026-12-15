// Package gateway discovers ready inference pods and forwards requests directly.
package gateway

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

const maxEndpoints = 256

type Endpoint struct {
	Namespace string
	PodName   string
	PodUID    types.UID
	Address   string
	Port      int32
}

// ID includes pod incarnation and network identity; replacement pods must not
// inherit routing state from a previous pod with the same name.
func (e Endpoint) ID() string {
	return e.Namespace + "/" + e.PodName + "/" + string(e.PodUID) + "@" + net.JoinHostPort(e.Address, strconv.Itoa(int(e.Port)))
}

func (e Endpoint) URL() string {
	return "http://" + net.JoinHostPort(e.Address, strconv.Itoa(int(e.Port)))
}

// SliceLister is supplied by DiscoveryV1().EndpointSlices(namespace). Only list
// permission in the backend namespace is needed; no Pod, Node or Service writes.
type SliceLister interface {
	List(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error)
}

type DiscoveryConfig struct {
	Namespace       string
	Service         string
	RefreshInterval time.Duration
	MaxAge          time.Duration
	ListTimeout     time.Duration
}

func DefaultDiscoveryConfig(namespace, service string) DiscoveryConfig {
	return DiscoveryConfig{Namespace: namespace, Service: service, RefreshInterval: time.Second, MaxAge: 5 * time.Second, ListTimeout: 2 * time.Second}
}

func (c DiscoveryConfig) validate() error {
	if len(validation.IsDNS1123Label(c.Namespace)) != 0 || len(validation.IsDNS1035Label(c.Service)) != 0 {
		return fmt.Errorf("a valid backend namespace and Service name are required")
	}
	if c.RefreshInterval <= 0 || c.MaxAge <= c.RefreshInterval || c.ListTimeout <= 0 || c.ListTimeout >= c.MaxAge {
		return fmt.Errorf("discovery intervals must be positive; max age must exceed refresh interval and list timeout")
	}
	return nil
}

type Discovery struct {
	lister      SliceLister
	cfg         DiscoveryConfig
	refreshMu   sync.Mutex // Serializes refresh waves, including explicit refreshes.
	mu          sync.RWMutex
	endpoints   []Endpoint
	lastSuccess time.Time
	closed      bool
	now         func() time.Time
}

func NewDiscovery(lister SliceLister, cfg DiscoveryConfig) (*Discovery, error) {
	if lister == nil {
		return nil, fmt.Errorf("EndpointSlice lister is required")
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &Discovery{lister: lister, cfg: cfg, now: time.Now}, nil
}

// Refresh commits only a complete successful list. Failed/partial lists retain
// the previous snapshot only until its original expiry; errors never renew it.
func (d *Discovery) Refresh(ctx context.Context) error {
	d.refreshMu.Lock()
	defer d.refreshMu.Unlock()
	d.mu.RLock()
	closed := d.closed
	d.mu.RUnlock()
	if closed {
		return fmt.Errorf("discovery is stopped")
	}
	ctx, cancel := context.WithTimeout(ctx, d.cfg.ListTimeout)
	defer cancel()
	options := metav1.ListOptions{LabelSelector: labels.Set{discoveryv1.LabelServiceName: d.cfg.Service}.AsSelector().String(), Limit: 100}
	byPod := map[types.UID]Endpoint{}
	for page := 0; ; page++ {
		if page == 16 {
			return fmt.Errorf("EndpointSlice list exceeds 16 pages")
		}
		result, err := d.lister.List(ctx, options)
		if err != nil {
			return fmt.Errorf("list backend EndpointSlices: %w", err)
		}
		if result == nil {
			return fmt.Errorf("nil EndpointSlice list")
		}
		for _, slice := range result.Items {
			for _, endpoint := range endpointsFromSlice(slice, d.cfg) {
				prior, exists := byPod[endpoint.PodUID]
				// Canonical IPv4 sorts before IPv6. Select one address per pod,
				// consistently across slice/list order changes; never retry POSTs
				// against another address after dispatch.
				if !exists || compareEndpoints(endpoint, prior) < 0 {
					byPod[endpoint.PodUID] = endpoint
				}
				if len(byPod) > maxEndpoints {
					return fmt.Errorf("backend pool exceeds %d pods", maxEndpoints)
				}
			}
		}
		if result.Continue == "" {
			break
		}
		options.Continue = result.Continue
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	endpoints := make([]Endpoint, 0, len(byPod))
	for _, endpoint := range byPod {
		endpoints = append(endpoints, endpoint)
	}
	slices.SortFunc(endpoints, compareEndpoints)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("discovery is stopped")
	}
	d.endpoints, d.lastSuccess = endpoints, d.now()
	return nil
}

func compareEndpoints(a, b Endpoint) int {
	if n := compareString(a.Namespace+"/"+a.PodName+"/"+string(a.PodUID), b.Namespace+"/"+b.PodName+"/"+string(b.PodUID)); n != 0 {
		return n
	}
	if n := netip.MustParseAddr(a.Address).Compare(netip.MustParseAddr(b.Address)); n != 0 {
		return n
	}
	return int(a.Port) - int(b.Port)
}

func compareString(a, b string) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func endpointsFromSlice(slice discoveryv1.EndpointSlice, cfg DiscoveryConfig) []Endpoint {
	if slice.Namespace != cfg.Namespace || slice.Labels[discoveryv1.LabelServiceName] != cfg.Service || (slice.AddressType != discoveryv1.AddressTypeIPv4 && slice.AddressType != discoveryv1.AddressTypeIPv6) {
		return nil
	}
	var port int32
	for _, p := range slice.Ports {
		if p.Name == nil || *p.Name != "http" {
			continue
		}
		if port != 0 || p.Port == nil || *p.Port < 1 || *p.Port > 65535 || (p.Protocol != nil && *p.Protocol != corev1.ProtocolTCP) {
			return nil
		}
		port = *p.Port
	}
	if port == 0 {
		return nil
	}
	var result []Endpoint
	for _, e := range slice.Endpoints {
		if e.Conditions.Ready == nil || !*e.Conditions.Ready || (e.Conditions.Terminating != nil && *e.Conditions.Terminating) || (e.Conditions.Serving != nil && !*e.Conditions.Serving) {
			continue
		}
		ref := e.TargetRef
		if ref == nil || ref.Kind != "Pod" || (ref.APIVersion != "" && ref.APIVersion != "v1") || ref.UID == "" || len(validation.IsDNS1123Subdomain(ref.Name)) != 0 || (ref.Namespace != "" && ref.Namespace != cfg.Namespace) {
			continue
		}
		for _, raw := range e.Addresses {
			ip, err := netip.ParseAddr(raw)
			if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.Is4In6() || (slice.AddressType == discoveryv1.AddressTypeIPv4) != ip.Is4() {
				continue
			}
			result = append(result, Endpoint{Namespace: cfg.Namespace, PodName: ref.Name, PodUID: ref.UID, Address: ip.String(), Port: port})
		}
	}
	return result
}

func (d *Discovery) Endpoints() []Endpoint {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || d.lastSuccess.IsZero() || d.now().Sub(d.lastSuccess) >= d.cfg.MaxAge {
		return nil
	}
	return slices.Clone(d.endpoints)
}

func (d *Discovery) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	d.endpoints = nil
}

// Run makes one bounded list at a time, including an immediate initial refresh.
// An API outage leaves the process live but readiness fails after snapshot expiry.
func (d *Discovery) Run(ctx context.Context) {
	defer d.stop()
	ticker := time.NewTicker(d.cfg.RefreshInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := d.Refresh(ctx); err != nil && ctx.Err() == nil {
			log.Printf("gateway discovery: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
