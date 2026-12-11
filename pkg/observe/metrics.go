package observe

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics is OwlCNI's metric set. It lives in its own registry, so nothing
// but these metrics is exposed. The agent serves them from Milestone 4; a
// plugin process lives for one call and has nobody to scrape it.
type Metrics struct {
	Registry *prometheus.Registry

	calls        *prometheus.CounterVec
	callSeconds  *prometheus.HistogramVec
	stepSeconds  *prometheus.HistogramVec
	stepErrors   *prometheus.CounterVec
	ipamLeased   prometheus.Gauge
	ipamCapacity prometheus.Gauge
}

// NewMetrics creates the metric set.
func NewMetrics() *Metrics {
	// CNI work takes between a fraction of a millisecond and a few seconds.
	buckets := []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5}
	m := &Metrics{
		Registry: prometheus.NewRegistry(),
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "owlcni_cni_calls_total",
			Help: "CNI calls handled, by verb and result (ok or error).",
		}, []string{"verb", "result"}),
		callSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "owlcni_cni_call_duration_seconds",
			Help:    "Time one CNI call took, by verb.",
			Buckets: buckets,
		}, []string{"verb"}),
		stepSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "owlcni_step_duration_seconds",
			Help:    "Time one step of a CNI call took, by step.",
			Buckets: buckets,
		}, []string{"step"}),
		stepErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "owlcni_step_errors_total",
			Help: "Steps that failed, by step.",
		}, []string{"step"}),
		ipamLeased: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "owlcni_ipam_addresses_leased",
			Help: "Pod addresses leased on this node.",
		}),
		ipamCapacity: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "owlcni_ipam_addresses_capacity",
			Help: "Pod addresses this node's subnet can hold.",
		}),
	}
	m.Registry.MustRegister(m.calls, m.callSeconds, m.stepSeconds, m.stepErrors, m.ipamLeased, m.ipamCapacity)
	return m
}

func result(err error) string {
	if err != nil {
		return "error"
	}
	return "ok"
}

func (m *Metrics) call(verb string, d time.Duration, err error) {
	if m == nil {
		return
	}
	m.calls.WithLabelValues(verb, result(err)).Inc()
	m.callSeconds.WithLabelValues(verb).Observe(d.Seconds())
}

func (m *Metrics) step(name string, d time.Duration, err error) {
	if m == nil {
		return
	}
	m.stepSeconds.WithLabelValues(name).Observe(d.Seconds())
	if err != nil {
		m.stepErrors.WithLabelValues(name).Inc()
	}
}

// SetPool records how full the node's address pool is.
func (m *Metrics) SetPool(leased, capacity int) {
	if m == nil {
		return
	}
	m.ipamLeased.Set(float64(leased))
	m.ipamCapacity.Set(float64(capacity))
}
