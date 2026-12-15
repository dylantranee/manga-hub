package main

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"sync"
	"time"
)

type cacheResult struct {
	hit, miss       []time.Duration
	errors          int
	releases        int
	firstErr        error
	wall            time.Duration
	hottestShare    float64 // share of reads that went to the most popular title
	distinctTouched int
}

// benchCache sends o.reads detail requests from o.clients goroutines. Titles
// are drawn from a Zipf distribution over the catalog order, so a few
// titles take most reads. Every o.releaseEvery-th read is preceded by a
// chapter release of the title about to be read, which deletes its cached
// copy, the way a new chapter does in production. The run starts with an
// empty cache, so the first read of each title is a compulsory MISS.
func benchCache(ctx context.Context, h *httpClient, u user, rel *releaser, titles []manga, o opts) (cacheResult, error) {
	r := rand.New(rand.NewPCG(o.seed, o.seed))
	z := rand.NewZipf(r, o.zipfS, 1, uint64(len(titles)-1))
	seq := make([]int, o.reads)
	counts := make([]int, len(titles))
	for i := range seq {
		seq[i] = int(z.Uint64())
		counts[seq[i]]++
	}
	var res cacheResult
	for _, c := range counts {
		if c > 0 {
			res.distinctTouched++
		}
	}
	res.hottestShare = float64(counts[0]) / float64(o.reads)

	jobs := make(chan int)
	var mu sync.Mutex
	var wg sync.WaitGroup
	start := time.Now()
	for range o.clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				id := titles[seq[i]].ID
				released := false
				if o.releaseEvery > 0 && i%o.releaseEvery == o.releaseEvery-1 {
					_, err := rel.release(ctx, id)
					released = err == nil
					if err != nil {
						mu.Lock()
						res.errors++
						if res.firstErr == nil {
							res.firstErr = err
						}
						mu.Unlock()
					}
				}
				t0 := time.Now()
				xc, err := h.details(ctx, u, id)
				d := time.Since(t0)
				mu.Lock()
				switch {
				case err != nil:
					res.errors++
					if res.firstErr == nil {
						res.firstErr = err
					}
				case xc == "HIT":
					res.hit = append(res.hit, d)
				default:
					res.miss = append(res.miss, d)
				}
				if released {
					res.releases++
				}
				mu.Unlock()
			}
		}()
	}
	for i := range seq {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	res.wall = time.Since(start)
	if len(res.hit)+len(res.miss) == 0 {
		return res, fmt.Errorf("every read failed: %w", res.firstErr)
	}
	return res, nil
}

// printCache reports the cache scenarios side by side.
func printCache(w io.Writer, o opts, nTitles int, names []string, rs []cacheResult) {
	fmt.Fprintf(w, "## Cache (GET /api/manga/:id)\n\n")
	fmt.Fprintf(w, "Each scenario: %d reads from %d concurrent clients over %d titles, Zipf s=%.2f (the hottest title takes %.0f%% of reads, %d titles read at least once). Each starts with an empty cache, so the first read of each title is a compulsory MISS.\n\n",
		o.reads, o.clients, nTitles, o.zipfS, 100*rs[0].hottestShare, rs[0].distinctTouched)
	fmt.Fprintf(w, "| Scenario | Releases | Hit rate | Errors | Throughput |\n|---|---|---|---|---|\n")
	for i, c := range rs {
		ok := len(c.hit) + len(c.miss)
		fmt.Fprintf(w, "| %s | %d | %.1f%% (%d / %d) | %d | %.0f reads/s |\n",
			names[i], c.releases, 100*float64(len(c.hit))/float64(ok), len(c.hit), ok, c.errors, float64(ok)/c.wall.Seconds())
	}
	fmt.Fprintf(w, "\n| Scenario | X-Cache | Count | p50 | p95 | p99 | Max |\n|---|---|---|---|---|---|---|\n")
	for i, c := range rs {
		row(w, names[i]+" | HIT", summarize(c.hit))
		row(w, names[i]+" | MISS", summarize(c.miss))
	}
	fmt.Fprintln(w)
	for i, c := range rs {
		if c.firstErr != nil {
			fmt.Fprintf(w, "- %s, first error: `%v`\n", names[i], c.firstErr)
		}
	}
}
