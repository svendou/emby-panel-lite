package main

import "slices"

// Keep disjoint media ranges, not the highest position ever reported.
// If a session is exceptionally fragmented, conservatively skip new
// isolated spans instead of counting unwatched gaps as playback.
type watchedSpan struct{ start, end float64 }

const maxWatchedSpans = 128

func (q *quality) credit(start, end float64) {
	start = max(0, start)
	if q.duration > 0 {
		end = min(end, q.duration)
	}
	if start >= end {
		return
	}
	i := 0
	for i < len(q.watched) && q.watched[i].end+1e-6 < start {
		i++
	}
	j := i
	for j < len(q.watched) && q.watched[j].start <= end+1e-6 {
		v := q.watched[j]
		start = min(start, v.start)
		end = max(end, v.end)
		q.covered -= v.end - v.start
		j++
	}
	if i == j && len(q.watched) >= maxWatchedSpans {
		return
	}
	q.watched = slices.Replace(q.watched, i, j, watchedSpan{start, end})
	q.covered += end - start
}
