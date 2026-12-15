package workload

import (
	"reflect"
	"testing"

	ai "github.com/Dhiraj1729/GpuNodeSelector/api/v1alpha1"
	"github.com/Dhiraj1729/GpuNodeSelector/internal/mockinference"
	"k8s.io/utils/ptr"
)

func TestSimulationTranslation(t *testing.T) {
	for _, settings := range []*ai.SimulationSettings{
		nil, {},
		{Concurrency: ptr.To(int32(4)), QueueCapacity: ptr.To(int32(0)), BaseDelayMS: ptr.To(int32(0)), WorkUnitDelayMS: ptr.To(int32(0)), MaxWorkUnits: ptr.To(int32(2))},
	} {
		w := sample()
		w.Spec.Simulation = settings
		before := w.DeepCopy()
		d, err := Deployment(w)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, w) {
			t.Fatal("simulation mutated input")
		}
		env := map[string]string{}
		for _, e := range d.Spec.Template.Spec.Containers[0].Env {
			env[e.Name] = e.Value
		}
		cfg, err := mockinference.ParseEnvironment(func(key string) string { return env[key] })
		if err != nil {
			t.Fatal(err)
		}
		want := mockinference.DefaultSimulation()
		if settings != nil && settings.Concurrency != nil {
			want = mockinference.SimulationConfig{Concurrency: 4, MaxWorkUnits: 2}
		}
		if *cfg.Simulation != want {
			t.Fatalf("settings lost: %v %+v", env, cfg.Simulation)
		}
		if settings == nil && len(env) != 1 {
			t.Fatal("injected mock configuration into arbitrary workload")
		}
		if settings != nil && len(env) != 6 {
			t.Fatal("simulation environment incomplete")
		}
	}
	for _, settings := range []*ai.SimulationSettings{
		{Concurrency: ptr.To(int32(0))}, {Concurrency: ptr.To(int32(257))},
		{QueueCapacity: ptr.To(int32(-1))}, {QueueCapacity: ptr.To(int32(4097))},
		{BaseDelayMS: ptr.To(int32(-1))}, {BaseDelayMS: ptr.To(int32(1001))},
		{WorkUnitDelayMS: ptr.To(int32(-1))}, {WorkUnitDelayMS: ptr.To(int32(21))},
		{MaxWorkUnits: ptr.To(int32(0))}, {MaxWorkUnits: ptr.To(int32(257))},
	} {
		w := sample()
		w.Spec.Simulation = settings
		if _, err := Deployment(w); err == nil {
			t.Fatalf("accepted invalid simulation %+v", settings)
		}
		if _, err := Service(w); err == nil {
			t.Fatal("service validation skipped invalid simulation")
		}
	}
}
