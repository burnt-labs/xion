package abstractaccount

import (
	"time"

	"github.com/hashicorp/go-metrics"

	"github.com/cosmos/cosmos-sdk/telemetry"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
)

// Metric names exported by shadow verification. With telemetry's Prometheus
// sink they appear on the API server's /metrics endpoint under these names.
var (
	MetricShadowVerify        = []string{"abstractaccount", "shadow", "verify", "total"}
	MetricShadowNativeGas     = []string{"abstractaccount", "shadow", "native", "gas"}
	MetricShadowContractGas   = []string{"abstractaccount", "shadow", "contract", "gas"}
	MetricShadowVerifySeconds = []string{"abstractaccount", "shadow", "verify", "seconds"}
	MetricIndexDrift          = []string{"abstractaccount", "index", "drift", "total"}
	MetricShadowObserverError = []string{"abstractaccount", "shadow", "observer", "error", "total"}
	MetricShadowRecordDropped = []string{"abstractaccount", "shadow", "record", "dropped", "total"}
)

// metricSink is the part of go-metrics the shadow verifier emits through.
// *metrics.Metrics and *metrics.InmemSink both satisfy it.
type metricSink interface {
	IncrCounterWithLabels(key []string, val float32, labels []metrics.Label)
	AddSampleWithLabels(key []string, val float32, labels []metrics.Label)
}

// telemetrySink emits through the SDK's global telemetry, and only when the
// node has telemetry enabled.
type telemetrySink struct{}

func (telemetrySink) IncrCounterWithLabels(key []string, val float32, labels []metrics.Label) {
	telemetry.IncrCounterWithLabels(key, val, labels)
}

func (telemetrySink) AddSampleWithLabels(key []string, val float32, labels []metrics.Label) {
	if !telemetry.IsTelemetryEnabled() {
		return
	}
	metrics.AddSampleWithLabels(key, val, labels)
}

// shadowMetrics names every metric shadow verification emits.
type shadowMetrics struct {
	sink metricSink
}

func newTelemetryMetrics() shadowMetrics {
	return shadowMetrics{sink: telemetrySink{}}
}

func label(name, value string) metrics.Label {
	return metrics.Label{Name: name, Value: value}
}

func (m shadowMetrics) verified(kind, code, class string, reason authenticator.Reason) {
	m.sink.IncrCounterWithLabels(MetricShadowVerify, 1, []metrics.Label{
		label("kind", kind), label("code", code), label("class", class), label("reason", string(reason)),
	})
}

func (m shadowMetrics) gas(kind string, native, contract uint64) {
	labels := []metrics.Label{label("kind", kind)}
	m.sink.AddSampleWithLabels(MetricShadowNativeGas, float32(native), labels)
	m.sink.AddSampleWithLabels(MetricShadowContractGas, float32(contract), labels)
}

func (m shadowMetrics) duration(kind string, d time.Duration) {
	m.sink.AddSampleWithLabels(MetricShadowVerifySeconds, float32(d.Seconds()), []metrics.Label{label("kind", kind)})
}

func (m shadowMetrics) indexDrift(kind string) {
	m.sink.IncrCounterWithLabels(MetricIndexDrift, 1, []metrics.Label{label("kind", kind)})
}

func (m shadowMetrics) observerError() {
	m.sink.IncrCounterWithLabels(MetricShadowObserverError, 1, nil)
}

func (m shadowMetrics) recordDropped() {
	m.sink.IncrCounterWithLabels(MetricShadowRecordDropped, 1, nil)
}
