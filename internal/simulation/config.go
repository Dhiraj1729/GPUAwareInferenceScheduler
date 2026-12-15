// Package simulation defines shared CPU-only mock work settings.
package simulation

import (
	"fmt"
	"time"
)

// Config controls CPU-only simulated work, never physical GPU use.
type Config struct {
	Concurrency     int
	QueueCapacity   int
	BaseDelayMS     int
	WorkUnitDelayMS int
	MaxWorkUnits    int
}

func Default() Config {
	return Config{Concurrency: 2, QueueCapacity: 16, BaseDelayMS: 10, WorkUnitDelayMS: 1, MaxWorkUnits: 256}
}

func (c Config) Validate() error {
	for _, field := range []struct {
		name            string
		value, min, max int
	}{
		{"concurrency", c.Concurrency, 1, 256},
		{"queue capacity", c.QueueCapacity, 0, 4096},
		{"base delay ms", c.BaseDelayMS, 0, 1000},
		{"work unit delay ms", c.WorkUnitDelayMS, 0, 20},
		{"max work units", c.MaxWorkUnits, 1, 256},
	} {
		if field.value < field.min || field.value > field.max {
			return fmt.Errorf("%s must be from %d to %d", field.name, field.min, field.max)
		}
	}
	return nil
}

func (c Config) ServiceTime(units int) time.Duration {
	return time.Duration(c.BaseDelayMS+c.WorkUnitDelayMS*units) * time.Millisecond
}
