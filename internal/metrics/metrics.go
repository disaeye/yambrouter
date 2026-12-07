// Package metrics provides a dependency-free Prometheus text exposition for
// the gateway hot path: requests, latency, fallbacks, and circuit state.
package metrics

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	mu sync.Mutex

	requestsTotal    map[string]int64 // key: endpoint|model|status
	fallbacksTotal   int64
	droppedLogsTotal int64
	tokensTotal      map[string]int64 // key: model|direction(prompt|completion|cached)
	latencySum       time.Duration
	latencyCount     int64
	latencyMax       time.Duration
	latencyBuckets   map[string]int64 // bucket upper-bound label -> count
	activeRequests   int64
	backupsTotal     int64
	restoresTotal    int64
	restoresFailed   int64
	circuitState     map[string]int // provider -> 0 closed 1 half-open 2 open
	circuitOpenSince map[string]time.Time
	processStartTime = time.Now()
)

const latencyBucketBounds = "0.05,0.1,0.25,0.5,1,2.5,5,10,30"

var bucketBounds = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

func init() {
	requestsTotal = map[string]int64{}
	tokensTotal = map[string]int64{}
	latencyBuckets = map[string]int64{}
	circuitState = map[string]int{}
	circuitOpenSince = map[string]time.Time{}
}

// RecordRequest increments the request counter for an endpoint/model/status.
func RecordRequest(endpoint, modelName string, status int) {
	mu.Lock()
	requestsTotal[fmt.Sprintf("%s|%s|%d", endpoint, modelName, status)]++
	mu.Unlock()
}

// RecordFallback increments the fallback retry counter.
func RecordFallback() {
	mu.Lock()
	fallbacksTotal++
	mu.Unlock()
}

// IncDroppedLogs increments the dropped audit logs counter when queue is full.
func IncDroppedLogs() {
	mu.Lock()
	droppedLogsTotal++
	mu.Unlock()
}

// RecordBackup counts an exported backup.
func RecordBackup(ok bool) {
	if !ok {
		return
	}
	mu.Lock()
	backupsTotal++
	mu.Unlock()
}

// RecordRestore counts a restore attempt.
func RecordRestore(ok bool) {
	mu.Lock()
	restoresTotal++
	if !ok {
		restoresFailed++
	}
	mu.Unlock()
}

// DroppedLogs returns the total count of dropped audit logs.
func DroppedLogs() int64 {
	mu.Lock()
	defer mu.Unlock()
	return droppedLogsTotal
}

// RecordTokens accumulates token usage per model.
func RecordTokens(modelName string, prompt, completion, cached int) {
	if prompt+completion+cached == 0 {
		return
	}
	mu.Lock()
	tokensTotal[fmt.Sprintf("%s|prompt", modelName)] += int64(prompt)
	tokensTotal[fmt.Sprintf("%s|completion", modelName)] += int64(completion)
	tokensTotal[fmt.Sprintf("%s|cached", modelName)] += int64(cached)
	mu.Unlock()
}

// RecordLatency adds one request latency observation.
func RecordLatency(d time.Duration) {
	mu.Lock()
	latencySum += d
	latencyCount++
	if d > latencyMax {
		latencyMax = d
	}
	bound := d.Seconds()
	bucket := ">30"
	for _, b := range bucketBounds {
		if bound <= b {
			bucket = fmt.Sprintf("%g", b)
			break
		}
	}
	latencyBuckets[bucket]++
	mu.Unlock()
}

// IncActive marks a request in flight.
func IncActive() {
	mu.Lock()
	activeRequests++
	mu.Unlock()
}

// DecActive marks a request finished.
func DecActive() {
	mu.Lock()
	activeRequests--
	mu.Unlock()
}

// SetCircuit records a provider's circuit breaker state.
func SetCircuit(providerID string, state int) {
	mu.Lock()
	circuitState[providerID] = state
	if state == 2 {
		circuitOpenSince[providerID] = time.Now()
	} else {
		delete(circuitOpenSince, providerID)
	}
	mu.Unlock()
}

