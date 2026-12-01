// Package telemetry counts what this process does, for the operator. It holds
// no event content, identifier or address.
package telemetry

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// Registry holds counters and gauges with fixed names and labels.
type Registry struct {
	mu     sync.Mutex
	values map[string]float64
	kinds  map[string]string
}

func New() *Registry {
	return &Registry{values: map[string]float64{}, kinds: map[string]string{}}
}

func series(name string, labels []string) string {
	if len(labels) == 0 {
		return name
	}
	pairs := make([]string, 0, len(labels)/2)
	for i := 0; i+1 < len(labels); i += 2 {
		pairs = append(pairs, fmt.Sprintf("%s=%q", labels[i], labels[i+1]))
	}
	return name + "{" + strings.Join(pairs, ",") + "}"
}

// Add increases a counter. Labels alternate names and values, which must come
// from a fixed set chosen by the program.
func (r *Registry) Add(name string, delta float64, labels ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kinds[name] = "counter"
	r.values[series(name, labels)] += delta
}

// Set records the current value of a gauge.
func (r *Registry) Set(name string, value float64, labels ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kinds[name] = "gauge"
	r.values[series(name, labels)] = value
}

// Write renders the Prometheus text format in a stable order.
func (r *Registry) Write(w io.Writer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := make([]string, 0, len(r.values))
	for key := range r.values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	last := ""
	var out strings.Builder
	for _, key := range keys {
		name, _, _ := strings.Cut(key, "{")
		if name != last {
			fmt.Fprintf(&out, "# TYPE %s %s\n", name, r.kinds[name])
			last = name
		}
		fmt.Fprintf(&out, "%s %g\n", key, r.values[key])
	}
	_, err := io.WriteString(w, out.String())
	return err
}
