package main

import (
	"fmt"
	"io"
	"slices"
	"time"
)

type summary struct {
	n                  int
	p50, p95, p99, max time.Duration
}

// summarize returns nearest-rank percentiles of ds.
func summarize(ds []time.Duration) summary {
	if len(ds) == 0 {
		return summary{}
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	rank := func(p int) time.Duration {
		i := (p*len(s) + 99) / 100 // ceil(p/100 * n), 1-based
		return s[max(i, 1)-1]
	}
	return summary{n: len(s), p50: rank(50), p95: rank(95), p99: rank(99), max: s[len(s)-1]}
}

func ms(d time.Duration) string { return fmt.Sprintf("%.2f ms", float64(d)/float64(time.Millisecond)) }

func row(w io.Writer, label string, s summary) {
	if s.n == 0 {
		fmt.Fprintf(w, "| %s | 0 | | | | |\n", label)
		return
	}
	fmt.Fprintf(w, "| %s | %d | %s | %s | %s | %s |\n", label, s.n, ms(s.p50), ms(s.p95), ms(s.p99), ms(s.max))
}

// delivery is one protocol phase: the time from the triggering request to
// the event reaching the receiving client, plus the trigger's own response
// time where it is an HTTP call.
type delivery struct {
	name, trigger string
	latency       []time.Duration
	request       []time.Duration
	lost          int
	extra         string
}

func printDelivery(w io.Writer, o opts, ds ...delivery) {
	fmt.Fprintf(w, "## Delivery latency\n\n")
	fmt.Fprintf(w, "%d sequential round trips per protocol on an idle backend. Latency runs from sending the trigger to the receiving client reading the event; an event not seen within %s counts as lost.\n\n", o.roundTrips, o.timeout)
	fmt.Fprintf(w, "| Protocol | Trigger to delivery | Count | p50 | p95 | p99 | Max | Lost |\n|---|---|---|---|---|---|---|---|\n")
	for _, d := range ds {
		s := summarize(d.latency)
		if s.n == 0 {
			fmt.Fprintf(w, "| %s | %s | 0 | | | | | %d |\n", d.name, d.trigger, d.lost)
			continue
		}
		fmt.Fprintf(w, "| %s | %s | %d | %s | %s | %s | %s | %d |\n",
			d.name, d.trigger, s.n, ms(s.p50), ms(s.p95), ms(s.p99), ms(s.max), d.lost)
	}
	fmt.Fprintf(w, "\nTrigger request alone (HTTP response time):\n\n")
	fmt.Fprintf(w, "| Request | Count | p50 | p95 | p99 | Max |\n|---|---|---|---|---|---|\n")
	for _, d := range ds {
		if len(d.request) > 0 {
			row(w, d.trigger, summarize(d.request))
		}
	}
	fmt.Fprintln(w)
	for _, d := range ds {
		if d.extra != "" {
			fmt.Fprintf(w, "- %s: %s\n", d.name, d.extra)
		}
	}
}
