package gateway

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"
)

type listFunc func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error)

func (f listFunc) List(ctx context.Context, options metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
	return f(ctx, options)
}

func sliceFixture() *discoveryv1.EndpointSlice {
	return &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Name: "mock-a", Namespace: "models", Labels: map[string]string{discoveryv1.LabelServiceName: "mock"}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Name: ptr.To("http"), Port: ptr.To(int32(8080)), Protocol: ptr.To(corev1.ProtocolTCP)}},
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.2"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}, TargetRef: &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: "models", Name: "pod-a", UID: "uid-a"}}},
	}
}

func mustDiscovery(t *testing.T, lister SliceLister) *Discovery {
	t.Helper()
	d, err := NewDiscovery(lister, DefaultDiscoveryConfig("models", "mock"))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func refresh(t *testing.T, d *Discovery) {
	t.Helper()
	if err := d.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryReadyEndpointFilters(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*discoveryv1.EndpointSlice)
		want int
	}{
		{"ready", func(s *discoveryv1.EndpointSlice) {}, 1},
		{"nil-protocol-default-tcp", func(s *discoveryv1.EndpointSlice) { s.Ports[0].Protocol = nil }, 1},
		{"implicit-pod-namespace", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].TargetRef.Namespace = "" }, 1},
		{"wrong-namespace", func(s *discoveryv1.EndpointSlice) { s.Namespace = "other" }, 0},
		{"wrong-service", func(s *discoveryv1.EndpointSlice) { s.Labels[discoveryv1.LabelServiceName] = "other" }, 0},
		{"unknown-ready", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].Conditions.Ready = nil }, 0},
		{"not-ready", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].Conditions.Ready = ptr.To(false) }, 0},
		{"terminating", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].Conditions.Terminating = ptr.To(true) }, 0},
		{"not-serving", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].Conditions.Serving = ptr.To(false) }, 0},
		{"no-target", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].TargetRef = nil }, 0},
		{"non-pod", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].TargetRef.Kind = "Service" }, 0},
		{"other-api", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].TargetRef.APIVersion = "other/v1" }, 0},
		{"foreign-pod-namespace", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].TargetRef.Namespace = "other" }, 0},
		{"missing-uid", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].TargetRef.UID = "" }, 0},
		{"invalid-pod-name", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].TargetRef.Name = "bad/name" }, 0},
		{"missing-port", func(s *discoveryv1.EndpointSlice) { s.Ports = nil }, 0},
		{"wrong-port-name", func(s *discoveryv1.EndpointSlice) { s.Ports[0].Name = ptr.To("metrics") }, 0},
		{"nil-port", func(s *discoveryv1.EndpointSlice) { s.Ports[0].Port = nil }, 0},
		{"zero-port", func(s *discoveryv1.EndpointSlice) { s.Ports[0].Port = ptr.To(int32(0)) }, 0},
		{"large-port", func(s *discoveryv1.EndpointSlice) { s.Ports[0].Port = ptr.To(int32(65536)) }, 0},
		{"udp", func(s *discoveryv1.EndpointSlice) { s.Ports[0].Protocol = ptr.To(corev1.ProtocolUDP) }, 0},
		{"ambiguous-port", func(s *discoveryv1.EndpointSlice) { s.Ports = append(s.Ports, s.Ports[0]) }, 0},
		{"fqdn", func(s *discoveryv1.EndpointSlice) {
			s.AddressType = discoveryv1.AddressTypeFQDN
			s.Endpoints[0].Addresses = []string{"mock.models.svc"}
		}, 0},
		{"invalid-address", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].Addresses = []string{"bad-address"} }, 0},
		{"wrong-family", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].Addresses = []string{"2001:db8::1"} }, 0},
		{"unspecified", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].Addresses = []string{"0.0.0.0"} }, 0},
		{"multicast", func(s *discoveryv1.EndpointSlice) { s.Endpoints[0].Addresses = []string{"224.0.0.1"} }, 0},
		{"mapped-v4", func(s *discoveryv1.EndpointSlice) {
			s.AddressType = discoveryv1.AddressTypeIPv6
			s.Endpoints[0].Addresses = []string{"::ffff:10.0.0.1"}
		}, 0},
		{"zoned-v6", func(s *discoveryv1.EndpointSlice) {
			s.AddressType = discoveryv1.AddressTypeIPv6
			s.Endpoints[0].Addresses = []string{"fe80::1%lo0"}
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slice := sliceFixture()
			tc.edit(slice)
			// This intentionally unfiltered lister also verifies defensive scoping
			// when a fake or misbehaving client ignores namespace/label filters.
			d := mustDiscovery(t, listFunc(func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
				return &discoveryv1.EndpointSliceList{Items: []discoveryv1.EndpointSlice{*slice}}, nil
			}))
			refresh(t, d)
			if got := len(d.Endpoints()); got != tc.want {
				t.Fatalf("got %d endpoints; want %d", got, tc.want)
			}
		})
	}
}