// Render produces the Prometheus text exposition payload.
func Render() string {
	var sb strings.Builder

	mu.Lock()
	defer mu.Unlock()

	// requests_total
	sb.WriteString("# HELP yamb_requests_total Total requests by endpoint, model and status.\n")
	sb.WriteString("# TYPE yamb_requests_total counter\n")
	keys := make([]string, 0, len(requestsTotal))
	for k := range requestsTotal {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts := strings.SplitN(k, "|", 3)
		fmt.Fprintf(&sb, "yamb_requests_total{endpoint=%q,model=%q,status=%q} %d\n", parts[0], parts[1], parts[2], requestsTotal[k])
	}

	// fallbacks
	fmt.Fprintf(&sb, "# HELP yamb_fallbacks_total Total fallback retries.\n# TYPE yamb_fallbacks_total counter\nyamb_fallbacks_total %d\n", fallbacksTotal)

	// dropped logs
	fmt.Fprintf(&sb, "# HELP yamb_logs_dropped_total Total audit decision logs dropped due to queue overflow.\n# TYPE yamb_logs_dropped_total counter\nyamb_logs_dropped_total %d\n", droppedLogsTotal)

	// tokens
	sb.WriteString("# HELP yamb_tokens_total Tokens by model and direction.\n# TYPE yamb_tokens_total counter\n")
	tkeys := make([]string, 0, len(tokensTotal))
	for k := range tokensTotal {
		tkeys = append(tkeys, k)
	}
	sort.Strings(tkeys)
	for _, k := range tkeys {
		parts := strings.SplitN(k, "|", 2)
		fmt.Fprintf(&sb, "yamb_tokens_total{model=%q,direction=%q} %d\n", parts[0], parts[1], tokensTotal[k])
	}

	// latency histogram (cumulative)
	sb.WriteString("# HELP yamb_request_duration_seconds Request latency distribution.\n# TYPE yamb_request_duration_seconds histogram\n")
	// buckets ascending; cumulative counts
	cum := int64(0)
	for _, b := range bucketBounds {
		label := fmt.Sprintf("%g", b)
		cum += latencyBuckets[label]
		fmt.Fprintf(&sb, "yamb_request_duration_seconds_bucket{le=\"%s\"} %d\n", label, cum)
	}
	cum += latencyBuckets[">30"]
	fmt.Fprintf(&sb, "yamb_request_duration_seconds_bucket{le=\"+Inf\"} %d\n", cum)
	if latencyCount > 0 {
		fmt.Fprintf(&sb, "yamb_request_duration_seconds_sum %.6f\n", latencySum.Seconds())
	}
	fmt.Fprintf(&sb, "yamb_request_duration_seconds_count %d\n", latencyCount)

	// in-flight
	fmt.Fprintf(&sb, "# HELP yamb_active_requests Requests currently in flight.\n# TYPE yamb_active_requests gauge\nyamb_active_requests %d\n", activeRequests)

	// circuits
	sb.WriteString("# HELP yamb_circuit_state Circuit breaker state per provider (0=closed,1=half-open,2=open).\n# TYPE yamb_circuit_state gauge\n")
	ckeys := make([]string, 0, len(circuitState))
	for k := range circuitState {
		ckeys = append(ckeys, k)
	}
	sort.Strings(ckeys)
	for _, k := range ckeys {
		fmt.Fprintf(&sb, "yamb_circuit_state{provider=%q} %d\n", k, circuitState[k])
	}

	// backup / restore
	fmt.Fprintf(&sb, "# HELP yamb_backups_total Exported backups.\n# TYPE yamb_backups_total counter\nyamb_backups_total %d\n", backupsTotal)
	fmt.Fprintf(&sb, "# HELP yamb_restores_total Restore attempts.\n# TYPE yamb_restores_total counter\nyamb_restores_total{result=\"success\"} %d\nyamb_restores_total{result=\"failure\"} %d\n", restoresTotal-restoresFailed, restoresFailed)

	// process metrics
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	fmt.Fprintf(&sb, "# HELP yamb_process_uptime_seconds Process uptime.\n# TYPE yamb_process_uptime_seconds gauge\nyamb_process_uptime_seconds %.0f\n", time.Since(processStartTime).Seconds())
	fmt.Fprintf(&sb, "# HELP yamb_go_heap_bytes Go heap in use.\n# TYPE yamb_go_heap_bytes gauge\nyamb_go_heap_bytes %d\n", ms.HeapInuse)
	fmt.Fprintf(&sb, "# HELP yamb_go_goroutines Goroutine count.\n# TYPE yamb_go_goroutines gauge\nyamb_go_goroutines %d\n", runtime.NumGoroutine())

	return sb.String()
}
