package mockinference

import (
	"fmt"
	"github.com/Dhiraj1729/GpuNodeSelector/internal/simulation"
	"strconv"
)

// SimulationConfig keeps the backend constructor compatible with shared settings.
type SimulationConfig = simulation.Config

func DefaultSimulation() SimulationConfig { return simulation.Default() }

type Config struct {
	Port       int
	Devices    string
	Simulation *SimulationConfig
}

func ParseConfig(port, devices string) (Config, error) {
	if port == "" {
		port = "8080"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return Config{}, fmt.Errorf("PORT must be an integer from 1 to 65535")
	}
	return Config{Port: n, Devices: devices}, nil
}

// ParseEnvironment reads settings once and accepts an injected lookup for tests.
func ParseEnvironment(getenv func(string) string) (Config, error) {
	cfg, err := ParseConfig(getenv("PORT"), getenv("FAKE_GPU_DEVICES"))
	if err != nil {
		return Config{}, err
	}
	sim := DefaultSimulation()
	for _, field := range []struct {
		name  string
		value *int
	}{
		{"SIM_CONCURRENCY", &sim.Concurrency},
		{"SIM_QUEUE_CAPACITY", &sim.QueueCapacity},
		{"SIM_BASE_DELAY_MS", &sim.BaseDelayMS},
		{"SIM_WORK_UNIT_DELAY_MS", &sim.WorkUnitDelayMS},
		{"SIM_MAX_WORK_UNITS", &sim.MaxWorkUnits},
	} {
		if raw := getenv(field.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return Config{}, fmt.Errorf("%s must be an integer", field.name)
			}
			*field.value = n
		}
	}
	if err := sim.Validate(); err != nil {
		return Config{}, err
	}
	cfg.Simulation = &sim
	return cfg, nil
}