func TestDiscoveryMembershipAndIdentity(t *testing.T) {
	ctx := context.Background()
	a := sliceFixture()
	client := fake.NewClientset(a)
	slices := client.DiscoveryV1().EndpointSlices("models")
	d := mustDiscovery(t, slices)
	refresh(t, d)
	first := d.Endpoints()[0]
	copy := d.Endpoints()
	copy[0].Address = "changed"
	if d.Endpoints()[0] != first {
		t.Fatal("snapshot exposed shared mutable state")
	}
	b := sliceFixture()
	b.Name = "mock-b"
	b.Endpoints[0].TargetRef.Name = "pod-b"
	b.Endpoints[0].TargetRef.UID = "uid-b"
	b.Endpoints[0].Addresses = []string{"10.0.0.3"}
	if _, err := slices.Create(ctx, b, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	foreign := sliceFixture()
	foreign.Name = "foreign"
	foreign.Labels[discoveryv1.LabelServiceName] = "other"
	if _, err := slices.Create(ctx, foreign, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	refresh(t, d)
	if got := d.Endpoints(); len(got) != 2 || got[0] != first || got[1].PodName != "pod-b" {
		t.Fatalf("membership/order: %+v", got)
	}
	a.Endpoints[0].Conditions.Ready = ptr.To(false)
	if _, err := slices.Update(ctx, a, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	refresh(t, d)
	if got := d.Endpoints(); len(got) != 1 || got[0].PodName != "pod-b" {
		t.Fatalf("unready endpoint retained: %+v", got)
	}
	a.Endpoints[0].Conditions.Ready = ptr.To(true)
	a.Endpoints[0].TargetRef.UID = "replacement"
	a.Endpoints[0].Addresses = []string{"10.0.0.4"}
	if _, err := slices.Update(ctx, a, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	refresh(t, d)
	if got := d.Endpoints()[0]; got.ID() == first.ID() || got.PodUID != "replacement" {
		t.Fatalf("replacement identity reused: %+v", got)
	}
	for _, name := range []string{"mock-a", "mock-b"} {
		if err := slices.Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	refresh(t, d)
	if len(d.Endpoints()) != 0 {
		t.Fatal("removed endpoints retained")
	}
}

func TestDualStackDeduplication(t *testing.T) {
	v4, v6 := sliceFixture(), sliceFixture()
	v6.Name = "mock-v6"
	v6.AddressType = discoveryv1.AddressTypeIPv6
	v6.Endpoints[0].Addresses = []string{"2001:db8::2", "2001:0db8:0:0:0:0:0:2"}
	items := []discoveryv1.EndpointSlice{*v6, *v4, *v4}
	d := mustDiscovery(t, listFunc(func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
		return &discoveryv1.EndpointSliceList{Items: items}, nil
	}))
	refresh(t, d)
	if got := d.Endpoints(); len(got) != 1 || got[0].URL() != "http://10.0.0.2:8080" {
		t.Fatalf("dual-stack duplication: %+v", got)
	}
	items = []discoveryv1.EndpointSlice{*v4, *v6}
	refresh(t, d)
	if d.Endpoints()[0].Address != "10.0.0.2" {
		t.Fatal("slice order changed address selection")
	}
	items = []discoveryv1.EndpointSlice{*v6}
	refresh(t, d)
	if got := d.Endpoints(); len(got) != 1 || got[0].URL() != "http://[2001:db8::2]:8080" {
		t.Fatalf("IPv6 normalization: %+v", got)
	}
}

func TestDiscoveryExpiryAndRecovery(t *testing.T) {
	now := time.Now()
	fail := false
	items := []discoveryv1.EndpointSlice{*sliceFixture()}
	d := mustDiscovery(t, listFunc(func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
		if fail {
			return nil, errors.New("API unavailable")
		}
		return &discoveryv1.EndpointSliceList{Items: items}, nil
	}))
	d.now = func() time.Time { return now }
	if len(d.Endpoints()) != 0 {
		t.Fatal("ready before first successful list")
	}
	refresh(t, d)
	fail = true
	now = now.Add(4 * time.Second)
	if err := d.Refresh(context.Background()); err == nil {
		t.Fatal("API failure swallowed")
	}
	if len(d.Endpoints()) != 1 {
		t.Fatal("fresh snapshot prematurely discarded")
	}
	now = now.Add(time.Second)
	if len(d.Endpoints()) != 0 {
		t.Fatal("API failure renewed stale snapshot")
	}
	fail = false
	refresh(t, d)
	if len(d.Endpoints()) != 1 {
		t.Fatal("discovery did not recover")
	}
	items = nil
	refresh(t, d)
	if len(d.Endpoints()) != 0 {
		t.Fatal("successful empty list must immediately remove all endpoints")
	}
}

func TestDiscoveryPaginationAndBounds(t *testing.T) {
	page := 0
	failSecond := false
	d := mustDiscovery(t, listFunc(func(_ context.Context, opts metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
		if opts.LabelSelector != "kubernetes.io/service-name=mock" || opts.Limit != 100 {
			t.Fatalf("unscoped list: %+v", opts)
		}
		page++
		if opts.Continue == "" {
			return &discoveryv1.EndpointSliceList{ListMeta: metav1.ListMeta{Continue: "next"}, Items: []discoveryv1.EndpointSlice{*sliceFixture()}}, nil
		}
		if opts.Continue != "next" {
			t.Fatal("wrong continuation token")
		}
		if failSecond {
			return nil, errors.New("second page failed")
		}
		b := sliceFixture()
		b.Endpoints[0].TargetRef.Name = "pod-b"
		b.Endpoints[0].TargetRef.UID = "uid-b"
		return &discoveryv1.EndpointSliceList{Items: []discoveryv1.EndpointSlice{*b}}, nil
	}))
	refresh(t, d)
	if page != 2 || len(d.Endpoints()) != 2 {
		t.Fatal("pagination incomplete")
	}
	failSecond = true
	if err := d.Refresh(context.Background()); err == nil || len(d.Endpoints()) != 2 {
		t.Fatal("partial failed list committed")
	}
	d = mustDiscovery(t, listFunc(func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
		s := sliceFixture()
		e := s.Endpoints[0]
		s.Endpoints = nil
		for i := 0; i <= maxEndpoints; i++ {
			next := e
			ref := *e.TargetRef
			ref.UID = types.UID(fmt.Sprint(i))
			next.TargetRef = &ref
			s.Endpoints = append(s.Endpoints, next)
		}
		return &discoveryv1.EndpointSliceList{Items: []discoveryv1.EndpointSlice{*s}}, nil
	}))
	if err := d.Refresh(context.Background()); err == nil || len(d.Endpoints()) != 0 {
		t.Fatal("oversized backend pool accepted")
	}
	page = 0
	d = mustDiscovery(t, listFunc(func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
		page++
		return &discoveryv1.EndpointSliceList{ListMeta: metav1.ListMeta{Continue: "loop"}}, nil
	}))
	if err := d.Refresh(context.Background()); err == nil || page != 16 {
		t.Fatalf("unbounded pagination: calls=%d err=%v", page, err)
	}
}

func TestDiscoveryPollLifecycleAndTimeout(t *testing.T) {
	cfg := DefaultDiscoveryConfig("models", "mock")
	cfg.RefreshInterval = 5 * time.Millisecond
	cfg.ListTimeout = 20 * time.Millisecond
	cfg.MaxAge = 100 * time.Millisecond
	var active, maxActive, calls atomic.Int32
	d, err := NewDiscovery(listFunc(func(ctx context.Context, _ metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
		n := active.Add(1)
		defer active.Add(-1)
		calls.Add(1)
		for old := maxActive.Load(); n > old && !maxActive.CompareAndSwap(old, n); old = maxActive.Load() {
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); d.Run(ctx) }()
	deadline := time.Now().Add(time.Second)
	for calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("poller did not stop")
	}
	if calls.Load() < 2 || maxActive.Load() != 1 || active.Load() != 0 || len(d.Endpoints()) != 0 {
		t.Fatalf("overlapping/leaked polls: calls=%d max=%d", calls.Load(), maxActive.Load())
	}
	before := calls.Load()
	if err := d.Refresh(context.Background()); err == nil || calls.Load() != before {
		t.Fatal("stopped discovery refreshed")
	}
}

func TestConcurrentDiscoverySnapshots(t *testing.T) {
	d := mustDiscovery(t, listFunc(func(context.Context, metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
		return &discoveryv1.EndpointSliceList{Items: []discoveryv1.EndpointSlice{*sliceFixture()}}, nil
	}))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				snapshot := d.Endpoints()
				if len(snapshot) > 0 {
					snapshot[0].Address = "caller mutation"
				}
			}
		}()
	}
	for i := 0; i < 20; i++ {
		refresh(t, d)
	}
	wg.Wait()
	if d.Endpoints()[0].Address != "10.0.0.2" {
		t.Fatal("concurrent snapshot mutation escaped")
	}
}
